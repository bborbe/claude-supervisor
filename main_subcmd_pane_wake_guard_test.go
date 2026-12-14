// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package main

import (
	"encoding/json"
	"io"
	"os"
	"path/filepath"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

// cliCase is the CLI half of one `testdata/panewakeguard/fixtures.json` row: the
// verdict line the Python printed and the exit code it returned. The module half
// (`module_verdict`) is asserted by `pkg/pane_guard_reason_test.go`.
type cliCase struct {
	Name   string         `json:"name"`
	Text   *string        `json:"text"`
	Kwargs map[string]any `json:"kwargs"`
	Stdout string         `json:"stdout"`
	Exit   int            `json:"exit"`
}

func loadCLICases() []cliCase {
	body, err := os.ReadFile(filepath.Join("testdata", "panewakeguard", "fixtures.json"))
	gomega.Expect(err).NotTo(gomega.HaveOccurred())
	var cases []cliCase
	gomega.Expect(json.Unmarshal(body, &cases)).To(gomega.Succeed())
	gomega.Expect(cases).NotTo(gomega.BeEmpty())
	return cases
}

func caseString(test cliCase, key string) string {
	value, _ := test.Kwargs[key].(string)
	return value
}

func caseFlag(test cliCase, key string) bool {
	value, _ := test.Kwargs[key].(bool)
	return value
}

// captureGuardStdout runs `fn` with os.Stdout redirected and returns what it printed
// together with its return code. The guard writes one line to stdout and its verdict
// nowhere else, so this is the whole observable.
func captureGuardStdout(fn func() int) (string, int) {
	reader, writer, err := os.Pipe()
	gomega.Expect(err).NotTo(gomega.HaveOccurred())
	saved := os.Stdout
	os.Stdout = writer
	code := fn()
	os.Stdout = saved
	gomega.Expect(writer.Close()).To(gomega.Succeed())
	body, err := io.ReadAll(reader)
	gomega.Expect(err).NotTo(gomega.HaveOccurred())
	gomega.Expect(reader.Close()).To(gomega.Succeed())
	return string(body), code
}

var _ = ginkgo.Describe("pane-wake-guard subcommand", func() {
	ginkgo.It("is registered", func() {
		gomega.Expect(subcommandNames()).To(gomega.ContainElement("pane-wake-guard"))
	})

	ginkgo.It("reproduces the captured verdict line and exit code for every case", func() {
		for _, test := range loadCLICases() {
			dir := ginkgo.GinkgoT().TempDir()
			path := filepath.Join(dir, "pane.txt")
			if test.Text == nil {
				// The capture's unreadable arm: a path that does not exist.
				path = filepath.Join(dir, "absent.txt")
			} else {
				gomega.Expect(os.WriteFile(path, []byte(*test.Text), 0o600)).To(gomega.Succeed())
			}

			argv := []string{"--text-file", path}
			if caseFlag(test, "allow_machine_wait") {
				argv = append(argv, "--allow-machine-wait")
			}
			if value := caseString(test, "subject_state"); value != "" {
				argv = append(argv, "--subject-state", value)
			}
			if value := caseString(test, "blocked_reason"); value != "" {
				argv = append(argv, "--blocked-reason", value)
			}

			// SC2 asserts the LINE and the CODE, not just the code: a port that
			// returns the right exit with the wrong verdict word passes a code-only
			// test and breaks every consumer that parses the word.
			stdout, code := captureGuardStdout(func() int { return runPaneWakeGuard(argv) })
			gomega.Expect(stdout).To(gomega.Equal(test.Stdout), "case %q stdout", test.Name)
			gomega.Expect(code).To(gomega.Equal(test.Exit), "case %q exit", test.Name)
		}
	})

	ginkgo.It("refuses an invocation naming neither a pane nor a text file", func() {
		gomega.Expect(runPaneWakeGuard(nil)).To(gomega.Equal(2))
	})
})
