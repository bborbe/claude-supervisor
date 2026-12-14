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

	"github.com/bborbe/claude-supervisor/pkg/unarmedgoals"
)

// Parity test for `unarmed-goals`, asserted against the fixture captured from the Python
// (`testdata/cmdhelpers/capture_batch15.py`) before it was deleted.
//
// ⚠️ The fixture is the oracle and is never regenerated from this code — that would make
// the comparison self-referential.
//
// The fixture records the INPUTS as well as the run: the task files it was built from, the
// live records the oracle returned, and the verdict the `manager-liveness` stub gave per
// subject. The test rebuilds the tree and feeds those straight into the dependency seams, so
// it never execs a Python script and never reads a registry of its own.

// unarmedCase is one fixture case.
type unarmedCase struct {
	Name            string                      `json:"name"`
	Args            []string                    `json:"args"`
	Tasks           map[string]string           `json:"tasks"`
	RegistryMissing bool                        `json:"registry_missing"`
	Live            []unarmedgoals.LiveRecord   `json:"live"`
	State           map[string]string           `json:"state"`
	Stdout          string                      `json:"stdout"`
	Stderr          string                      `json:"stderr"`
	Exit            int                         `json:"exit"`
}

// loadUnarmedCases decodes the fifteenth-batch fixture file.
func loadUnarmedCases() []unarmedCase {
	body, err := os.ReadFile(filepath.Join("testdata", "cmdhelpers", "unarmed_goals.json"))
	gomega.Expect(err).NotTo(gomega.HaveOccurred())
	var cases []unarmedCase
	gomega.Expect(json.Unmarshal(body, &cases)).To(gomega.Succeed())
	gomega.Expect(cases).NotTo(gomega.BeEmpty())
	return cases
}

var _ = ginkgo.Describe("unarmed-goals parity", func() {
	ginkgo.It("matches the captured Python output", func() {
		for _, test := range loadUnarmedCases() {
			root := ginkgo.GinkgoT().TempDir()
			tasksDir := filepath.Join(root, "25 Tasks")
			gomega.Expect(os.MkdirAll(tasksDir, 0o700)).To(gomega.Succeed())
			for name, body := range test.Tasks {
				gomega.Expect(os.WriteFile(filepath.Join(tasksDir, name), []byte(body), 0o600)).
					To(gomega.Succeed())
			}
			args := make([]string, 0, len(test.Args))
			for _, arg := range test.Args {
				args = append(args, strings.ReplaceAll(arg, "<ROOT>", root))
			}

			deps := unarmedgoals.Deps{
				ReadLive: func(_, _ string) ([]unarmedgoals.LiveRecord, bool) {
					if test.RegistryMissing {
						return nil, false
					}
					return test.Live, true
				},
				State: func(goal, _ string) (string, bool) {
					verdict, ok := test.State[goal]
					return verdict, ok
				},
			}

			var stdout, stderr bytes.Buffer
			exit := unarmedgoals.Run(args, &stdout, &stderr, deps)

			scrub := func(text string) string {
				return strings.ReplaceAll(text, root, "<ROOT>")
			}
			gomega.Expect(exit).To(gomega.Equal(test.Exit), test.Name+": exit")
			gomega.Expect(scrub(stdout.String())).To(gomega.Equal(test.Stdout), test.Name+": stdout")
			gomega.Expect(scrub(stderr.String())).To(gomega.Equal(test.Stderr), test.Name+": stderr")
		}
	})

	ginkgo.It("registers the helper", func() {
		gomega.Expect(subcommandNames()).To(gomega.ContainElement("unarmed-goals"))
	})
})
