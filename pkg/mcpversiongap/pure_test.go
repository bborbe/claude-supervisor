// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package mcpversiongap_test

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"

	"github.com/bborbe/claude-supervisor/pkg/mcpversiongap"
)

func TestMcpVersionGap(t *testing.T) {
	gomega.RegisterFailHandler(ginkgo.Fail)
	ginkgo.RunSpecs(t, "mcp-version-gap helpers")
}

var _ = ginkgo.Describe("the version helpers", func() {
	ginkgo.It("matches the Python on the captured cases", func() {
		data, err := os.ReadFile(filepath.Join("testdata", "pure.json"))
		gomega.Expect(err).To(gomega.BeNil())
		var fixture struct {
			ModuleRepo []struct {
				In  string  `json:"in"`
				Out *string `json:"out"`
			} `json:"module_repo"`
			Semver []struct {
				In  string `json:"in"`
				Out []int  `json:"out"`
			} `json:"semver"`
			ClassifyVersion []struct {
				In  string `json:"in"`
				Out []any  `json:"out"`
			} `json:"classify_version"`
			ParseReleases []struct {
				In  string   `json:"in"`
				Out []string `json:"out"`
			} `json:"parse_releases"`
		}
		gomega.Expect(json.Unmarshal(data, &fixture)).To(gomega.BeNil())
		gomega.Expect(fixture.ModuleRepo).NotTo(gomega.BeEmpty())

		for _, c := range fixture.ModuleRepo {
			got := mcpversiongap.ModuleRepo(c.In)
			if c.Out == nil {
				gomega.Expect(got).To(gomega.BeEmpty(), "module_repo(%q)", c.In)
				continue
			}
			gomega.Expect(got).To(gomega.Equal(*c.Out), "module_repo(%q)", c.In)
		}
		for _, c := range fixture.Semver {
			got := mcpversiongap.Semver(c.In)
			if c.Out == nil {
				gomega.Expect(got).To(gomega.BeNil(), "semver(%q)", c.In)
				continue
			}
			gomega.Expect(got).To(gomega.Equal(c.Out), "semver(%q)", c.In)
		}
		for _, c := range fixture.ClassifyVersion {
			kind, base := mcpversiongap.ClassifyVersion(c.In)
			wantKind, _ := c.Out[0].(string)
			wantBase := ""
			if c.Out[1] != nil {
				wantBase, _ = c.Out[1].(string)
			}
			gomega.Expect(kind).To(gomega.Equal(wantKind), "classify(%q)", c.In)
			gomega.Expect(base).To(gomega.Equal(wantBase), "classify(%q)", c.In)
		}
		for _, c := range fixture.ParseReleases {
			got := mcpversiongap.ParseReleases(c.In)
			if len(c.Out) == 0 {
				gomega.Expect(got).To(gomega.BeEmpty(), "parse_releases(%q)", c.In)
				continue
			}
			gomega.Expect(got).To(gomega.Equal(c.Out), "parse_releases(%q)", c.In)
		}
	})

	ginkgo.It("never calls a pre-release a release", func() {
		kind, base := mcpversiongap.ClassifyVersion("v1.2.3-rc1")
		gomega.Expect(kind).To(gomega.Equal("pseudo"),
			"a pre-release is not a shipped version, and counting one would report a gap as closed")
		gomega.Expect(base).To(gomega.Equal("v1.2.3"))
	})

	ginkgo.It("accepts both the JSON and the plain gh output", func() {
		gomega.Expect(mcpversiongap.ParseReleases(`[{"tagName":"v1.2.0"}]`)).To(
			gomega.Equal([]string{"v1.2.0"}))
		gomega.Expect(mcpversiongap.ParseReleases("v1.2.0\tLatest\tv1.2.0\t2026-11-20T09:05:57Z\n")).To(
			gomega.Equal([]string{"v1.2.0"}))
	})
})

var _ = ginkgo.Describe("the reading", func() {
	ginkgo.It("takes the highest release by semver, never the list head", func() {
		// A backport on an older minor, listed first because gh orders by creation date.
		releases := []string{"v0.47.9", "v0.48.0", "v0.47.10"}
		gomega.Expect(mcpversiongap.LatestRelease(releases)).To(gomega.Equal("v0.48.0"),
			"the head is v0.47.9, which would read the backport as agreement")
	})

	ginkgo.It("agrees only on an exact release-tag match", func() {
		state, latest, gap := mcpversiongap.Compare("v0.48.0", []string{"v0.48.0"})
		gomega.Expect(state).To(gomega.Equal(mcpversiongap.StateAgreement))
		gomega.Expect(latest).To(gomega.Equal("v0.48.0"))
		gomega.Expect(gap).To(gomega.Equal("0"))

		// A pseudo-version whose BASE is the latest release does not agree: it was built from a
		// commit no tag points at.
		state, _, _ = mcpversiongap.Compare("v0.48.0-0.20260101000000-abcdef123456", []string{"v0.48.0"})
		gomega.Expect(state).To(gomega.Equal(mcpversiongap.StateDivergent))
	})

	ginkgo.It("reads unread rather than agreeing when there is nothing to compare", func() {
		state, _, _ := mcpversiongap.Compare("v1.0.0", []string{"not-a-tag"})
		gomega.Expect(state).To(gomega.Equal(mcpversiongap.StateUnread))
		state, _, _ = mcpversiongap.Compare("", []string{"v1.0.0"})
		gomega.Expect(state).To(gomega.Equal(mcpversiongap.StateUnread))
	})
})

var _ = ginkgo.Describe("the output parsers", func() {
	ginkgo.It("reads every listener pid, not just the second row", func() {
		// A dual-stack listener emits two rows for ONE pid; the header is not numeric.
		text := "COMMAND PID USER\nmcp 4242 me\nmcp 4242 me\nother 5151 me\n"
		gomega.Expect(mcpversiongap.ParseLsofListeners(text)).To(gomega.Equal([]int{4242, 5151}),
			"deduped, and the header skipped by shape rather than position")
		gomega.Expect(mcpversiongap.ParseLsofListeners("COMMAND PID USER\n")).To(gomega.BeEmpty())
	})

	ginkgo.It("keeps a module version distinct from a working-tree build", func() {
		release := "go: go1.25.0\npath\tgithub.com/bborbe/x/cmd/y\nmod\tgithub.com/bborbe/x\tv1.2.3\th1:abc\nbuild\tvcs.revision=deadbeef\nbuild\tvcs.time=2026-01-01T00:00:00Z\n"
		info := mcpversiongap.ParseBuildInfo(release)
		gomega.Expect(info.Go).To(gomega.Equal("go1.25.0"))
		gomega.Expect(info.Module).To(gomega.Equal("github.com/bborbe/x"))
		gomega.Expect(info.Version).To(gomega.Equal("v1.2.3"))
		gomega.Expect(info.Revision).To(gomega.Equal("deadbeef"))
		gomega.Expect(info.VCSTime).To(gomega.Equal("2026-01-01T00:00:00Z"))

		working := "path\tgithub.com/bborbe/x\nmod\tgithub.com/bborbe/x\t(devel)\t\n"
		info = mcpversiongap.ParseBuildInfo(working)
		gomega.Expect(info.Version).To(gomega.Equal("(devel)"),
			"a working-tree build keeps its own version, which can never equal a tag")
	})
})

var _ = ginkgo.Describe("the resolvers", func() {
	ginkgo.It("treats an empty answer as an error on both paths", func() {
		_, err := mcpversiongap.ResolvePID(9000, "", nil)
		gomega.Expect(err).To(gomega.ContainSubstring("nothing listens on port 9000"))

		_, err = mcpversiongap.ResolvePID(9000, "", os.ErrNotExist)
		gomega.Expect(err).To(gomega.ContainSubstring("could not resolve the listener"),
			"a missing lsof and an empty answer send the operator to different places")
	})

	ginkgo.It("refuses a truncated command name rather than reading another binary", func() {
		_, err := mcpversiongap.ResolveBinary(42, "claude-wr\n", nil)
		gomega.Expect(err).To(gomega.ContainSubstring("truncated command name"))
		gomega.Expect(err).To(gomega.ContainSubstring("--binary <path>"), "the error names the fix")

		path, err := mcpversiongap.ResolveBinary(42, "/usr/local/bin/claude-wrapper\n", nil)
		gomega.Expect(err).To(gomega.BeEmpty())
		gomega.Expect(path).To(gomega.Equal("/usr/local/bin/claude-wrapper"))
	})
})

var _ = ginkgo.Describe("the read wrappers", func() {
	ginkgo.It("refuses a build info with no module version", func() {
		_, err := mcpversiongap.ReadBuildInfo("/bin/x", "path\tgithub.com/a/b\n", nil)
		gomega.Expect(err).To(gomega.ContainSubstring("carries no module version"),
			"an empty reading would let the comparison agree by accident")

		failing := func(string) (string, error) { return "", os.ErrNotExist }
		_, err = mcpversiongap.ReadBuildInfo("/bin/x", "", failing)
		gomega.Expect(err).To(gomega.ContainSubstring("could not read build info"))
	})

	ginkgo.It("refuses an empty release dump rather than reading it as no releases", func() {
		_, err := mcpversiongap.ReadReleases("o/r", "garbage", nil)
		gomega.Expect(err).To(gomega.ContainSubstring("recorded release list carried no tags"))

		tags, err := mcpversiongap.ReadReleases("o/r", "v1.0.0\nv1.1.0\n", nil)
		gomega.Expect(err).To(gomega.BeEmpty())
		gomega.Expect(tags).To(gomega.Equal([]string{"v1.0.0", "v1.1.0"}))
	})
})

var _ = ginkgo.Describe("the one-line render", func() {
	ginkgo.It("shows the commit for a pseudo build and (devel) for a working tree", func() {
		line := mcpversiongap.RenderLine(mcpversiongap.Reading{
			State: mcpversiongap.StateDivergent, Running: "v0.46.0", RunningKind: "pseudo",
			Revision: "abcdef1234567890", Released: "v0.48.0", Gap: "2",
		})
		gomega.Expect(line).To(gomega.ContainSubstring("(commit abcdef123456)"),
			"truncated to 12 characters")
		gomega.Expect(line).To(gomega.ContainSubstring("DIVERGENT, gap 2"))

		line = mcpversiongap.RenderLine(mcpversiongap.Reading{
			State: mcpversiongap.StateDivergent, Running: "v1.0.0", RunningKind: "devel",
			Released: "v1.0.0",
		})
		gomega.Expect(line).To(gomega.ContainSubstring("(devel)"))
	})

	ginkgo.It("keeps ahead and unknown apart", func() {
		ahead := mcpversiongap.RenderLine(mcpversiongap.Reading{
			State: mcpversiongap.StateDivergent, Running: "v9.0.0", Released: "v1.0.0", Ahead: true,
		})
		gomega.Expect(ahead).To(gomega.ContainSubstring("ahead of every fetched release"))

		unknown := mcpversiongap.RenderLine(mcpversiongap.Reading{
			State: mcpversiongap.StateDivergent, Running: "v9.0.0", Released: "v1.0.0",
		})
		gomega.Expect(unknown).To(gomega.ContainSubstring("gap unknown"))
		gomega.Expect(unknown).NotTo(gomega.ContainSubstring("ahead"),
			"'unknown' and 'ahead' are different facts")
	})
})

var _ = ginkgo.Describe("the command runner", func() {
	ginkgo.It("never returns empty output for a failed command", func() {
		_, err := mcpversiongap.RunCmd("lsof", nil, 0, "", "", exec.ErrNotFound)
		gomega.Expect(err).To(gomega.Equal("lsof: not found"),
			"'not installed' and 'found nothing' must not be the same answer")

		_, err = mcpversiongap.RunCmd("lsof", nil, 0, "", "", context.DeadlineExceeded)
		gomega.Expect(err).To(gomega.ContainSubstring("timed out"))
	})

	ginkgo.It("carries the LAST stderr line, not the first", func() {
		stderr := "usage: lsof [-...]\nlsof: unknown option\n"
		_, err := mcpversiongap.RunCmd("lsof", nil, 1, "", stderr, nil)
		gomega.Expect(err).To(gomega.Equal("lsof exited 1: lsof: unknown option"),
			"a usage banner before the real complaint must not be reported")

		_, err = mcpversiongap.RunCmd("lsof", nil, 1, "", "", nil)
		gomega.Expect(err).To(gomega.Equal("lsof exited 1: (no output)"))
	})

	ginkgo.It("passes stdout through on success", func() {
		out, err := mcpversiongap.RunCmd("gh", nil, 0, "v1.0.0\n", "", nil)
		gomega.Expect(err).To(gomega.BeEmpty())
		gomega.Expect(out).To(gomega.Equal("v1.0.0\n"))
	})
})

var _ = ginkgo.Describe("the human report", func() {
	ginkgo.It("leads with the state and names where the reading came from", func() {
		out := mcpversiongap.Render(mcpversiongap.Reading{
			State: mcpversiongap.StateDivergent, Running: "v0.46.0", RunningKind: "pseudo",
			Revision: "abcdef1234567890", Released: "v0.48.0", Gap: "2",
			Binary: "/usr/local/bin/mcp", PID: 4242, Port: 9000,
		})
		gomega.Expect(out).To(gomega.HavePrefix("MCP SERVER VERSION: divergent"),
			"a reader who stops at line one still learns the verdict")
		gomega.Expect(out).To(gomega.ContainSubstring("/usr/local/bin/mcp (pid 4242, port 9000)"))
		gomega.Expect(out).To(gomega.ContainSubstring("gap:      2 release(s) behind"))
	})

	ginkgo.It("distinguishes the two unknown-gap causes", func() {
		ahead := mcpversiongap.Render(mcpversiongap.Reading{
			State: mcpversiongap.StateDivergent, Running: "v9", Ahead: true,
		})
		gomega.Expect(ahead).To(gomega.ContainSubstring("newer than every fetched release"))

		outside := mcpversiongap.Render(mcpversiongap.Reading{
			State: mcpversiongap.StateDivergent, Running: "v1",
		})
		gomega.Expect(outside).To(gomega.ContainSubstring("outside the fetched window"))
	})

	ginkgo.It("announces a FED side rather than presenting it as a measurement", func() {
		out := mcpversiongap.Render(mcpversiongap.Reading{
			State: mcpversiongap.StateAgreement, Running: "v1.0.0", RunningKind: "release",
			Released: "v1.0.0", Overrides: []string{"running", "released"},
		})
		gomega.Expect(out).To(gomega.ContainSubstring("running version was FED (--running-version)"))
		gomega.Expect(out).To(gomega.ContainSubstring("released version was FED (--released-tag)"))
	})
})

var _ = ginkgo.Describe("the probe", func() {
	deps := func(repo *string) mcpversiongap.ProbeDeps {
		return mcpversiongap.ProbeDeps{
			ResolvePIDs:   func(int) ([]int, string) { return []int{42}, "" },
			ResolveBinary: func(int) (string, string) { return "/usr/local/bin/mcp", "" },
			ReadBuildInfo: func(string) (mcpversiongap.BuildInfo, string) {
				return mcpversiongap.BuildInfo{
					Module: "github.com/bborbe/claude-wrapper", Version: "v0.94.1",
				}, ""
			},
			ReadReleases: func(r string) ([]string, string) {
				*repo = r
				return []string{"v0.94.1"}, ""
			},
		}
	}

	ginkgo.It("follows the BINARY's module for the release repo, not the default", func() {
		var repo string
		reading := mcpversiongap.Probe(mcpversiongap.ProbeArgs{Port: 9000}, deps(&repo))
		gomega.Expect(repo).To(gomega.Equal("bborbe/claude-wrapper"),
			"the daemon and the plugin share a repo but not a version stream")
		gomega.Expect(reading.State).To(gomega.Equal(mcpversiongap.StateAgreement))
		gomega.Expect(reading.Released).To(gomega.Equal("v0.94.1"))
	})

	ginkgo.It("still honours an explicit --repo", func() {
		var repo string
		mcpversiongap.Probe(mcpversiongap.ProbeArgs{Port: 9000, Repo: "bborbe/other"}, deps(&repo))
		gomega.Expect(repo).To(gomega.Equal("bborbe/other"))
	})

	ginkgo.It("refuses to pick one of several listeners", func() {
		d := deps(new(string))
		d.ResolvePIDs = func(int) ([]int, string) { return []int{1, 2}, "" }
		reading := mcpversiongap.Probe(mcpversiongap.ProbeArgs{Port: 9000}, d)
		gomega.Expect(reading.State).To(gomega.Equal(mcpversiongap.StateUnread))
		gomega.Expect(reading.Error).To(gomega.ContainSubstring("name one with --pid"))
	})
})

var _ = ginkgo.Describe("the entry point", func() {
	deps := func(out *bytes.Buffer, state string) mcpversiongap.MainDeps {
		return mcpversiongap.MainDeps{
			Stdout: out, Stderr: &bytes.Buffer{},
			Probe: func(mcpversiongap.ProbeArgs, mcpversiongap.ProbeDeps) mcpversiongap.Reading {
				return mcpversiongap.Reading{State: state, Running: "v1.0.0", Released: "v1.0.0"}
			},
		}
	}

	ginkgo.It("returns the state's exit code", func() {
		var out bytes.Buffer
		gomega.Expect(mcpversiongap.Main(nil, deps(&out, mcpversiongap.StateAgreement))).To(gomega.Equal(0))
		gomega.Expect(mcpversiongap.Main(nil, deps(&out, mcpversiongap.StateDivergent))).To(gomega.Equal(1))
		gomega.Expect(mcpversiongap.Main(nil, deps(&out, mcpversiongap.StateUnread))).To(gomega.Equal(2))
	})

	ginkgo.It("reads a missing dump as unread, never as a divergence", func() {
		var out bytes.Buffer
		d := deps(&out, mcpversiongap.StateAgreement)
		d.ReadDump = func(string) (string, error) { return "", os.ErrNotExist }
		code := mcpversiongap.Main([]string{"--build-info", "/nope"}, d)
		gomega.Expect(code).To(gomega.Equal(2),
			"exit 1 is the DIVERGENT code, so a typo'd path must not reach it")
		gomega.Expect(out.String()).To(gomega.ContainSubstring("MCP SERVER VERSION: unread"))
	})
})
