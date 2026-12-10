// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

// Parity test for `manager-coverage-gate`, asserted against the fixture captured from
// the Python (`testdata/cmdhelpers/capture_batch4.py`) before it was deleted.

// managerCoverageCase is one fixture case: the tracked file's raw lines, its args, and
// the expected run.
type managerCoverageCase struct {
	Name           string   `json:"name"`
	Tracked        []string `json:"tracked"`
	Missing        bool     `json:"missing"`
	Args           []string `json:"args"`
	Stdout         []string `json:"stdout"`
	Exit           int      `json:"exit"`
	StderrContains string   `json:"stderr_contains"`
}

// loadManagerCoverageCases decodes the fourth-batch fixture file.
func loadManagerCoverageCases() []managerCoverageCase {
	body, err := os.ReadFile(filepath.Join("testdata", "cmdhelpers", "manager_coverage_gate.json"))
	gomega.Expect(err).NotTo(gomega.HaveOccurred())
	var cases []managerCoverageCase
	gomega.Expect(json.Unmarshal(body, &cases)).To(gomega.Succeed())
	gomega.Expect(cases).NotTo(gomega.BeEmpty())
	return cases
}

var _ = ginkgo.Describe("manager-coverage-gate parity", func() {	ginkgo.It("matches the captured Python output", func() {
		for _, test := range loadManagerCoverageCases() {
			dir := ginkgo.GinkgoT().TempDir()
			tracked := filepath.Join(dir, "tracked.txt")
			if test.Missing {
				tracked = filepath.Join(dir, "nope.txt")
			} else {
				gomega.Expect(os.WriteFile(
					tracked, []byte(strings.Join(test.Tracked, "\n")+"\n"), 0o600,
				)).To(gomega.Succeed())
			}
			args := make([]string, 0, len(test.Args))
			for _, arg := range test.Args {
				args = append(args, strings.ReplaceAll(arg, "<TRACKED>", tracked))
			}
			var stdout, stderr bytes.Buffer
			exit := runManagerCoverageGate(args, &stdout, &stderr)

			gomega.Expect(exit).To(gomega.Equal(test.Exit), test.Name+": exit")
			gomega.Expect(nonBlankLines(stdout.String())).To(
				gomega.Equal(test.Stdout), test.Name+": stdout")
			if test.StderrContains == "" {
				gomega.Expect(stderr.String()).To(gomega.BeEmpty(), test.Name+": stderr")
				continue
			}
			gomega.Expect(stderr.String()).To(
				gomega.ContainSubstring(test.StderrContains), test.Name+": stderr")
		}
	})

	ginkgo.It("registers the helper", func() {
		gomega.Expect(subcommandNames()).To(gomega.ContainElement("manager-coverage-gate"))
	})

	ginkgo.It("refuses an invocation without --tracked", func() {
		var stdout, stderr bytes.Buffer
		gomega.Expect(runManagerCoverageGate(nil, &stdout, &stderr)).To(gomega.Equal(2))
		gomega.Expect(stderr.String()).To(gomega.ContainSubstring("--tracked is required"))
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
