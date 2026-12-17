// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package main

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"

	"github.com/bborbe/claude-supervisor/pkg"
	"github.com/bborbe/claude-supervisor/pkg/takeoverleg"
)

// Parity test for `takeover-leg`, asserted against the fixture captured from the
// Python (`testdata/cmdhelpers/capture_batch35.py`) before it was deleted.
//
// ⚠️ The fixture is the oracle and is never regenerated from this code.

type takeoverLegOwn struct {
	Verdict   string `json:"verdict"`
	Reason    string `json:"reason"`
	Session   string `json:"session"`
	Loop      string `json:"loop"`
	SessionID string `json:"session_id"`
	Detail    string `json:"detail"`
}

type takeoverLegOutcome struct {
	Tier string          `json:"tier"`
	Own  *takeoverLegOwn `json:"own"`
}

type takeoverLegCase struct {
	Name    string              `json:"name"`
	HeldOut bool                `json:"held_out"`
	Index   int                 `json:"index"`
	Argv    []string            `json:"argv"`
	Outcome *takeoverLegOutcome `json:"outcome"`
	Exit    int                 `json:"exit"`
	Stdout  string              `json:"stdout"`
	Stderr  string              `json:"stderr"`
}

func loadTakeoverLegCases() []takeoverLegCase {
	body, err := os.ReadFile(filepath.Join("testdata", "cmdhelpers", "takeover_leg.json"))
	gomega.Expect(err).NotTo(gomega.HaveOccurred())
	var cases []takeoverLegCase
	gomega.Expect(json.Unmarshal(body, &cases)).To(gomega.Succeed())
	gomega.Expect(cases).NotTo(gomega.BeEmpty())
	return cases
}

// scrubTakeoverLeg replaces the argparse program name with the subcommand name.
// The Python's usage/help wrapping and option layout are identical to the Go's
// (both are fixed text), so only the `.py` suffix is scrubbed.
func scrubTakeoverLeg(text string) string {
	return strings.ReplaceAll(text, "takeover-leg.py", "takeover-leg")
}

func takeoverLegResolver(outcome *takeoverLegOutcome) takeoverleg.Resolver {
	return func(
		_ context.Context, _ string, _, _ []string, _, _ string,
	) (string, *pkg.Ownership, []pkg.FellThrough) {
		if outcome == nil {
			return takeoverleg.TierFleet, nil, nil
		}
		if outcome.Own == nil {
			return outcome.Tier, nil, nil
		}
		return outcome.Tier, &pkg.Ownership{
			Verdict:   outcome.Own.Verdict,
			Reason:    outcome.Own.Reason,
			Session:   outcome.Own.Session,
			Loop:      outcome.Own.Loop,
			SessionID: outcome.Own.SessionID,
			Detail:    outcome.Own.Detail,
		}, nil
	}
}

var _ = ginkgo.Describe("takeover-leg parity", func() {
	ginkgo.It("matches the captured Python output", func() {
		cases := loadTakeoverLegCases()
		heldOut := 0
		for _, test := range cases {
			if test.HeldOut {
				heldOut++
				continue
			}
			dir := ginkgo.GinkgoT().TempDir()
			gomega.Expect(os.MkdirAll(filepath.Join(dir, "vault"), 0o700)).To(gomega.Succeed())
			argv := make([]string, 0, len(test.Argv))
			for _, argument := range test.Argv {
				argv = append(argv, strings.ReplaceAll(argument, "<ROOT>", dir))
			}
			var stdout, stderr bytes.Buffer
			exit := takeoverleg.RunWithResolver(
				context.Background(), takeoverLegResolver(test.Outcome), argv, &stdout, &stderr,
			)
			gomega.Expect(exit).To(gomega.Equal(test.Exit), test.Name+": exit")
			gotOut := scrubTakeoverLeg(strings.ReplaceAll(stdout.String(), dir, "<ROOT>"))
			gomega.Expect(gotOut).To(gomega.Equal(scrubTakeoverLeg(test.Stdout)), test.Name+": stdout")
			gotErr := scrubTakeoverLeg(strings.ReplaceAll(stderr.String(), dir, "<ROOT>"))
			gomega.Expect(gotErr).To(gomega.Equal(scrubTakeoverLeg(test.Stderr)), test.Name+": stderr")
		}
		gomega.Expect(heldOut).To(gomega.Equal(1), "exactly one held-out case")
	})

	ginkgo.It("registers the helper", func() {
		gomega.Expect(subcommandNames()).To(gomega.ContainElement("takeover-leg"))
	})
})
