// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"

	"github.com/bborbe/claude-supervisor/pkg/incidentledger"
)

// Parity test for `incident-ledger`, asserted against the fixture captured from the
// Python (`testdata/cmdhelpers/capture_batch27.py`) before deletion. Never regenerate it.

type incidentLedgerCase struct {
	Name    string            `json:"name"`
	HeldOut bool              `json:"held_out"`
	Argv    []string          `json:"argv"`
	Env     map[string]string `json:"env"`
	Files   map[string]string `json:"files"`
	Stdout  string            `json:"stdout"`
	Stderr  string            `json:"stderr"`
	Exit    int               `json:"exit"`
}

var (
	incidentTS      = regexp.MustCompile(`\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2}Z`)
	incidentSuggest = regexp.MustCompile(`, maybe you meant '[^']*'\?`)
	incidentEnv     = []string{
		"SUPERVISOR_INCIDENTS_LEDGER", "SUPERVISOR_DRIVE_LEDGER", "CLAUDE_CODE_SESSION_ID",
		"CLAUDE_SESSION_ID", "SUPERVISOR_INCIDENT_DEADLINE_SECONDS",
		"SUPERVISOR_INCIDENT_STALL_ROUNDS", "SUPERVISOR_INCIDENT_STALL_BUDGET",
	}
)

func scrubIncidentLedger(text string) string {
	text = incidentTS.ReplaceAllString(text, "<TS>")
	text = incidentSuggest.ReplaceAllString(text, "")
	text = strings.ReplaceAll(text, "incident-ledger.py", "incident-ledger")
	text = strings.ReplaceAll(text, "claude-wrapper incident-ledger", "incident-ledger")
	if strings.HasPrefix(text, "usage:") {
		if idx := strings.Index(text, ": error:"); idx >= 0 {
			text = "<USAGE>" + text[idx:]
		} else {
			text = "<USAGE>"
		}
	}
	return text
}

func loadIncidentLedgerCases() []incidentLedgerCase {
	body, err := os.ReadFile(filepath.Join("testdata", "cmdhelpers", "incident_ledger.json"))
	gomega.Expect(err).NotTo(gomega.HaveOccurred())
	var cases []incidentLedgerCase
	gomega.Expect(json.Unmarshal(body, &cases)).To(gomega.Succeed())
	gomega.Expect(cases).NotTo(gomega.BeEmpty())
	return cases
}

var _ = ginkgo.Describe("incident-ledger parity", func() {
	ginkgo.It("matches the captured Python output", func() {
		heldOut := 0
		for _, test := range loadIncidentLedgerCases() {
			if test.HeldOut {
				heldOut++
				continue
			}
			root := ginkgo.GinkgoT().TempDir()
			realRoot, err := filepath.EvalSymlinks(root)
			gomega.Expect(err).NotTo(gomega.HaveOccurred())
			for rel, content := range test.Files {
				path := filepath.Join(root, rel)
				gomega.Expect(os.MkdirAll(filepath.Dir(path), 0o755)).To(gomega.Succeed())
				gomega.Expect(os.WriteFile(path, []byte(strings.ReplaceAll(content, "<ROOT>", root)), 0o644)).To(gomega.Succeed())
			}
			for _, key := range incidentEnv {
				gomega.Expect(os.Unsetenv(key)).To(gomega.Succeed())
			}
			for key, value := range test.Env {
				gomega.Expect(os.Setenv(key, strings.ReplaceAll(value, "<ROOT>", root))).To(gomega.Succeed())
			}
			argv := make([]string, 0, len(test.Argv))
			for _, argument := range test.Argv {
				argv = append(argv, strings.ReplaceAll(argument, "<ROOT>", root))
			}
			var stdout, stderr bytes.Buffer
			exit := incidentledger.Run(argv, &stdout, &stderr)
			normalize := func(text string) string {
				text = strings.ReplaceAll(text, realRoot, "<ROOT>")
				return strings.ReplaceAll(text, root, "<ROOT>")
			}
			gomega.Expect(exit).To(gomega.Equal(test.Exit), test.Name+": exit")
			gomega.Expect(scrubIncidentLedger(normalize(stdout.String()))).To(gomega.Equal(test.Stdout), test.Name+": stdout")
			gomega.Expect(scrubIncidentLedger(normalize(stderr.String()))).To(gomega.Equal(scrubIncidentLedger(test.Stderr)), test.Name+": stderr")
		}
		gomega.Expect(heldOut).To(gomega.Equal(1), "exactly one held-out case")
	})

	ginkgo.It("registers the helper", func() {
		gomega.Expect(subcommandNames()).To(gomega.ContainElement("incident-ledger"))
	})
})
