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

	"github.com/bborbe/claude-supervisor/pkg/goalclosureread"
)

// Parity test for `goal-closure-read`, asserted against the fixture captured from the
// Python (`testdata/cmdhelpers/capture_batch23.py`) before it was deleted.
//
// ⚠️ The fixture is the oracle and is never regenerated from this code.

type goalClosureReadCase struct {
	Name   string   `json:"name"`
	Argv   []string `json:"argv"`
	Page   *string  `json:"page"`
	Stdout string   `json:"stdout"`
	Stderr string   `json:"stderr"`
	Exit   int      `json:"exit"`
}

func loadGoalClosureReadCases() []goalClosureReadCase {
	body, err := os.ReadFile(filepath.Join("testdata", "cmdhelpers", "goal_closure_read.json"))
	gomega.Expect(err).NotTo(gomega.HaveOccurred())
	var cases []goalClosureReadCase
	gomega.Expect(json.Unmarshal(body, &cases)).To(gomega.Succeed())
	gomega.Expect(cases).NotTo(gomega.BeEmpty())
	return cases
}

var _ = ginkgo.Describe("goal-closure-read parity", func() {
	ginkgo.It("matches the captured Python output", func() {
		for _, test := range loadGoalClosureReadCases() {
			dir := ginkgo.GinkgoT().TempDir()
			page := filepath.Join(dir, "page.md")
			if test.Page != nil {
				gomega.Expect(os.WriteFile(page, []byte(*test.Page), 0o600)).To(gomega.Succeed())
			}
			argv := make([]string, 0, len(test.Argv))
			for _, argument := range test.Argv {
				argv = append(argv, strings.ReplaceAll(argument, "<PAGE>", page))
			}
			var stdout, stderr bytes.Buffer
			exit := goalclosureread.Run(argv, &stdout, &stderr)
			gomega.Expect(exit).To(gomega.Equal(test.Exit), test.Name+": exit")
			gotOut := strings.ReplaceAll(stdout.String(), dir, "<ROOT>")
			gomega.Expect(gotOut).To(gomega.Equal(test.Stdout), test.Name+": stdout")
			// The usage line names the script's basename in the Python (argv[0]); the Go
			// subcommand has no script path, so the program name is not a contract.
			gotErr := strings.ReplaceAll(stderr.String(), dir, "<ROOT>")
			gotErr = strings.ReplaceAll(gotErr, "goal-closure-read.py", "goal-closure-read")
			wantErr := strings.ReplaceAll(test.Stderr, "goal-closure-read.py", "goal-closure-read")
			gomega.Expect(gotErr).To(gomega.Equal(wantErr), test.Name+": stderr")
		}
	})

	ginkgo.It("registers the helper", func() {
		gomega.Expect(subcommandNames()).To(gomega.ContainElement("goal-closure-read"))
	})
})
