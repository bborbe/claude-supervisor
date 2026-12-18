// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package rebaseagent_test

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"

	"github.com/bborbe/claude-supervisor/pkg/rebaseagent"
)

func TestRebaseAgent(t *testing.T) {
	gomega.RegisterFailHandler(ginkgo.Fail)
	ginkgo.RunSpecs(t, "rebase-agent helpers")
}

var _ = ginkgo.Describe("the rebase helpers", func() {
	ginkgo.It("matches the Python on the captured cases", func() {
		data, err := os.ReadFile(filepath.Join("testdata", "pure.json"))
		gomega.Expect(err).To(gomega.BeNil())
		var fixture struct {
			NeedsRebase []struct {
				PR  map[string]any `json:"pr"`
				Out bool           `json:"out"`
			} `json:"needs_rebase"`
			ProdPinReason []struct {
				PR      map[string]any `json:"pr"`
				Changed []string       `json:"changed"`
				Out     *string        `json:"out"`
			} `json:"prod_pin_reason"`
			UnreleasedHeadingIndex []struct {
				Lines []string `json:"lines"`
				Out   *int     `json:"out"`
			} `json:"unreleased_heading_index"`
			InsertBullets []struct {
				Text    string   `json:"text"`
				Bullets []string `json:"bullets"`
				Out     string   `json:"out"`
			} `json:"insert_bullets"`
		}
		gomega.Expect(json.Unmarshal(data, &fixture)).To(gomega.BeNil())
		gomega.Expect(fixture.InsertBullets).NotTo(gomega.BeEmpty())

		for _, c := range fixture.NeedsRebase {
			gomega.Expect(rebaseagent.NeedsRebase(prOf(c.PR))).To(gomega.Equal(c.Out), "needs_rebase(%v)", c.PR)
		}
		for _, c := range fixture.ProdPinReason {
			got := rebaseagent.ProdPinReason(prOf(c.PR), c.Changed)
			if c.Out == nil {
				gomega.Expect(got).To(gomega.BeEmpty(), "prod_pin_reason(%v)", c.PR)
				continue
			}
			gomega.Expect(got).To(gomega.Equal(*c.Out), "prod_pin_reason(%v)", c.PR)
		}
		for _, c := range fixture.UnreleasedHeadingIndex {
			got := rebaseagent.UnreleasedHeadingIndex(c.Lines)
			if c.Out == nil {
				gomega.Expect(got).To(gomega.Equal(-1), "unreleased_heading_index(%v)", c.Lines)
				continue
			}
			gomega.Expect(got).To(gomega.Equal(*c.Out), "unreleased_heading_index(%v)", c.Lines)
		}
		for _, c := range fixture.InsertBullets {
			got, err := rebaseagent.InsertBullets(c.Text, c.Bullets)
			if c.Out == "ERR:Refusal" {
				gomega.Expect(err).To(gomega.HaveOccurred(), "insert_bullets(%q)", c.Text)
				continue
			}
			gomega.Expect(err).To(gomega.BeNil(), "insert_bullets(%q)", c.Text)
			gomega.Expect(got).To(gomega.Equal(c.Out), "insert_bullets(%q)", c.Text)
		}
	})

	ginkgo.It("appends into an existing Unreleased and inserts above a release", func() {
		appended, err := rebaseagent.InsertBullets("## Unreleased\n\n- old\n\n## v1\n", []string{"- new"})
		gomega.Expect(err).To(gomega.BeNil())
		gomega.Expect(appended).To(gomega.ContainSubstring("- old\n- new"))
		gomega.Expect(appended).NotTo(gomega.ContainSubstring("## Unreleased\n## v1"))

		inserted, err := rebaseagent.InsertBullets("## v1\n\n- old\n", []string{"- new"})
		gomega.Expect(err).To(gomega.BeNil())
		gomega.Expect(inserted).To(gomega.HavePrefix("## Unreleased"))
		gomega.Expect(inserted).To(gomega.ContainSubstring("- old"), "the release's bullets are preserved")
	})
})

// prOf decodes a fixture PR object into the Go shape.
func prOf(m map[string]any) rebaseagent.PullRequest {
	field := func(key string) string {
		value, _ := m[key].(string)
		return value
	}
	return rebaseagent.PullRequest{
		Title:            field("title"),
		HeadRefName:      field("headRefName"),
		MergeStateStatus: field("mergeStateStatus"),
		Mergeable:        field("mergeable"),
	}
}

var _ = ginkgo.Describe("the rebase gates", func() {
	ginkgo.It("passes and fails the placement assertion correctly", func() {
		under := "## Unreleased\n\n- new bullet\n\n## v1\n\n- old\n"
		gomega.Expect(rebaseagent.GatePlacement(under, []string{"- new bullet"})).To(gomega.BeEmpty())

		folded := "## v1\n\n- new bullet\n"
		gomega.Expect(rebaseagent.GatePlacement(folded, []string{"- new bullet"})).To(
			gomega.ContainSubstring("sits under: ## v1"))

		missing := "## Unreleased\n\n- other\n"
		gomega.Expect(rebaseagent.GatePlacement(missing, []string{"- new bullet"})).To(
			gomega.ContainSubstring("MISSING: - new bullet"))
	})

	ginkgo.It("counts a duplicate Unreleased even when the heading diff is silent", func() {
		duplicate := "## Unreleased\n\n- a\n\n## Unreleased\n\n- b\n"
		gomega.Expect(rebaseagent.GateHeadingGuard("")).To(gomega.BeEmpty(),
			"an auto-merged fold changes no heading, so probe 2 prints nothing")
		gomega.Expect(rebaseagent.GateSingleUnreleased(duplicate)).To(gomega.ContainSubstring("2 `## Unreleased` headings"))
		gomega.Expect(rebaseagent.GateSingleUnreleased("## Unreleased\n- a\n")).To(gomega.BeEmpty())
	})

	ginkgo.It("detects the from-commits marker so the Unreleased gate can be skipped", func() {
		optedIn := "changelog: from-commits\nrelease:\n  autoRelease: true\n"
		gomega.Expect(rebaseagent.FromCommits(optedIn)).To(gomega.BeTrue())
		gomega.Expect(rebaseagent.FromCommits("changelog: from-commits\n")).To(gomega.BeTrue())
		gomega.Expect(rebaseagent.FromCommits("release:\n  autoRelease: true\n")).To(gomega.BeFalse())
		gomega.Expect(rebaseagent.FromCommits("# changelog: from-commits\n")).To(gomega.BeFalse())
		// A from-commits repo has no `## Unreleased` heading, so the gate would refuse every PR.
		gomega.Expect(rebaseagent.GateSingleUnreleased("## v0.1.0\n\n- feat: x\n")).To(
			gomega.ContainSubstring("0 `## Unreleased` headings"))
	})

	ginkgo.It("matches a removed bullet with two hyphens, not one", func() {
		diff := "--- a/CHANGELOG.md\n+++ b/CHANGELOG.md\n-- - dropped bullet\n+- added\n"
		gomega.Expect(rebaseagent.GateDroppedBullet(diff)).To(gomega.ContainSubstring("dropped 1 bullet(s)"))
		// A removed line that is NOT a bullet must not be counted.
		gomega.Expect(rebaseagent.GateDroppedBullet("--- a/CHANGELOG.md\n- a normal line\n")).To(gomega.BeEmpty())
	})

	ginkgo.It("guards headings, size and noop", func() {
		gomega.Expect(rebaseagent.GateHeadingGuard("+## Unreleased\n")).To(gomega.BeEmpty())
		gomega.Expect(rebaseagent.GateHeadingGuard("+## v1.2.3\n")).To(gomega.ContainSubstring("heading guard"))
		gomega.Expect(rebaseagent.GateSize(10, 2, 5, 0)).To(gomega.ContainSubstring("additions over"))
		gomega.Expect(rebaseagent.GateSize(1, 9, 0, 5)).To(gomega.ContainSubstring("files over"))
		gomega.Expect(rebaseagent.GateSize(1, 1, 5, 5)).To(gomega.BeEmpty())
		gomega.Expect(rebaseagent.GateNoop("0")).To(gomega.ContainSubstring("no commits ahead"))
		gomega.Expect(rebaseagent.GateNoop("3")).To(gomega.BeEmpty())
		gomega.Expect(rebaseagent.GateLinear("abc123 Merge branch")).To(gomega.ContainSubstring("merge commits present"))
		gomega.Expect(rebaseagent.GateLinear("")).To(gomega.BeEmpty())
	})
})

var _ = ginkgo.Describe("the env readers", func() {
	env := func(vals map[string]string) rebaseagent.Env {
		return func(key string) string { return vals[key] }
	}

	ginkgo.It("trims every value and reads the operator path from config", func() {
		e := env(map[string]string{
			rebaseagent.BundleDirEnv:          "  /tmp  ",
			rebaseagent.KubectlEnv:            " kubectlprod ",
			rebaseagent.ReaderPodEnv:          " reader-1 ",
			rebaseagent.OperatorWorkspacesEnv: " /home/op/workspaces ",
		})
		gomega.Expect(rebaseagent.BundleDir(e)).To(gomega.Equal("/tmp"))
		gomega.Expect(rebaseagent.KubectlCommand(e)).To(gomega.Equal("kubectlprod"))
		gomega.Expect(rebaseagent.ReaderPod(e)).To(gomega.Equal("reader-1"))
		gomega.Expect(rebaseagent.OperatorPath(e, "bborbe/claude-supervisor")).To(
			gomega.Equal("/home/op/workspaces/claude-supervisor"))
		gomega.Expect(rebaseagent.OperatorPath(e, "bare-name")).To(
			gomega.Equal("/home/op/workspaces/bare-name"))
	})

	ginkgo.It("returns empty for an unset variable rather than a placeholder", func() {
		e := env(map[string]string{})
		gomega.Expect(rebaseagent.BundleDir(e)).To(gomega.BeEmpty())
		gomega.Expect(rebaseagent.KubectlCommand(e)).To(gomega.BeEmpty())
		gomega.Expect(rebaseagent.ReaderPod(e)).To(gomega.BeEmpty())
	})
})

var _ = ginkgo.Describe("the git layer", func() {
	ginkgo.It("builds the git invocation with -C", func() {
		var seen []string
		runner := func(cmd []string, cwd string) (rebaseagent.Result, error) {
			seen = cmd
			return rebaseagent.Result{ExitCode: 0}, nil
		}
		_, err := rebaseagent.Git(runner, "/repo", false, "log", "--oneline")
		gomega.Expect(err).To(gomega.BeNil())
		gomega.Expect(seen).To(gomega.Equal([]string{"git", "-C", "/repo", "log", "--oneline"}))
	})

	ginkgo.It("names the command in a failure, because the reason reaches the operator", func() {
		failing := func(cmd []string, cwd string) (rebaseagent.Result, error) {
			return rebaseagent.Result{ExitCode: 1, Stderr: "fatal: nope\n"}, nil
		}
		_, err := rebaseagent.Run(failing, []string{"git", "status"}, "", true)
		gomega.Expect(err).To(gomega.HaveOccurred())
		gomega.Expect(err.Error()).To(gomega.ContainSubstring("git status failed (1): fatal: nope"))

		// Without `check`, a non-zero exit is a result, not an error.
		result, err := rebaseagent.Run(failing, []string{"git", "status"}, "", false)
		gomega.Expect(err).To(gomega.BeNil())
		gomega.Expect(result.ExitCode).To(gomega.Equal(1))
	})

	ginkgo.It("turns a runner error into a timeout refusal", func() {
		timeout := func(cmd []string, cwd string) (rebaseagent.Result, error) {
			return rebaseagent.Result{}, os.ErrDeadlineExceeded
		}
		_, err := rebaseagent.Run(timeout, []string{"git", "fetch"}, "", false)
		gomega.Expect(err).To(gomega.HaveOccurred())
		gomega.Expect(err.Error()).To(gomega.ContainSubstring("git fetch timed out after 300s"))
	})
})

var _ = ginkgo.Describe("the changelog delta", func() {
	ginkgo.It("collects added bullets and exempts headings and blanks", func() {
		diff := "--- a/CHANGELOG.md\n+++ b/CHANGELOG.md\n+- a new bullet\n+- another\n+## Unreleased\n+\n"
		added, other := rebaseagent.ParseChangelogDelta(diff)
		gomega.Expect(added).To(gomega.Equal([]string{"- a new bullet", "- another"}))
		gomega.Expect(other).To(gomega.BeFalse(), "a heading and a blank are not content to reconstruct")
	})

	ginkgo.It("flags any other edit as unreconstructable", func() {
		_, other := rebaseagent.ParseChangelogDelta("+some prose the branch added\n")
		gomega.Expect(other).To(gomega.BeTrue())

		_, other = rebaseagent.ParseChangelogDelta("--- a/CHANGELOG.md\n- a removed line\n")
		gomega.Expect(other).To(gomega.BeTrue(), "a removal is an edit the reconstruction cannot reproduce")
	})

	ginkgo.It("returns no bullets for a diff that adds none", func() {
		added, other := rebaseagent.ParseChangelogDelta("--- a/CHANGELOG.md\n+++ b/CHANGELOG.md\n")
		gomega.Expect(added).To(gomega.BeEmpty())
		gomega.Expect(other).To(gomega.BeFalse())
	})
})

var _ = ginkgo.Describe("the changelog resolution", func() {
	ginkgo.It("takes master's side and re-applies the bullets", func() {
		var written map[string]string
		runner := func(cmd []string, cwd string) (rebaseagent.Result, error) {
			if len(cmd) > 3 && cmd[3] == "show" {
				return rebaseagent.Result{Stdout: "## Unreleased\n\n- master bullet\n\n## v1\n", ExitCode: 0}, nil
			}
			return rebaseagent.Result{ExitCode: 0}, nil
		}
		write := func(path, content string) error {
			written = map[string]string{"path": path, "content": content}
			return nil
		}
		err := rebaseagent.ResolveChangelog(runner, "/scratch", []string{"- branch bullet"}, write)
		gomega.Expect(err).To(gomega.BeNil())
		gomega.Expect(written["path"]).To(gomega.Equal("/scratch/CHANGELOG.md"))
		gomega.Expect(written["content"]).To(gomega.ContainSubstring("master bullet"))
		gomega.Expect(written["content"]).To(gomega.ContainSubstring("branch bullet"))
	})

	ginkgo.It("refuses when the conflict has no upstream side", func() {
		runner := func(cmd []string, cwd string) (rebaseagent.Result, error) {
			return rebaseagent.Result{ExitCode: 128}, nil
		}
		err := rebaseagent.ResolveChangelog(runner, "/scratch", []string{"- b"}, func(string, string) error { return nil })
		gomega.Expect(err).To(gomega.HaveOccurred())
		gomega.Expect(err.Error()).To(gomega.ContainSubstring("no upstream side"))
	})
})

var _ = ginkgo.Describe("the gh output parsers", func() {
	ginkgo.It("distinguishes an unreadable path list from an empty one", func() {
		gomega.Expect(rebaseagent.ParseChangedPaths("a.go\nb.md\n", 0)).To(
			gomega.Equal([]string{"a.go", "b.md"}))
		gomega.Expect(rebaseagent.ParseChangedPaths("", 0)).To(gomega.BeEmpty())
		gomega.Expect(rebaseagent.ParseChangedPaths("", 1)).To(gomega.BeNil(),
			"a failed read is nil, so the caller refuses rather than skipping the prod-pin check")
	})

	ginkgo.It("refuses an unparseable PR list rather than returning none", func() {
		prs, err := rebaseagent.ParsePRList(`[{"number":1}]`, 0, "o/r")
		gomega.Expect(err).To(gomega.BeNil())
		gomega.Expect(prs).To(gomega.HaveLen(1))

		prs, err = rebaseagent.ParsePRList("", 0, "o/r")
		gomega.Expect(err).To(gomega.BeNil())
		gomega.Expect(prs).To(gomega.BeEmpty(), "no open PRs is a legitimate empty answer")

		_, err = rebaseagent.ParsePRList("not json", 0, "o/r")
		gomega.Expect(err).To(gomega.HaveOccurred())
		gomega.Expect(err.Error()).To(gomega.ContainSubstring("unparseable JSON"))

		_, err = rebaseagent.ParsePRList("", 1, "o/r")
		gomega.Expect(err).To(gomega.HaveOccurred())
		gomega.Expect(err.Error()).To(gomega.ContainSubstring("gh pr list failed"))
	})
})

var _ = ginkgo.Describe("the rebase loop", func() {
	// fakeDeps builds deps whose git replies come from a script, recording every abort.
	type script struct {
		replies map[string]rebaseagent.Result
		aborted bool
		calls   []string
	}
	build := func(s *script, bullets []string, nonBullet bool) rebaseagent.RebaseDeps {
		return rebaseagent.RebaseDeps{
			Git: func(repoPath string, check bool, env map[string]string, args ...string) (rebaseagent.Result, error) {
				key := strings.Join(args, " ")
				s.calls = append(s.calls, key)
				if key == "rebase --abort" {
					s.aborted = true
				}
				if r, ok := s.replies[key]; ok {
					return r, nil
				}
				return rebaseagent.Result{ExitCode: 0}, nil
			},
			ChangelogDelta: func(string, string, string) ([]string, bool, error) {
				return bullets, nonBullet, nil
			},
			ResolveChangelog: func(string, []string) error { return nil },
		}
	}

	ginkgo.It("returns the base SHA when the rebase is clean", func() {
		s := &script{replies: map[string]rebaseagent.Result{
			"rev-parse origin/master": {Stdout: "abc123\n"},
			"rebase origin/master":    {ExitCode: 0},
		}}
		base, err := rebaseagent.RebaseOntoMaster(build(s, nil, false), "/s", "/r", "head")
		gomega.Expect(err).To(gomega.BeNil())
		gomega.Expect(base).To(gomega.Equal("abc123"))
		gomega.Expect(s.aborted).To(gomega.BeFalse())
	})

	ginkgo.It("aborts on a content conflict outside CHANGELOG", func() {
		s := &script{replies: map[string]rebaseagent.Result{
			"rebase origin/master":             {ExitCode: 1},
			"diff --name-only --diff-filter=U": {Stdout: "CHANGELOG.md\nmain.go\n"},
		}}
		_, err := rebaseagent.RebaseOntoMaster(build(s, []string{"- b"}, false), "/s", "/r", "h")
		gomega.Expect(err).To(gomega.HaveOccurred())
		gomega.Expect(err.Error()).To(gomega.ContainSubstring("content conflict in main.go"))
		gomega.Expect(s.aborted).To(gomega.BeTrue(), "a refusal must abort before returning")
	})

	ginkgo.It("aborts when the branch does more than add bullets", func() {
		s := &script{replies: map[string]rebaseagent.Result{
			"rebase origin/master":             {ExitCode: 1},
			"diff --name-only --diff-filter=U": {Stdout: "CHANGELOG.md\n"},
		}}
		_, err := rebaseagent.RebaseOntoMaster(build(s, []string{"- b"}, true), "/s", "/r", "h")
		gomega.Expect(err).To(gomega.HaveOccurred())
		gomega.Expect(err.Error()).To(gomega.ContainSubstring("does more than add bullets"))
		gomega.Expect(s.aborted).To(gomega.BeTrue())
	})

	ginkgo.It("aborts when the rebase fails with no conflicted path", func() {
		s := &script{replies: map[string]rebaseagent.Result{
			"rebase origin/master":             {ExitCode: 1, Stderr: "fatal: bad revision\n"},
			"diff --name-only --diff-filter=U": {Stdout: ""},
		}}
		_, err := rebaseagent.RebaseOntoMaster(build(s, nil, false), "/s", "/r", "h")
		gomega.Expect(err).To(gomega.HaveOccurred())
		gomega.Expect(err.Error()).To(gomega.ContainSubstring("without a conflicted path"))
		gomega.Expect(s.aborted).To(gomega.BeTrue())
	})

	ginkgo.It("resolves a CHANGELOG-only conflict and continues", func() {
		s := &script{replies: map[string]rebaseagent.Result{
			"rebase origin/master":             {ExitCode: 1},
			"diff --name-only --diff-filter=U": {Stdout: "CHANGELOG.md\n"},
			"rebase --continue":                {ExitCode: 0},
		}}
		base, err := rebaseagent.RebaseOntoMaster(build(s, []string{"- b"}, false), "/s", "/r", "h")
		gomega.Expect(err).To(gomega.BeNil())
		gomega.Expect(base).To(gomega.BeEmpty())
		gomega.Expect(s.aborted).To(gomega.BeFalse())
	})
})

var _ = ginkgo.Describe("the repo set", func() {
	ginkgo.It("parses owner/name lines and skips comments and blanks", func() {
		repos, err := rebaseagent.ParseRepoSet(
			"# a comment\n\nbborbe/claude-supervisor  # trailing\nbborbe/nuke\n", "set.txt", "/home/op")
		gomega.Expect(err).To(gomega.BeNil())
		gomega.Expect(repos).To(gomega.HaveLen(2))
		gomega.Expect(repos[0].Repo).To(gomega.Equal("bborbe/claude-supervisor"))
		gomega.Expect(repos[0].Path).To(gomega.Equal("/home/op/Documents/workspaces/claude-supervisor"))
		gomega.Expect(repos[0].MaxAdditions).To(gomega.Equal(rebaseagent.MaxAdditionsDefault))
		gomega.Expect(repos[0].MaxChangedFiles).To(gomega.Equal(rebaseagent.MaxChangedFilesDefault))
	})

	ginkgo.It("refuses every malformed shape rather than sweeping a wrong directory", func() {
		cases := []string{
			"bborbe/\n",                  // empty name -> the workspaces dir itself
			"/nuke\n",                    // empty owner
			"bborbe/..\n",                // traversal
			"../x\n",                     // traversal owner
			"a/b/c\n",                    // a slash survives in the name
			"bborbe/ nuke\n",             // whitespace
			"bborbe/nuke\nbborbe/nuke\n", // duplicate
		}
		for _, input := range cases {
			_, err := rebaseagent.ParseRepoSet(input, "set.txt", "/home/op")
			gomega.Expect(err).To(gomega.HaveOccurred(), "input %q must be refused", input)
		}
	})

	ginkgo.It("refuses an empty set instead of reporting a clean queue", func() {
		_, err := rebaseagent.ParseRepoSet("# only comments\n\n", "set.txt", "/home/op")
		gomega.Expect(err).To(gomega.HaveOccurred())
		gomega.Expect(err.Error()).To(gomega.ContainSubstring("refusing to report a clean queue"))
	})
})

var _ = ginkgo.Describe("the transfer configuration", func() {
	full := func(vals map[string]string) rebaseagent.Env {
		return func(key string) string { return vals[key] }
	}

	ginkgo.It("names every unset variable rather than emitting a line that cannot work", func() {
		e := full(map[string]string{})
		reason := rebaseagent.TransferRefusal(e)
		gomega.Expect(reason).To(gomega.ContainSubstring("not configured"))
		gomega.Expect(reason).To(gomega.ContainSubstring(rebaseagent.BundleDirEnv))
		gomega.Expect(reason).To(gomega.ContainSubstring(rebaseagent.OperatorWorkspacesEnv))

		partial := full(map[string]string{
			rebaseagent.BundleDirEnv:          "/tmp",
			rebaseagent.KubectlEnv:            "kubectlprod",
			rebaseagent.ReaderPodEnv:          "pod-1",
			rebaseagent.OperatorWorkspacesEnv: "/op",
		})
		gomega.Expect(rebaseagent.TransferRefusal(partial)).To(gomega.BeEmpty())
	})

	ginkgo.It("keys the bundle on repo AND PR, because numbers collide across repos", func() {
		e := full(map[string]string{rebaseagent.BundleDirEnv: "/b"})
		a := rebaseagent.BundlePath(e, "bborbe/claude-supervisor", 521)
		b := rebaseagent.BundlePath(e, "bborbe/nuke", 521)
		gomega.Expect(a).NotTo(gomega.Equal(b), "the same PR number in two repos must not collide")
		gomega.Expect(a).To(gomega.Equal("/b/bborbe-claude-supervisor-pr-521.bundle"))
	})
})

var _ = ginkgo.Describe("the fetch helpers", func() {
	ginkgo.It("refreshes origin/master and refuses a failed fetch", func() {
		var seen []string
		ok := func(cmd []string, cwd string) (rebaseagent.Result, error) {
			seen = cmd
			return rebaseagent.Result{ExitCode: 0}, nil
		}
		gomega.Expect(rebaseagent.FetchMaster(ok, "/repo")).To(gomega.BeNil())
		gomega.Expect(seen).To(gomega.ContainElement("+refs/heads/master:refs/remotes/origin/master"))

		failing := func(cmd []string, cwd string) (rebaseagent.Result, error) {
			return rebaseagent.Result{ExitCode: 1, Stderr: "no remote\n"}, nil
		}
		err := rebaseagent.FetchMaster(failing, "/repo")
		gomega.Expect(err).To(gomega.HaveOccurred())
		gomega.Expect(err.Error()).To(gomega.ContainSubstring("could not fetch origin/master"))
	})

	ginkgo.It("fetches a PR head into the scratch ref and returns its commit", func() {
		runner := func(cmd []string, cwd string) (rebaseagent.Result, error) {
			if len(cmd) > 3 && cmd[3] == "rev-parse" {
				return rebaseagent.Result{Stdout: "deadbeef\n", ExitCode: 0}, nil
			}
			return rebaseagent.Result{ExitCode: 0}, nil
		}
		sha, err := rebaseagent.FetchHead(runner, "/repo", 521)
		gomega.Expect(err).To(gomega.BeNil())
		gomega.Expect(sha).To(gomega.Equal("deadbeef"))

		failing := func(cmd []string, cwd string) (rebaseagent.Result, error) {
			return rebaseagent.Result{ExitCode: 1, Stderr: "not found\n"}, nil
		}
		_, err = rebaseagent.FetchHead(failing, "/repo", 521)
		gomega.Expect(err).To(gomega.HaveOccurred())
		gomega.Expect(err.Error()).To(gomega.ContainSubstring("refs/pull/521/head"))
	})
})

var _ = ginkgo.Describe("the sweep report", func() {
	ginkgo.It("says nothing is behind when there are no rows", func() {
		gomega.Expect(rebaseagent.Render(nil)).To(gomega.Equal("no open PR is behind master — nothing to rebase"))
	})

	ginkgo.It("prints every row and counts the verdicts in the footer", func() {
		out := rebaseagent.Render([]rebaseagent.Row{
			{Repo: "bborbe/nuke", PR: 521, Branch: "fix/x", Verdict: "PUSH", Behind: 3, PushLine: "git push …"},
			{Repo: "bborbe/cs", PR: "-", Branch: "-", Verdict: "UNKNOWN", Behind: nil, Reason: "queue unreadable"},
			{Repo: "bborbe/x", PR: 7, Branch: "feat/y", Verdict: "REFUSED", Behind: 1, Reason: "prod pin"},
		})
		gomega.Expect(out).To(gomega.ContainSubstring("bborbe/nuke"))
		gomega.Expect(out).To(gomega.ContainSubstring("└─ git push"))
		gomega.Expect(out).To(gomega.ContainSubstring("└─ queue unreadable"))
		gomega.Expect(out).To(gomega.ContainSubstring("1 push line(s), 2 refused/failed"))
		gomega.Expect(out).To(gomega.ContainSubstring("every line is the operator's"))
	})
})

var _ = ginkgo.Describe("the run record", func() {
	ginkgo.It("emits one fixed-prefix line with sorted keys", func() {
		payload := map[string]any{
			"generated_at": "2026-12-13T18:00:00+00:00",
			"trigger":      "manual",
			"errors":       []any{},
			"rows":         []any{map[string]any{"repo": "o/r", "verdict": "PUSH"}},
		}
		line := rebaseagent.RecordLine(payload, "/state/x.json")
		gomega.Expect(line).To(gomega.HavePrefix(rebaseagent.RecordPrefix))
		gomega.Expect(line).NotTo(gomega.ContainSubstring("\n"), "the readers are grep and kubectl logs")
		gomega.Expect(line).To(gomega.ContainSubstring(`"agent":"rebase-agent"`))
		gomega.Expect(line).To(gomega.ContainSubstring(`"trigger":"manual"`))
		gomega.Expect(line).To(gomega.ContainSubstring(`"state":"/state/x.json"`))
	})

	ginkgo.It("prunes old runs but never latest.json", func() {
		dir := ginkgo.GinkgoT().TempDir()
		for _, name := range []string{
			"2026-01-01T00-00-00Z.json", "2026-01-02T00-00-00Z.json",
			"2026-01-03T00-00-00Z.json", "latest.json",
		} {
			gomega.Expect(os.WriteFile(filepath.Join(dir, name), []byte("{}"), 0o644)).To(gomega.BeNil())
		}
		gomega.Expect(rebaseagent.PruneState(dir, 2)).To(gomega.BeNil())

		entries, err := os.ReadDir(dir)
		gomega.Expect(err).To(gomega.BeNil())
		var names []string
		for _, e := range entries {
			names = append(names, e.Name())
		}
		gomega.Expect(names).To(gomega.ConsistOf(
			"2026-01-02T00-00-00Z.json", "2026-01-03T00-00-00Z.json", "latest.json"),
			"the newest two survive and latest.json is never pruned")
	})
})

var _ = ginkgo.Describe("the push line", func() {
	ginkgo.It("quotes like shlex and leaves safe values bare", func() {
		gomega.Expect(rebaseagent.ShellQuote("feat/x")).To(gomega.Equal("feat/x"))
		gomega.Expect(rebaseagent.ShellQuote("a b")).To(gomega.Equal("'a b'"))
		gomega.Expect(rebaseagent.ShellQuote("")).To(gomega.Equal("''"))
		gomega.Expect(rebaseagent.ShellQuote("it's")).To(gomega.Equal(`'it'"'"'s'`))
	})

	ginkgo.It("chains copy, fetch and push with && and quotes the branch", func() {
		env := func(k string) string {
			if k == rebaseagent.KubectlEnv {
				return "kubectlprod"
			}
			if k == rebaseagent.ReaderPodEnv {
				return "pod-1"
			}
			return ""
		}
		line := rebaseagent.PushLine(env, "/op/cs", "feat/x; rm -rf /", "abc123", 521, "/b/o-r-pr-521.bundle")
		gomega.Expect(line).To(gomega.ContainSubstring(" && "))
		gomega.Expect(strings.Count(line, " && ")).To(gomega.Equal(2), "three commands, two joins")
		// The dangerous branch must be single-quoted, so the semicolon cannot break out.
		gomega.Expect(line).To(gomega.ContainSubstring(`'refs/heads/feat/x; rm -rf /:`))
		gomega.Expect(line).To(gomega.ContainSubstring("--force-with-lease="))
		gomega.Expect(line).To(gomega.ContainSubstring("kubectlprod cp pod-1:/b/o-r-pr-521.bundle"))
	})
})

var _ = ginkgo.Describe("the board guard", func() {
	env := func(vals map[string]string) rebaseagent.Env {
		return func(k string) string { return vals[k] }
	}

	ginkgo.It("refuses an unauthenticated remote store and allows loopback", func() {
		gomega.Expect(rebaseagent.BoardRefusal(env(map[string]string{}))).To(
			gomega.ContainSubstring("is unset — no board write"))

		loopback := env(map[string]string{rebaseagent.BoardStoreEnv: "http://localhost:18080"})
		gomega.Expect(rebaseagent.BoardRefusal(loopback)).To(gomega.BeEmpty())

		remote := env(map[string]string{rebaseagent.BoardStoreEnv: "https://board.example.com"})
		gomega.Expect(rebaseagent.BoardRefusal(remote)).To(gomega.ContainSubstring("REFUSED"))

		tokened := env(map[string]string{
			rebaseagent.BoardStoreEnv: "https://board.example.com",
			rebaseagent.BoardTokenEnv: "t",
		})
		gomega.Expect(rebaseagent.BoardRefusal(tokened)).To(gomega.BeEmpty(),
			"a token makes a remote store safe to write")
	})

	ginkgo.It("keys the card on repo AND PR so a re-sweep refreshes one card", func() {
		row := rebaseagent.Row{Repo: "bborbe/nuke", PR: 521, Branch: "fix/x", PushLine: "git push …"}
		body := rebaseagent.BoardBody(row, "2026-12-13T20:00:00+00:00")
		gomega.Expect(body["dedup_key"]).To(gomega.Equal("rebase-agent:bborbe/nuke#521"))
		gomega.Expect(body["payload"]).To(gomega.ContainSubstring("git push …"),
			"the operator's line is carried verbatim")
		gomega.Expect(body["expires_at"]).To(gomega.Equal("2026-12-13T20:00:00+00:00"))
		gomega.Expect(body["liveness_ref"]).To(gomega.Equal("owner:operator"))
	})
})

var _ = ginkgo.Describe("the card post", func() {
	now := time.Date(2026, 12, 13, 18, 0, 0, 0, time.UTC)
	row := rebaseagent.Row{Repo: "o/r", PR: 7, Branch: "b", PushLine: "git push"}

	ginkgo.It("never turns a board failure into a sweep failure", func() {
		env := func(k string) string {
			if k == rebaseagent.BoardStoreEnv {
				return "http://localhost:18080"
			}
			return ""
		}
		failing := func(string, string, map[string]any) (string, error) {
			return "", os.ErrDeadlineExceeded
		}
		item, reason := rebaseagent.PostPushLine(env, row, now, failing)
		gomega.Expect(item).To(gomega.BeEmpty())
		gomega.Expect(reason).NotTo(gomega.BeEmpty(), "the reason is what the record names")
	})

	ginkgo.It("returns the refusal without posting when the store is unsafe", func() {
		posted := false
		env := func(k string) string {
			if k == rebaseagent.BoardStoreEnv {
				return "https://remote.example.com"
			}
			return ""
		}
		post := func(string, string, map[string]any) (string, error) {
			posted = true
			return "item", nil
		}
		_, reason := rebaseagent.PostPushLine(env, row, now, post)
		gomega.Expect(reason).To(gomega.ContainSubstring("REFUSED"))
		gomega.Expect(posted).To(gomega.BeFalse(), "an unsafe store must not be contacted at all")
	})

	ginkgo.It("posts the body with a deadline one TTL out", func() {
		var seen map[string]any
		env := func(k string) string {
			if k == rebaseagent.BoardStoreEnv {
				return "http://localhost:18080"
			}
			return ""
		}
		post := func(_ string, _ string, body map[string]any) (string, error) {
			seen = body
			return "item-1", nil
		}
		item, reason := rebaseagent.PostPushLine(env, row, now, post)
		gomega.Expect(reason).To(gomega.BeEmpty())
		gomega.Expect(item).To(gomega.Equal("item-1"))
		gomega.Expect(seen["expires_at"]).To(gomega.Equal("2026-12-13T19:00:00+00:00"))
	})
})

var _ = ginkgo.Describe("the row post", func() {
	now := time.Date(2026, 12, 13, 18, 0, 0, 0, time.UTC)
	loopback := func(k string) string {
		if k == rebaseagent.BoardStoreEnv {
			return "http://localhost:18080"
		}
		return ""
	}

	ginkgo.It("records the item id on the row", func() {
		post := func(string, string, map[string]any) (string, error) { return "item-9", nil }
		row := rebaseagent.BoardPostRow(loopback, rebaseagent.Row{Repo: "o/r", PR: 1}, now, post, nil)
		gomega.Expect(row.BoardItem).To(gomega.Equal("item-9"))
		gomega.Expect(row.BoardError).To(gomega.BeEmpty())
	})

	ginkgo.It("records the reason and warns, without failing the row", func() {
		var warned []string
		post := func(string, string, map[string]any) (string, error) { return "", os.ErrDeadlineExceeded }
		row := rebaseagent.BoardPostRow(loopback, rebaseagent.Row{Repo: "o/r", PR: 1}, now, post,
			func(s string) { warned = append(warned, s) })
		gomega.Expect(row.BoardItem).To(gomega.BeEmpty(), "no card")
		gomega.Expect(row.BoardError).NotTo(gomega.BeEmpty(), "the reason is on the row")
		gomega.Expect(warned).To(gomega.HaveLen(1))
		gomega.Expect(warned[0]).To(gomega.HavePrefix("board: "))
	})
})

var _ = ginkgo.Describe("the per-PR verdict", func() {
	cfg := rebaseagent.Repo{Repo: "bborbe/cs", Path: "/repo", MaxAdditions: 2000, MaxChangedFiles: 40}
	pr := rebaseagent.PR{Number: 7, HeadRef: "feat/x", Title: "a change", HeadRepo: "bborbe/cs"}

	// base returns deps where every operation succeeds, with a counter for the rebase so the
	// ordering assertion can prove it was never reached.
	base := func(rebaseCalled *bool) rebaseagent.ProcessDeps {
		okEnv := func(k string) string {
			switch k {
			case rebaseagent.BundleDirEnv:
				return "/b"
			case rebaseagent.KubectlEnv:
				return "kubectlprod"
			case rebaseagent.ReaderPodEnv:
				return "pod-1"
			case rebaseagent.OperatorWorkspacesEnv:
				return "/op"
			}
			return ""
		}
		return rebaseagent.ProcessDeps{
			Env: okEnv, Now: time.Now(),
			DirExists:    func(string) bool { return true },
			ChangedPaths: func(int) []string { return []string{"main.go"} },
			FetchHead:    func(int) (string, error) { return "head1", nil },
			Behind:       func(string) (int, error) { return 3, nil },
			Mkdtemp:      func() (string, error) { return "/scratch", nil },
			WorktreeAdd:  func(string, string) error { return nil },
			WorktreeDrop: func(string) {},
			Rebase: func(string, string) (string, error) {
				*rebaseCalled = true
				return "base1", nil
			},
			Delta:             func(string, string) ([]string, error) { return []string{"- b"}, nil },
			GateLinear:        func() string { return "" },
			GateHeadingGuard:  func() string { return "" },
			GateDroppedBullet: func() string { return "" },
			GatePlacement:     func([]string) string { return "" },
			GateSingleUnrel:   func() string { return "" },
			GateNoop:          func() string { return "" },
			NewSHA:            func(string) (string, error) { return "new1", nil },
			UpdateRef:         func(int, string) error { return nil },
			PublishBundle:     func(string, int) (string, error) { return "/b/x.bundle", nil },
			PushLine:          func(string, string, string, int, string) string { return "git push" },
		}
	}

	ginkgo.It("reaches PUSH when every gate passes", func() {
		called := false
		row := rebaseagent.ProcessPR(base(&called), cfg, pr, false)
		gomega.Expect(row.Verdict).To(gomega.Equal(rebaseagent.VerdictPush))
		gomega.Expect(row.PushLine).To(gomega.Equal("git push"))
		gomega.Expect(row.Behind).To(gomega.Equal(3))
		gomega.Expect(called).To(gomega.BeTrue())
	})

	ginkgo.It("refuses a fork PR and an unconfigured transfer BEFORE the rebase", func() {
		called := false
		fork := pr
		fork.HeadRepo = "someone/else"
		row := rebaseagent.ProcessPR(base(&called), cfg, fork, false)
		gomega.Expect(row.Verdict).To(gomega.Equal(rebaseagent.VerdictRefused))
		gomega.Expect(row.Reason).To(gomega.ContainSubstring("wrong remote"))

		called = false
		deps := base(&called)
		deps.Env = func(string) string { return "" } // no transfer configured
		row = rebaseagent.ProcessPR(deps, cfg, pr, false)
		gomega.Expect(row.Verdict).To(gomega.Equal(rebaseagent.VerdictRefused))
		gomega.Expect(row.Reason).To(gomega.ContainSubstring("not configured"))
		gomega.Expect(called).To(gomega.BeFalse(),
			"an unconfigured transfer must be found before a worktree and rebase are spent")
	})

	ginkgo.It("keeps ERROR and REFUSED apart", func() {
		called := false
		noRepo := base(&called)
		noRepo.DirExists = func(string) bool { return false }
		gomega.Expect(rebaseagent.ProcessPR(noRepo, cfg, pr, false).Verdict).To(
			gomega.Equal(rebaseagent.VerdictError))

		unreadable := base(&called)
		unreadable.ChangedPaths = func(int) []string { return nil }
		gomega.Expect(rebaseagent.ProcessPR(unreadable, cfg, pr, false).Verdict).To(
			gomega.Equal(rebaseagent.VerdictError))

		pinned := base(&called)
		pinned.ChangedPaths = func(int) []string { return []string{"values-prod.yaml"} }
		gomega.Expect(rebaseagent.ProcessPR(pinned, cfg, pr, false).Verdict).To(
			gomega.Equal(rebaseagent.VerdictRefused))
	})
})

var _ = ginkgo.Describe("the sweep entry point", func() {
	now := time.Date(2026, 12, 13, 18, 0, 0, 0, time.UTC)
	deps := func(prs []rebaseagent.PR, verdict string) rebaseagent.MainDeps {
		return rebaseagent.MainDeps{
			Stdout: &bytes.Buffer{}, Stderr: &bytes.Buffer{},
			Env:         func(string) string { return "" },
			Now:         func() time.Time { return now },
			Home:        "/home/op",
			ReadFile:    func(string) (string, error) { return "bborbe/cs\n", nil },
			ListPRs:     func(rebaseagent.Repo) ([]rebaseagent.PR, error) { return prs, nil },
			FetchMaster: func(rebaseagent.Repo) error { return nil },
			Process: func(cfg rebaseagent.Repo, pr rebaseagent.PR) rebaseagent.Row {
				return rebaseagent.Row{Repo: cfg.Repo, PR: pr.Number, Branch: pr.HeadRef, Verdict: verdict}
			},
			StateDir: ginkgo.GinkgoT().TempDir(),
		}
	}

	ginkgo.It("exits 0 when every row pushed and 1 when one did not", func() {
		prs := []rebaseagent.PR{{Number: 1, HeadRef: "b", MergeState: "BEHIND"}}
		gomega.Expect(rebaseagent.Main([]string{"--repos-file", "r"}, deps(prs, "PUSH"))).To(
			gomega.Equal(rebaseagent.ExitClean))
		gomega.Expect(rebaseagent.Main([]string{"--repos-file", "r"}, deps(prs, "REFUSED"))).To(
			gomega.Equal(rebaseagent.ExitSomethingLeft))
	})

	ginkgo.It("exits 2 for a repo named but not in the set", func() {
		prs := []rebaseagent.PR{{Number: 1, HeadRef: "b", MergeState: "BEHIND"}}
		gomega.Expect(rebaseagent.Main(
			[]string{"--repos-file", "r", "--repo", "other/repo"}, deps(prs, "PUSH"))).To(
			gomega.Equal(rebaseagent.ExitError),
			"a repo outside the set was never examined, which is not a clean queue")
	})

	ginkgo.It("exits 2 when the repo set cannot be parsed", func() {
		d := deps(nil, "PUSH")
		d.ReadFile = func(string) (string, error) { return "not-a-repo\n", nil }
		gomega.Expect(rebaseagent.Main([]string{"--repos-file", "r"}, d)).To(
			gomega.Equal(rebaseagent.ExitError))
	})
})
