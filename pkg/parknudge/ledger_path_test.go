// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package parknudge_test

import (
	"context"
	"os"
	"path/filepath"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/bborbe/claude-supervisor/pkg/parknudge"
)

// The ledger moved off the shared `~/.claude/state` root into the service state
// root. These specs pin the default's per-call XDG resolution (the Go port and
// the former scripts/park-nudge.py resolved the same path) and the legacy
// fallback that keeps a pre-move ledger suppressing its nudges.
var _ = Describe("ledger path", func() {
	It("honours XDG_STATE_HOME per call, not at init", func() {
		first := GinkgoT().TempDir()
		second := GinkgoT().TempDir()
		GinkgoT().Setenv("XDG_STATE_HOME", first)
		Expect(parknudge.DefaultLedgerPath()).To(Equal(
			filepath.Join(first, "claude-supervisor", "park-nudge", "ledger.json")))
		GinkgoT().Setenv("XDG_STATE_HOME", second)
		Expect(parknudge.DefaultLedgerPath()).To(Equal(
			filepath.Join(second, "claude-supervisor", "park-nudge", "ledger.json")))
	})

	It("falls back to ~/.local/state when XDG_STATE_HOME is unset", func() {
		home := GinkgoT().TempDir()
		GinkgoT().Setenv("HOME", home)
		GinkgoT().Setenv("XDG_STATE_HOME", "")
		Expect(parknudge.DefaultLedgerPath()).To(Equal(
			filepath.Join(home, ".local", "state", "claude-supervisor", "park-nudge", "ledger.json")))
		Expect(parknudge.LegacyLedgerPath()).To(Equal(
			filepath.Join(home, ".claude", "state", "park-nudge", "ledger.json")))
	})

	It("reads a legacy ledger at the default path and writes the next one to the new path", func() {
		ctx := context.Background()
		home := GinkgoT().TempDir()
		GinkgoT().Setenv("HOME", home)
		GinkgoT().Setenv("XDG_STATE_HOME", "")

		legacy := parknudge.LegacyLedgerPath()
		Expect(parknudge.WriteLedger(ctx, legacy, parknudge.Ledger{
			"a": {Nudged: true, LastQuiet: 40, Episode: strPtr("2026-12-13T10:00:00+01:00")},
		})).To(Succeed())

		reading := []byte(`{"sessions":[{"bucket":"watching","sid":"a","name":"W","status":"idle","watching_min":40,"watching_since":"2026-12-13T10:00:00+01:00"}]}`)
		res, err := parknudge.Run(ctx, reading, baseOpts(), parknudge.DefaultLedgerPath(), false)
		Expect(err).NotTo(HaveOccurred())
		Expect(res.Nudges).To(BeEmpty())
		Expect(res.Stats.Suppressed).To(Equal(1))

		_, statErr := os.Stat(parknudge.DefaultLedgerPath())
		Expect(statErr).NotTo(HaveOccurred())
	})
})
