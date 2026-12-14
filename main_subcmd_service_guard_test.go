// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"

	"github.com/bborbe/claude-supervisor/pkg/serviceguard"
)

// Parity test for `service-guard`, asserted against the fixture captured from the Python
// (`testdata/cmdhelpers/capture_batch18.py`) before it was deleted.
//
// ⚠️ The fixture is the oracle and is never regenerated from this code.
//
// The fixture records the stub's per-command OUTPUTS and its failures, so the replay
// rebuilds the same stub and injects it through the Runner seam. It also records the call
// ORDER: `--apply`'s reopen has a load-bearing sequence (status read, phase, clear
// completed_date, **status last**) that a stdout comparison cannot see.

// serviceGuardCase is one fixture case.
type serviceGuardCase struct {
	Name      string            `json:"name"`
	Services  json.RawMessage   `json:"services"`
	Argv      []string          `json:"argv"`
	Responses map[string]string `json:"responses"`
	Failing   map[string]int    `json:"failing"`
	Stdout    string            `json:"stdout"`
	Stderr    string            `json:"stderr"`
	Exit      int               `json:"exit"`
	Calls     []string          `json:"calls"`
}

// loadServiceGuardCases decodes the eighteenth-batch fixture file.
func loadServiceGuardCases() []serviceGuardCase {
	body, err := os.ReadFile(filepath.Join("testdata", "cmdhelpers", "service_guard.json"))
	gomega.Expect(err).NotTo(gomega.HaveOccurred())
	var cases []serviceGuardCase
	gomega.Expect(json.Unmarshal(body, &cases)).To(gomega.Succeed())
	gomega.Expect(cases).NotTo(gomega.BeEmpty())
	return cases
}

// exitError carries a command's exit code, which `pgrep`'s zero-match case reads.
type exitError struct {
	code int
	cmd  []string
}

func (e exitError) Error() string  { return fmt.Sprintf("exit %d: %v", e.code, e.cmd) }
func (e exitError) ExitCode() int  { return e.code }

var _ = ginkgo.Describe("service-guard parity", func() {
	ginkgo.It("matches the captured Python output", func() {
		for _, test := range loadServiceGuardCases() {
			dir := ginkgo.GinkgoT().TempDir()
			config := filepath.Join(dir, "config.json")
			gomega.Expect(os.WriteFile(config, test.Services, 0o600)).To(gomega.Succeed())

			calls := []string{}
			runner := func(cmd []string) (string, error) {
				joined := strings.Join(cmd, " ")
				calls = append(calls, joined)
				for prefix, code := range test.Failing {
					if strings.HasPrefix(joined, prefix) {
						return "", exitError{code: code, cmd: cmd}
					}
				}
				for prefix, output := range test.Responses {
					if strings.HasPrefix(joined, prefix) {
						return output, nil
					}
				}
				return "", exitError{code: 1, cmd: cmd}
			}

			argv := append([]string{"--config", config}, test.Argv...)
			var stdout, stderr bytes.Buffer
			exit := serviceguard.Run(argv, &stdout, &stderr, runner, func(float64) {})

			scrub := func(text string) string {
				text = strings.ReplaceAll(text, config, "<CONFIG>")
				return strings.ReplaceAll(text, dir, "<ROOT>")
			}
			gomega.Expect(exit).To(gomega.Equal(test.Exit), test.Name+": exit")
			gomega.Expect(scrub(stdout.String())).To(gomega.Equal(test.Stdout), test.Name+": stdout")
			gomega.Expect(scrub(stderr.String())).To(gomega.Equal(test.Stderr), test.Name+": stderr")
			// The reopen sequence is invisible on stdout: phase, then clear, then
			// status LAST.
			gomega.Expect(calls).To(gomega.Equal(test.Calls), test.Name+": call order")
		}
	})

	ginkgo.It("registers the helper", func() {
		gomega.Expect(subcommandNames()).To(gomega.ContainElement("service-guard"))
	})
})
