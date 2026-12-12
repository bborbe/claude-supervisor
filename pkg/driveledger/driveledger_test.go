// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package driveledger_test

import (
	"bufio"
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"

	"github.com/bborbe/claude-supervisor/pkg/driveledger"
)

// parityCase is one recorded Python invocation. The fixture was captured by
// testdata/capture_fixture.py from scripts/drive-ledger.py before it was deleted.
type parityCase struct {
	Name   string            `json:"name"`
	Argv   []string          `json:"argv"`
	Files  map[string]string `json:"files"`
	Stdin  string            `json:"stdin"`
	Exit   int               `json:"exit"`
	Stdout string            `json:"stdout"`
	Stderr string            `json:"stderr"`
	After  map[string]string `json:"after"`
}

// loadParity reads every recorded case.
func loadParity() []parityCase {
	file, err := os.Open(filepath.Join("testdata", "parity.jsonl"))
	gomega.Expect(err).To(gomega.BeNil())
	defer func() { _ = file.Close() }()

	cases := make([]parityCase, 0, 32)
	scanner := bufio.NewScanner(file)
	scanner.Buffer(make([]byte, 0, 64*1024), 4*1024*1024)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}
		var one parityCase
		gomega.Expect(json.Unmarshal([]byte(line), &one)).To(gomega.Succeed())
		cases = append(cases, one)
	}
	gomega.Expect(scanner.Err()).To(gomega.Succeed())
	gomega.Expect(cases).ToNot(gomega.BeEmpty())
	return cases
}

var _ = ginkgo.Describe("drive-ledger parity", func() {
	ginkgo.It("replays every case captured from the Python", func() {
		cases := loadParity()
		ginkgo.By("covering both subcommands, a success and a refusal, and every verdict class")
		gomega.Expect(cases).To(gomega.HaveLen(29))

		for _, testCase := range cases {
			testCase := testCase
			ginkgo.By(testCase.Name)

			tmp := ginkgo.GinkgoT().TempDir()
			for name, content := range testCase.Files {
				gomega.Expect(os.WriteFile(
					filepath.Join(tmp, name), []byte(content), 0o600,
				)).To(gomega.Succeed())
			}
			ginkgo.GinkgoT().Setenv("SUPERVISOR_DRIVE_LEDGER", filepath.Join(tmp, "ledger.json"))

			var out, errOut bytes.Buffer
			code := driveledger.Run(
				testCase.Argv, strings.NewReader(testCase.Stdin), &out, &errOut,
			)

			gomega.Expect(code).To(gomega.Equal(testCase.Exit), "exit code for %s", testCase.Name)
			gomega.Expect(normalise(tmp, out.String())).To(
				gomega.Equal(testCase.Stdout), "stdout for %s", testCase.Name)

			// SC1 pins stdout and the exit code. stderr is not byte-identical
			// because Python's json module words its decode errors differently;
			// a refusal must still SAY something, and it must not be empty.
			if testCase.Exit != 0 {
				gomega.Expect(errOut.String()).ToNot(gomega.BeEmpty(), "stderr for %s", testCase.Name)
			}

			ledger := filepath.Join(tmp, "ledger.json")
			want, recorded := testCase.After["ledger.json"]
			if !recorded {
				_, err := os.Stat(ledger)
				gomega.Expect(os.IsNotExist(err)).To(gomega.BeTrue(),
					"%s must not create a ledger", testCase.Name)
				continue
			}
			raw, err := os.ReadFile(ledger)
			gomega.Expect(err).To(gomega.BeNil())
			gomega.Expect(normalise(tmp, string(raw))).To(
				gomega.Equal(want), "ledger bytes after %s", testCase.Name)
		}
	})
})

// normalise replaces the case's temp dir with the fixture's placeholder, so a
// path in a message does not make the comparison environment-dependent.
func normalise(tmp, text string) string {
	return strings.ReplaceAll(text, tmp, "<TMP>")
}

var _ = ginkgo.Describe("drive-ledger shape", func() {
	ginkgo.It("writes the canonical shape only, dropping legacy flat rows", func() {
		tmp := ginkgo.GinkgoT().TempDir()
		ledger := filepath.Join(tmp, "ledger.json")
		ginkgo.GinkgoT().Setenv("SUPERVISOR_DRIVE_LEDGER", ledger)
		gomega.Expect(os.WriteFile(ledger, []byte(
			`{"abc12345": {"sid": "abc12345", "verdict": "finished", "open_boxes": 0}}`,
		), 0o600)).To(gomega.Succeed())

		var out, errOut bytes.Buffer
		code := driveledger.Run([]string{"merge"}, strings.NewReader(
			`{"round": "r1", "entries": [{"session_id": "def67890", "verdict": "revive"}]}`,
		), &out, &errOut)
		gomega.Expect(code).To(gomega.Equal(0))
		gomega.Expect(out.String()).To(gomega.Equal("ledger written: 2 entries · r1 · bak: yes\n"))

		raw, err := os.ReadFile(ledger)
		gomega.Expect(err).To(gomega.BeNil())
		gomega.Expect(string(raw)).To(gomega.ContainSubstring(`"session_id": "abc12345"`))
		gomega.Expect(string(raw)).ToNot(gomega.ContainSubstring(`"abc12345": {`))
	})

	ginkgo.It("leaves an absent ledger absent on a refused read", func() {
		tmp := ginkgo.GinkgoT().TempDir()
		ginkgo.GinkgoT().Setenv("SUPERVISOR_DRIVE_LEDGER", filepath.Join(tmp, "ledger.json"))

		var out, errOut bytes.Buffer
		code := driveledger.Run([]string{"read"}, strings.NewReader(""), &out, &errOut)
		gomega.Expect(code).To(gomega.Equal(0))
		gomega.Expect(out.String()).To(gomega.Equal("{\n  \"entries\": [],\n  \"round\": null\n}\n"))
	})

	ginkgo.It("refuses an unknown subcommand", func() {
		var out, errOut bytes.Buffer
		code := driveledger.Run([]string{"nope"}, strings.NewReader(""), &out, &errOut)
		gomega.Expect(code).To(gomega.Equal(driveledger.Refused))
		gomega.Expect(errOut.String()).To(gomega.ContainSubstring("invalid choice"))
	})
})
