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

// Parity test for `phase-precondition`, asserted against the fixture captured from the
// Python (`testdata/cmdhelpers/capture_batch7.py`) before it was deleted.

// phasePreconditionCase is one fixture case: the page's raw lines, its args and the
// expected run.
type phasePreconditionCase struct {
	Name    string   `json:"name"`
	Page    []string `json:"page"`
	Missing bool     `json:"missing"`
	Args    []string `json:"args"`
	Stdout  string   `json:"stdout"`
	Stderr  string   `json:"stderr"`
	Exit    int      `json:"exit"`
}

// loadPhasePreconditionCases decodes the seventh-batch fixture file.
func loadPhasePreconditionCases() []phasePreconditionCase {
	body, err := os.ReadFile(filepath.Join("testdata", "cmdhelpers", "phase_precondition.json"))
	gomega.Expect(err).NotTo(gomega.HaveOccurred())
	var cases []phasePreconditionCase
	gomega.Expect(json.Unmarshal(body, &cases)).To(gomega.Succeed())
	gomega.Expect(cases).NotTo(gomega.BeEmpty())
	return cases
}

var _ = ginkgo.Describe("phase-precondition parity", func() {
	ginkgo.It("matches the captured Python output", func() {
		for _, test := range loadPhasePreconditionCases() {
			dir := ginkgo.GinkgoT().TempDir()
			path := filepath.Join(dir, "page.md")
			if test.Missing {
				path = filepath.Join(dir, "does-not-exist.md")
			} else {
				gomega.Expect(os.WriteFile(
					path, []byte(strings.Join(test.Page, "\n")+"\n"), 0o600,
				)).To(gomega.Succeed())
			}
			args := make([]string, 0, len(test.Args))
			for _, arg := range test.Args {
				args = append(args, strings.ReplaceAll(arg, "<PAGE>", path))
			}
			var stdout, stderr bytes.Buffer
			exit := runPhasePrecondition(args, &stdout, &stderr)

			gomega.Expect(exit).To(gomega.Equal(test.Exit), test.Name+": exit")
			gomega.Expect(stdout.String()).To(gomega.Equal(test.Stdout), test.Name+": stdout")
			gomega.Expect(stderr.String()).To(gomega.Equal(test.Stderr), test.Name+": stderr")
		}
	})

	ginkgo.It("registers the helper", func() {
		gomega.Expect(subcommandNames()).To(gomega.ContainElement("phase-precondition"))
	})

	ginkgo.It("refuses an unknown branch", func() {
		var stdout, stderr bytes.Buffer
		gomega.Expect(runPhasePrecondition(
			[]string{"--page", "x", "--branch", "task"}, &stdout, &stderr)).To(gomega.Equal(2))
		gomega.Expect(stderr.String()).To(gomega.ContainSubstring("goal or topic"))
	})
})
