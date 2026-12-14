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

	"github.com/bborbe/claude-supervisor/pkg/taskclaim"
)

// Parity test for `task-claim`, asserted against the fixture captured from the Python
// (`testdata/cmdhelpers/capture_batch16.py`) before it was deleted.
//
// ⚠️ The fixture is the oracle and is never regenerated from this code — that would
// make the comparison self-referential.
//
// The fixture records the INPUTS as well as the run: the ledger it was seeded with, the
// goal→manager map the `manager-for.py` stub answered from, and the exit code the
// `vault-cli` stub returned. The test feeds those into the dependency seams, so it never
// execs a script and the rollback branch is exercised the same way it was captured.

// taskClaimCase is one fixture case.
type taskClaimCase struct {
	Name         string          `json:"name"`
	Args         []string        `json:"args"`
	Managers     map[string]string `json:"managers"`
	Seed         json.RawMessage `json:"seed"`
	VaultCLIExit int             `json:"vault_cli_exit"`
	Stdout       string          `json:"stdout"`
	Stderr       string          `json:"stderr"`
	Exit         int             `json:"exit"`
	LedgerAfter  json.RawMessage `json:"ledger_after"`
	// HeldOut marks the one case the replay SKIPS, so DoD3's live invocation is the
	// first time the port meets it. Without it every case in the suite was written
	// against the same fixture the code was written from.
	HeldOut bool `json:"held_out"`
}

// loadTaskClaimCases decodes the sixteenth-batch fixture file.
func loadTaskClaimCases() []taskClaimCase {
	body, err := os.ReadFile(filepath.Join("testdata", "cmdhelpers", "task_claim.json"))
	gomega.Expect(err).NotTo(gomega.HaveOccurred())
	var cases []taskClaimCase
	gomega.Expect(json.Unmarshal(body, &cases)).To(gomega.Succeed())
	gomega.Expect(cases).NotTo(gomega.BeEmpty())
	return cases
}

// capturedNow is the fallback instant for a case whose ledger records no claim — the
// rollback case writes one and then removes it, so its timestamp never reaches the
// file. Every other case takes its `claimed_at` from the fixture's own ledger, which is
// the Python's real clock and therefore the only value that compares byte for byte.
const capturedNow = "2026-12-13T10:00:00Z"

// decoderDetail matches the JSON decoder's own prose inside an unreadable-ledger
// refusal, which differs between Python and Go and is not part of the contract.
var decoderDetail = regexp.MustCompile(`cannot read <LEDGER>: .* \(UNKNOWN`)

// claimedAtFromLedger reads the `claimed_at` the captured ledger carries, if any.
func claimedAtFromLedger(ledgerAfter json.RawMessage) string {
	var payload struct {
		Claims map[string]map[string]any `json:"claims"`
	}
	if err := json.Unmarshal(ledgerAfter, &payload); err != nil {
		return capturedNow
	}
	for _, entry := range payload.Claims {
		if value, ok := entry["claimed_at"].(string); ok && value != "" {
			return value
		}
	}
	return capturedNow
}

var _ = ginkgo.Describe("task-claim parity", func() {
	ginkgo.It("matches the captured Python output", func() {
		// ⚠️ The capture ran with both session-id variables unset (its harness pops
		// them), and the port's `sessionID` falls back to them. Without clearing them
		// here the replay inherits THIS session's id and the "no --manager-session-id"
		// case records a value where the fixture records null.
		ginkgo.GinkgoT().Setenv("CLAUDE_CODE_SESSION_ID", "")
		ginkgo.GinkgoT().Setenv("CLAUDE_SESSION_ID", "")
		replayed := 0
		for _, test := range loadTaskClaimCases() {
			if test.HeldOut {
				// ⚠️ Skipped on purpose: DoD3 runs it live. A case that is in both the
				// suite and the fixture it was written from proves nothing about
				// generalisation.
				continue
			}
			replayed++
			ledgerPath := filepath.Join(ginkgo.GinkgoT().TempDir(), "task-claims.json")
			if len(test.Seed) > 0 && string(test.Seed) != "null" {
				gomega.Expect(os.WriteFile(ledgerPath, test.Seed, 0o600)).To(gomega.Succeed())
			}
			if string(test.LedgerAfter) == `"UNPARSEABLE"` {
				// The broken-ledger case seeds a file that is not JSON at all; it is
				// the one input a JSON fixture cannot carry literally.
				gomega.Expect(os.WriteFile(ledgerPath, []byte("not json at all"), 0o600)).
					To(gomega.Succeed())
			}

			deps := taskclaim.Deps{
				ManagerFor: func(goal, _ string) (string, bool, string) {
					if owner, ok := test.Managers[goal]; ok {
						return owner, true, ""
					}
					return "", false, "manager-for.py exited 2 (fleet UNKNOWN): no live manager for " + goal
				},
				SetAssignee: func(_, _, _ string) (int, string) {
					return test.VaultCLIExit, ""
				},
				Now: func() string { return claimedAtFromLedger(test.LedgerAfter) },
			}

			var stdout, stderr bytes.Buffer
			exit := taskclaim.Run(test.Args, &stdout, &stderr, ledgerPath, deps)

			gomega.Expect(exit).To(gomega.Equal(test.Exit), test.Name+": exit")
			gomega.Expect(stdout.String()).To(gomega.Equal(test.Stdout), test.Name+": stdout")
			// ⚠️ The decoder's own wording is scrubbed, and only that: Python says
			// "Expecting value: line 1 column 1 (char 0)" where Go says "invalid
			// character 'o' in literal null". The contract is the prefix and the
			// "(UNKNOWN, not empty)" suffix — the parser's prose is not, and no
			// consumer parses it.
			scrubDetail := func(text string) string {
				text = strings.ReplaceAll(text, ledgerPath, "<LEDGER>")
				return decoderDetail.ReplaceAllString(text, "cannot read <LEDGER>: <DETAIL> (UNKNOWN")
			}
			gomega.Expect(scrubDetail(stderr.String())).
				To(gomega.Equal(scrubDetail(test.Stderr)), test.Name+": stderr")

			// The ledger after the run is the rollback's only witness: a claim that
			// must be gone again looks identical on stdout to one that never ran.
			body, readErr := os.ReadFile(ledgerPath)
			if string(test.LedgerAfter) == "null" {
				gomega.Expect(os.IsNotExist(readErr)).To(gomega.BeTrue(), test.Name+": no ledger")
				continue
			}
			if string(test.LedgerAfter) == `"UNPARSEABLE"` {
				// The refusal must leave the broken file untouched: rewriting it into a
				// valid empty ledger would silently destroy the evidence that something
				// is wrong.
				gomega.Expect(string(body)).To(gomega.Equal("not json at all"), test.Name+": ledger untouched")
				continue
			}
			gomega.Expect(readErr).NotTo(gomega.HaveOccurred(), test.Name+": ledger exists")
			var actual any
			gomega.Expect(json.Unmarshal(body, &actual)).To(gomega.Succeed(), test.Name+": ledger parses")
			var expected any
			gomega.Expect(json.Unmarshal(test.LedgerAfter, &expected)).To(gomega.Succeed())
			gomega.Expect(actual).To(gomega.Equal(expected), test.Name+": ledger")
		}
		// Every non-held-out case must have run. A bare `> 10` would pass while a
		// later edit silently skipped half the fixture.
		all := loadTaskClaimCases()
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
		gomega.Expect(subcommandNames()).To(gomega.ContainElement("task-claim"))
	})
})
