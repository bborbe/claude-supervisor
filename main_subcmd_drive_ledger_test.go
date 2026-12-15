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

	"github.com/bborbe/claude-supervisor/pkg/driveledger"
)

// Parity test for `drive-ledger`, asserted against the fixture captured from the Python
// (`testdata/cmdhelpers/capture_batch21.py`) before it was deleted.
//
// ⚠️ The fixture is the oracle and is never regenerated from this code.
//
// It records the input ledger, the stdin payload and the files AFTER the run — the
// ledger and its `.bak` — because a merge that silently wrote nothing is the defect the
// script exists to prevent.

type driveLedgerCase struct {
	Name         string            `json:"name"`
	Argv         []string          `json:"argv"`
	Stdin        string            `json:"stdin"`
	LedgerBefore *string           `json:"ledger_before"`
	LedgerKind   string            `json:"ledger_kind"`
	Stdout       string            `json:"stdout"`
	Stderr       string            `json:"stderr"`
	Exit         int               `json:"exit"`
	Files        map[string]string `json:"files"`
}

var (
	driveUsageLine    = regexp.MustCompile(`(?m)^usage:.*\n`)
	driveCorruptProse = regexp.MustCompile(`(?s)(cannot be parsed \()(.*?)(\) --)`)
	driveNotJSONProse = regexp.MustCompile(`(?s)(round payload is not JSON: ).*`)
)

// scrubProse removes the two places the interpreter's own wording is not a contract:
// Python's json decoder message and argparse's usage line. Everything else — including
// the OSError text and "top level is list, not an object" — is compared verbatim.
func scrubProse(text string) string {
	text = strings.ReplaceAll(text, "drive-ledger.py", "drive-ledger")
	text = driveUsageLine.ReplaceAllString(text, "<USAGE>\n")
	text = driveCorruptProse.ReplaceAllStringFunc(text, func(match string) string {
		groups := driveCorruptProse.FindStringSubmatch(match)
		reason := groups[2]
		if strings.HasPrefix(reason, "[Errno") || strings.HasPrefix(reason, "top level is ") {
			return match
		}
		return groups[1] + "<JSONERR>" + groups[3]
	})
	text = driveNotJSONProse.ReplaceAllString(text, "${1}<JSONERR>\n")
	return text
}

func loadDriveLedgerCases() []driveLedgerCase {
	body, err := os.ReadFile(filepath.Join("testdata", "cmdhelpers", "drive_ledger.json"))
	gomega.Expect(err).NotTo(gomega.HaveOccurred())
	var cases []driveLedgerCase
	gomega.Expect(json.Unmarshal(body, &cases)).To(gomega.Succeed())
	gomega.Expect(cases).NotTo(gomega.BeEmpty())
	return cases
}

var _ = ginkgo.Describe("drive-ledger parity", func() {
	ginkgo.It("matches the captured Python output", func() {
		for _, test := range loadDriveLedgerCases() {
			dir := ginkgo.GinkgoT().TempDir()
			ledger := filepath.Join(dir, "ledger.json")
			switch test.LedgerKind {
			case "text":
				gomega.Expect(os.WriteFile(ledger, []byte(*test.LedgerBefore), 0o600)).To(gomega.Succeed())
			case "dir":
				gomega.Expect(os.Mkdir(ledger, 0o700)).To(gomega.Succeed())
			}
			gomega.Expect(os.Setenv("SUPERVISOR_DRIVE_LEDGER", ledger)).To(gomega.Succeed())
			defer func() { _ = os.Unsetenv("SUPERVISOR_DRIVE_LEDGER") }()

			var stdout, stderr bytes.Buffer
			exit := driveledger.Run(test.Argv, strings.NewReader(test.Stdin), &stdout, &stderr)

			gomega.Expect(exit).To(gomega.Equal(test.Exit), test.Name+": exit")

			expected := strings.ReplaceAll(test.Stdout, "<ROOT>", dir)
			got := strings.ReplaceAll(stdout.String(), dir, "<ROOT>")
			if strings.HasPrefix(strings.TrimSpace(expected), "{") {
				var want, have any
				gomega.Expect(json.Unmarshal([]byte(expected), &want)).To(gomega.Succeed(), test.Name)
				gomega.Expect(json.Unmarshal(stdout.Bytes(), &have)).To(gomega.Succeed(), test.Name)
				gomega.Expect(have).To(gomega.Equal(want), test.Name+": stdout")
			} else {
				gomega.Expect(got).To(gomega.Equal(expected), test.Name+": stdout")
			}

			wantErr := scrubProse(test.Stderr)
			gotErr := scrubProse(strings.ReplaceAll(stderr.String(), dir, "<ROOT>"))
			gomega.Expect(gotErr).To(gomega.Equal(wantErr), test.Name+": stderr")

			for name, content := range test.Files {
				path := filepath.Join(dir, name)
				body, err := os.ReadFile(path)
				gomega.Expect(err).NotTo(gomega.HaveOccurred(), test.Name+": "+name+" written")
				gomega.Expect(string(body)).To(gomega.Equal(content), test.Name+": "+name)
			}
			for _, name := range []string{"ledger.json", "ledger.json.bak"} {
				if _, expected := test.Files[name]; expected {
					continue
				}
				info, err := os.Stat(filepath.Join(dir, name))
				if name == "ledger.json" {
					// The input ledger may be a directory (the EISDIR refusal case).
					gomega.Expect(err != nil || info.IsDir()).To(gomega.BeTrue(),
						test.Name+": ledger.json is not a file")
					continue
				}
				gomega.Expect(os.IsNotExist(err)).To(gomega.BeTrue(), test.Name+": "+name+" absent")
			}
		}
	})

	ginkgo.It("registers the helper", func() {
		gomega.Expect(subcommandNames()).To(gomega.ContainElement("drive-ledger"))
	})
})
