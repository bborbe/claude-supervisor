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

	"github.com/bborbe/claude-supervisor/pkg/undertargetstate"
)

// Parity test for `under-target-state`, asserted against the fixture captured from the
// Python (`testdata/cmdhelpers/capture_batch17.py`) before it was deleted.
//
// ⚠️ The fixture is the oracle and is never regenerated from this code — that would make
// the comparison self-referential.
//
// No dependency seams are injected, and none are needed: this helper is pure stdlib — a
// hash, a JSON file and a verdict — so `--state-dir` and `--now` fully determine every
// case. That is also why the test can assert the state file's CONTENT after each run:
// the verdict's two arms (`unknown` re-posts, absence fails closed) differ only there.

// underTargetCase is one fixture case.
type underTargetCase struct {
	Name       string          `json:"name"`
	Args       []string        `json:"args"`
	Seed       json.RawMessage `json:"seed"`
	Corrupt    bool            `json:"corrupt"`
	Stdout     string          `json:"stdout"`
	Stderr     string          `json:"stderr"`
	Exit       int             `json:"exit"`
	StateAfter json.RawMessage `json:"state_after"`
	HeldOut    bool            `json:"held_out"`
}

// loadUnderTargetCases decodes the seventeenth-batch fixture file.
func loadUnderTargetCases() []underTargetCase {
	body, err := os.ReadFile(filepath.Join("testdata", "cmdhelpers", "under_target_state.json"))
	gomega.Expect(err).NotTo(gomega.HaveOccurred())
	var cases []underTargetCase
	gomega.Expect(json.Unmarshal(body, &cases)).To(gomega.Succeed())
	gomega.Expect(cases).NotTo(gomega.BeEmpty())
	return cases
}

const underTargetTopic = "manager-layer"

// argparseBlock matches Python's usage block, a runtime artifact rather than a contract:
// the program name and the wrapped option list differ by interpreter version.
var argparseBlock = regexp.MustCompile(`(?s)^usage:.*?error:.*\n`)

// stateDecoderDetail matches the JSON decoder's own prose inside an unreadable-state
// refusal. It is a second pattern rather than a shared one because the two messages differ
// in their prefix and their tail; only the decoder's words are in common.
var stateDecoderDetail = regexp.MustCompile(`is unreadable \(.*\); ` + "`… clear`")

var _ = ginkgo.Describe("under-target-state parity", func() {
	ginkgo.It("matches the captured Python output", func() {
		replayed := 0
		for _, test := range loadUnderTargetCases() {
			if test.HeldOut {
				// Skipped on purpose: DoD3 runs it live. A case that is in both the suite
				// and the fixture it was written from proves nothing about generalisation.
				continue
			}
			replayed++
			dir := ginkgo.GinkgoT().TempDir()
			statePath := filepath.Join(dir, underTargetTopic+".json")
			if test.Corrupt {
				gomega.Expect(os.WriteFile(statePath, []byte("not json at all"), 0o600)).To(gomega.Succeed())
			} else if len(test.Seed) > 0 && string(test.Seed) != "null" {
				gomega.Expect(os.WriteFile(statePath, test.Seed, 0o600)).To(gomega.Succeed())
			}

			var stdout, stderr bytes.Buffer
			exit := undertargetstate.Run(test.Args, &stdout, &stderr, dir)

			scrub := func(text string) string {
				text = strings.ReplaceAll(text, dir, "<STATE>")
				// ⚠️ Only the JSON decoder's own prose is normalised, and only inside the
				// unreadable-state refusal: Python says "Expecting value: line 1 column 1
				// (char 0)" where Go says "invalid character 'o' in literal null". The
				// contract is the prefix and the "`… clear` it to start over" tail — no
				// consumer parses the parser's wording.
				text = stateDecoderDetail.ReplaceAllString(text, "is unreadable (<DETAIL>);")
				// argparse's usage block is a Python-runtime artifact, not a contract: the
				// program name and the wrapped option list differ by interpreter version.
				// The contract is the exit code and the word "required".
				return argparseBlock.ReplaceAllString(text, "<ARGPARSE>")
			}
			gomega.Expect(exit).To(gomega.Equal(test.Exit), test.Name+": exit")
			gomega.Expect(scrub(stdout.String())).To(gomega.Equal(test.Stdout), test.Name+": stdout")
			gomega.Expect(scrub(stderr.String())).To(gomega.Equal(scrub(test.Stderr)), test.Name+": stderr")

			body, readErr := os.ReadFile(statePath)
			if string(test.StateAfter) == "null" {
				gomega.Expect(os.IsNotExist(readErr)).To(gomega.BeTrue(), test.Name+": no state")
				continue
			}
			if string(test.StateAfter) == `"CORRUPT"` {
				gomega.Expect(string(body)).To(gomega.Equal("not json at all"), test.Name+": state untouched")
				continue
			}
			gomega.Expect(readErr).NotTo(gomega.HaveOccurred(), test.Name+": state exists")
			var actual any
			gomega.Expect(json.Unmarshal(body, &actual)).To(gomega.Succeed(), test.Name+": state parses")
			var expected any
			gomega.Expect(json.Unmarshal(test.StateAfter, &expected)).To(gomega.Succeed())
			gomega.Expect(actual).To(gomega.Equal(expected), test.Name+": state")
		}

		all := loadUnderTargetCases()
		heldOut := 0
		for _, test := range all {
			if test.HeldOut {
				heldOut++
			}
		}
		gomega.Expect(heldOut).To(gomega.Equal(1), "exactly one case is held out for DoD3")
		gomega.Expect(replayed).To(gomega.Equal(len(all)-heldOut), "every other case replayed")
	})

	ginkgo.It("registers the helper", func() {
		gomega.Expect(subcommandNames()).To(gomega.ContainElement("under-target-state"))
	})
})
