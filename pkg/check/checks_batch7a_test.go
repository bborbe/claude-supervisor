// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package check

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

var _ = ginkgo.Describe("budget", func() {
	var root string

	// baseline writes the ratchet file with the given entries.
	baseline := func(entries map[string]int64) {
		var parts []string
		for rel, n := range entries {
			parts = append(parts, fmt.Sprintf("    %q: %d", rel, n))
		}
		writeFixture(root, "scripts/budget-baseline.json",
			"{\n  \"_budget_bytes\": 30720,\n  \"_note\": \"fixture\",\n  \"files\": {\n"+
				strings.Join(parts, ",\n")+"\n  }\n}\n")
	}

	// wakeups writes the three files the strict tick cap names.
	wakeups := func(size int) {
		for _, rel := range budgetWakeupTargets {
			writeFixture(root, rel, strings.Repeat("x", size))
		}
	}

	ginkgo.BeforeEach(func() {
		root = ginkgo.GinkgoT().TempDir()
		wakeups(10)
	})

	ginkgo.It("passes when every baselined file sits exactly at its recorded max", func() {
		writeFixture(root, "commands/a.md", "12345")
		baseline(map[string]int64{"commands/a.md": 5})
		stdout, stderr, code := runCheck(runBudget, root)
		gomega.Expect(code).To(gomega.Equal(0), stderr)
		gomega.Expect(stdout).To(gomega.Equal(
			"budget ok: 1 baselined file(s) at or under their recorded max; no new oversized body\n"))
	})

	ginkgo.It("fails a file that grew past its recorded max", func() {
		writeFixture(root, "commands/a.md", "1234567890")
		baseline(map[string]int64{"commands/a.md": 5})
		_, stderr, code := runCheck(runBudget, root)
		gomega.Expect(code).To(gomega.Equal(1))
		gomega.Expect(stderr).To(gomega.ContainSubstring("exceeds its recorded max 5"))
	})

	ginkgo.It("fails a stale baseline, because a silent shrink is given back", func() {
		writeFixture(root, "commands/a.md", "12")
		baseline(map[string]int64{"commands/a.md": 5})
		_, stderr, code := runCheck(runBudget, root)
		gomega.Expect(code).To(gomega.Equal(1))
		gomega.Expect(stderr).To(gomega.ContainSubstring("is UNDER its recorded max 5"))
	})

	ginkgo.It("fails a baselined entry whose file is gone", func() {
		baseline(map[string]int64{"commands/gone.md": 5})
		_, stderr, code := runCheck(runBudget, root)
		gomega.Expect(code).To(gomega.Equal(1))
		gomega.Expect(stderr).To(gomega.ContainSubstring("but the file is gone"))
	})

	ginkgo.It("refuses a new oversized body rather than ratcheting it", func() {
		writeFixture(root, "agents/huge.md", strings.Repeat("x", budgetBodyMax+1))
		baseline(map[string]int64{})
		_, stderr, code := runCheck(runBudget, root)
		gomega.Expect(code).To(gomega.Equal(1))
		gomega.Expect(stderr).To(gomega.ContainSubstring("is over the 30720 body budget and is not baselined"))
	})

	ginkgo.It("fails a named wakeup target that is gone, rather than reporting green against nothing", func() {
		gomega.Expect(os.Remove(filepath.Join(root, "commands/goal-drive.md"))).To(gomega.Succeed())
		baseline(map[string]int64{})
		_, stderr, code := runCheck(runBudget, root)
		gomega.Expect(code).To(gomega.Equal(1))
		gomega.Expect(stderr).To(gomega.ContainSubstring("named as a wakeup target but the file is gone"))
	})

	ginkgo.It("lowers an under-max entry on --tighten and says so", func() {
		writeFixture(root, "commands/a.md", "12")
		baseline(map[string]int64{"commands/a.md": 5})
		stdout, stderr, code := runCheck6bArgs(runBudget, root, []string{"--tighten"})
		gomega.Expect(code).To(gomega.Equal(0), stderr)
		gomega.Expect(stdout).To(gomega.ContainSubstring("budget tightened: commands/a.md -> 2"))
	})

	ginkgo.It("leaves a non-ASCII _note byte-identical through --tighten", func() {
		// Python writes the note with ensure_ascii=True, so the file carries \uXXXX escapes.
		// A writer that re-encodes the string would rewrite this line while claiming to touch
		// only the changed entries.
		writeFixture(root, "commands/a.md", "12")
		writeFixture(root, "scripts/budget-baseline.json",
			"{\n  \"_budget_bytes\": 30720,\n  \"_note\": \"caf\\u00e9 \\u2014 tight\",\n"+
				"  \"files\": {\n    \"commands/a.md\": 5\n  }\n}\n")

		// Capture the note line as the file actually carries it, so the assertion never has to
		// spell an escape sequence itself.
		before, err := os.ReadFile(filepath.Join(root, "scripts", "budget-baseline.json"))
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		var noteLine string
		for _, line := range strings.Split(string(before), "\n") {
			if strings.Contains(line, "_note") {
				noteLine = line
				break
			}
		}
		gomega.Expect(noteLine).NotTo(gomega.BeEmpty())

		_, stderr, code := runCheck6bArgs(runBudget, root, []string{"--tighten"})
		gomega.Expect(code).To(gomega.Equal(0), stderr)

		data, err := os.ReadFile(filepath.Join(root, "scripts", "budget-baseline.json"))
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(string(data)).To(gomega.ContainSubstring(noteLine))
		gomega.Expect(string(data)).To(gomega.ContainSubstring(`"commands/a.md": 2`))
	})
})

var _ = ginkgo.Describe("batch-7a checks on the shipped tree", func() {
	var root string
	ginkgo.BeforeEach(func() {
		var err error
		root, err = RepoRoot()
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
	})

	ginkgo.It("passes budget", func() {
		stdout, stderr, code := runCheck(runBudget, root)
		gomega.Expect(code).To(gomega.Equal(0), stderr)
		gomega.Expect(stdout).To(gomega.Equal(
			"budget ok: 11 baselined file(s) at or under their recorded max; no new oversized body\n"))
	})
})
