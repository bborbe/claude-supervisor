// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

// managerCoverageGateSuite pins the branches the Python suite covered one test at a
// time — the saving and its positive control, the comma/space separator traps, and
// every fail-open path — so the parity fixture run is not the only evidence.

var _ = ginkgo.Describe("manager-coverage-gate", func() {
	owners := []string{
		"/vault/25 Tasks/Alpha Row.md",
		"/vault/25 Tasks/Beta Row.md",
		"/vault/25 Tasks/Gamma Row.md",
		"/vault/24 Goals/Subject Page.md",
	}

	writeTracked := func(lines []string) string {
		path := filepath.Join(ginkgo.GinkgoT().TempDir(), "tracked.txt")
		body := ""
		for _, line := range lines {
			body += line + "\n"
		}
		gomega.Expect(os.WriteFile(path, []byte(body), 0o600)).To(gomega.Succeed())
		return path
	}

	run := func(lines []string, config ManagerCoverageGateConfig) ([]string, string, int) {
		config.Tracked = writeTracked(lines)
		var stdout, stderr bytes.Buffer
		exit := RunManagerCoverageGate(config, &stdout, &stderr)
		return nonBlankLines(stdout.String()), stderr.String(), exit
	}

	ginkgo.Describe("ManagerCoverageNormaliseDelta", func() {
		ginkgo.DescribeTable("reduces a rendered delta to its leading token",
			func(raw, want string) {
				gomega.Expect(ManagerCoverageNormaliseDelta(raw)).To(gomega.Equal(want))
			},
			ginkgo.Entry("bare token", "no-change", "no-change"),
			ginkgo.Entry("spaced token", "no change", "no change"),
			ginkgo.Entry("rendered line",
				"Delta: no change — all 14 rows match the frozen snapshot", "no change"),
			ginkgo.Entry("rendered change", "Delta: change — 3 rows moved", "change"),
			ginkgo.Entry("prose mentioning no change",
				"Delta: 3 rows moved — no change to the remaining 11", "3 rows moved"),
			ginkgo.Entry("quoted", `"changed"`, "changed"),
			ginkgo.Entry("absent", "", ""),
		)
	})

	ginkgo.Describe("ManagerCoverageSplitNames", func() {
		ginkgo.It("treats a comma inside a name as part of the name", func() {
			name := "Digest Watcher Judges File Arrival, So a Late-Landing Digest Trips a " +
				"False Report on a Timely Round"
			got, ok := ManagerCoverageSplitNames(name, []string{
				"/vault/25 Tasks/" + name + ".md",
				"/vault/25 Tasks/Alpha Row.md",
			})
			gomega.Expect(ok).To(gomega.BeTrue())
			gomega.Expect(got).To(gomega.Equal([]string{name}))
		})

		ginkgo.It("refuses a whitespace-separated pair rather than splitting it", func() {
			_, ok := ManagerCoverageSplitNames("Alpha Row Beta Row", owners)
			gomega.Expect(ok).To(gomega.BeFalse())
		})

		ginkgo.It("splits on a comma and on a newline", func() {
			got, ok := ManagerCoverageSplitNames("Alpha Row, Gamma Row", owners)
			gomega.Expect(ok).To(gomega.BeTrue())
			gomega.Expect(got).To(gomega.Equal([]string{"Alpha Row", "Gamma Row"}))

			got, ok = ManagerCoverageSplitNames("Alpha Row\nBeta Row", owners)
			gomega.Expect(ok).To(gomega.BeTrue())
			gomega.Expect(got).To(gomega.Equal([]string{"Alpha Row", "Beta Row"}))
		})
	})

	ginkgo.Describe("RunManagerCoverageGate", func() {
		ginkgo.It("dispatches nothing on a no-change delta", func() {
			rows, stderr, exit := run(owners, ManagerCoverageGateConfig{Delta: "no change"})
			gomega.Expect(rows).To(gomega.BeEmpty())
			gomega.Expect(exit).To(gomega.Equal(ManagerCoverageNoChange))
			gomega.Expect(stderr).To(gomega.ContainSubstring("0 coverage dispatches"))
		})

		// The positive control: a build that always answers "nothing" would satisfy the
		// case above while saving the cost by never producing a coverage map at all.
		ginkgo.It("dispatches only the changed rows", func() {
			rows, _, exit := run(owners, ManagerCoverageGateConfig{
				Delta: "change", Changed: "Alpha Row, Gamma Row",
			})
			gomega.Expect(rows).To(gomega.Equal([]string{owners[0], owners[2]}))
			gomega.Expect(exit).To(gomega.Equal(ManagerCoverageChange))
		})

		// Regression: an unrecognised delta token is refused by name rather than failing
		// open to every owner. It must not read as a no-change tick either — exit 0 would
		// skip coverage silently, which is the unsafe direction.
		ginkgo.It("refuses an unrecognised delta instead of failing open", func() {
			rows, stderr, exit := run(owners, ManagerCoverageGateConfig{Delta: "uncomputable"})
			gomega.Expect(rows).To(gomega.BeEmpty())
			gomega.Expect(exit).To(gomega.Equal(ManagerCoverageUnrecognisedDelta))
			gomega.Expect(exit).NotTo(gomega.Equal(ManagerCoverageChange))
			gomega.Expect(stderr).To(gomega.ContainSubstring("unrecognised delta"))
			gomega.Expect(stderr).To(gomega.ContainSubstring("uncomputable"))
			gomega.Expect(stderr).To(gomega.ContainSubstring("no-change"))
		})

		ginkgo.It("refuses an empty delta", func() {
			rows, stderr, exit := run(owners, ManagerCoverageGateConfig{Delta: ""})
			gomega.Expect(rows).To(gomega.BeEmpty())
			gomega.Expect(exit).To(gomega.Equal(ManagerCoverageUnrecognisedDelta))
			gomega.Expect(stderr).To(gomega.ContainSubstring("unrecognised delta"))
			gomega.Expect(stderr).To(gomega.ContainSubstring("''"))
		})

		ginkgo.It("fails open on a change with no names", func() {
			rows, _, exit := run(owners, ManagerCoverageGateConfig{Delta: "change"})
			gomega.Expect(rows).To(gomega.Equal(owners))
			gomega.Expect(exit).To(gomega.Equal(ManagerCoverageChange))
		})

		ginkgo.It("fails open whole-set on one unresolvable name", func() {
			rows, _, _ := run(owners, ManagerCoverageGateConfig{
				Delta: "change", Changed: "Alpha Row, No Such Row",
			})
			gomega.Expect(rows).To(gomega.Equal(owners))
		})

		ginkgo.It("adds the subject page on a change and not on no-change", func() {
			rows, _, _ := run(owners, ManagerCoverageGateConfig{
				Delta: "change", Changed: "Alpha Row", Subject: owners[3],
			})
			gomega.Expect(rows).To(gomega.Equal([]string{owners[0], owners[3]}))

			rows, _, _ = run(owners, ManagerCoverageGateConfig{
				Delta: "no-change", Subject: owners[3],
			})
			gomega.Expect(rows).To(gomega.BeEmpty())
		})

		ginkgo.It("exits 2 when the tracked file cannot be read", func() {
			var stdout, stderr bytes.Buffer
			exit := RunManagerCoverageGate(ManagerCoverageGateConfig{
				Tracked: filepath.Join(ginkgo.GinkgoT().TempDir(), "missing.txt"),
				Delta:   "change",
			}, &stdout, &stderr)
			gomega.Expect(exit).To(gomega.Equal(ManagerCoverageUsage))
			gomega.Expect(stderr.String()).To(gomega.ContainSubstring("cannot read"))
		})

		ginkgo.It("exits 2 when the tracked file lists no owners", func() {
			rows, stderr, exit := run([]string{"# only a comment", ""},
				ManagerCoverageGateConfig{Delta: "change"})
			gomega.Expect(rows).To(gomega.BeEmpty())
			gomega.Expect(exit).To(gomega.Equal(ManagerCoverageUsage))
			gomega.Expect(stderr).To(gomega.ContainSubstring("lists no owners"))
		})
	})

	// The step must name the command the port installs, and pass its delta input — a
	// correct gate left unwired passes every spec above while step 4b still dispatches
	// on every tick. This replaces the Python suite's doc↔script lockstep clause.
	ginkgo.It("is the command the coverage step invokes", func() {
		body, err := os.ReadFile(filepath.Join("..", "commands", "steps", "goal-coverage.md"))
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(string(body)).To(gomega.ContainSubstring(
			"claude-wrapper manager-coverage-gate"))
		gomega.Expect(string(body)).To(gomega.ContainSubstring("--delta"))
	})
})

// nonBlankLines returns the non-blank lines of text.
func nonBlankLines(text string) []string {
	lines := []string{}
	for _, line := range strings.Split(text, "\n") {
		if line != "" {
			lines = append(lines, line)
		}
	}
	return lines
}
