// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"bytes"
	"context"
	stderrors "errors"
	"path/filepath"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

// phasePreconditionLister is a VaultScopedTaskLister over a fixed row set, so the
// CLI's page→row resolution is tested without a running vault-api.
type phasePreconditionLister struct {
	rows  []VaultAPIRow
	err   error
	vault string
}

func (f *phasePreconditionLister) ListVault(
	_ context.Context, _, vault string,
) ([]VaultAPIRow, error) {
	f.vault = vault
	if f.err != nil {
		return nil, f.err
	}
	return f.rows, nil
}

func (f *phasePreconditionLister) Page(
	context.Context, string, string, string,
) (VaultAPIPage, error) {
	return VaultAPIPage{}, nil
}

// phasePreconditionSuite pins the three verdicts and the boundaries between them, so the
// parity fixture run is not the only evidence a branch still behaves.
//
// The row is the typed projection vault-api serves; the page's own parsing (quotes,
// inline comments, YAML booleans) is vault-api's job now, so those cases moved with it.

var _ = ginkgo.Describe("phase-precondition", func() {
	row := func(phase string, flag bool, flagSetBy string) *VaultAPIRow {
		return &VaultAPIRow{Phase: phase, Flag: flag, FlagSetBy: flagSetBy}
	}

	ginkgo.DescribeTable("verdict",
		func(subject *VaultAPIRow, branch, wantVerdict, wantPhase string) {
			verdict, phase := PhasePreconditionVerdict(subject, branch)
			gomega.Expect(verdict).To(gomega.Equal(wantVerdict))
			gomega.Expect(phase).To(gomega.Equal(wantPhase))
		},
		ginkgo.Entry("execution arms", row("execution", false, ""), "goal", "arm", "execution"),
		ginkgo.Entry("operator-flagged todo runs the gate",
			row("todo", true, "operator"), "goal", "run-gate", "todo"),
		ginkgo.Entry("operator-flagged planning runs the gate",
			row("planning", true, "operator"), "topic", "run-gate", "planning"),
		ginkgo.Entry("legacy flag runs the gate",
			row("todo", true, "legacy"), "goal", "run-gate", "todo"),
		ginkgo.Entry("agent-flagged todo refuses",
			row("todo", true, "agent"), "goal", "refuse", "todo"),
		ginkgo.Entry("unflagged todo refuses", row("todo", false, ""), "goal", "refuse", "todo"),
		ginkgo.Entry("absent phase refuses", row("", true, "operator"), "goal", "refuse", ""),
		ginkgo.Entry("terminal phase refuses", row("done", false, ""), "goal", "refuse", "done"),
		ginkgo.Entry("phase is case-folded", row("Execution", false, ""), "goal", "arm", "execution"),
	)

	ginkgo.It("refuses an unreadable page", func() {
		verdict, phase := PhasePreconditionVerdict(nil, "goal")
		gomega.Expect(verdict).To(gomega.Equal(PhasePreconditionRefuse))
		gomega.Expect(phase).To(gomega.BeEmpty())
	})

	ginkgo.Describe("RunPhasePrecondition", func() {
		var (
			ctx         context.Context
			root        string
			vaultLister VaultLister
		)

		ginkgo.BeforeEach(func() {
			ctx = context.Background()
			root = ginkgo.GinkgoT().TempDir()
			vaultLister = &countingVaultLister{vaults: []Vault{{Name: "v", Path: root}}}
		})

		ginkgo.It("prints the verdict for the row the page resolves to", func() {
			page := filepath.Join(root, "24 Goals", "g.md")
			lister := &phasePreconditionLister{rows: []VaultAPIRow{
				{Path: "24 Goals/g.md", Phase: "execution"},
			}}
			var out, errOut bytes.Buffer
			code := RunPhasePrecondition(ctx, lister, vaultLister, page, "goal", &out, &errOut)
			gomega.Expect(code).To(gomega.Equal(0))
			gomega.Expect(out.String()).To(gomega.Equal(
				"verdict=arm phase=execution gate=/vault-cli:execute-goal\n"))
		})

		ginkgo.It("refuses when the page is not in the index", func() {
			page := filepath.Join(root, "24 Goals", "missing.md")
			lister := &phasePreconditionLister{rows: []VaultAPIRow{
				{Path: "24 Goals/other.md", Phase: "execution"},
			}}
			var out, errOut bytes.Buffer
			code := RunPhasePrecondition(ctx, lister, vaultLister, page, "goal", &out, &errOut)
			gomega.Expect(code).To(gomega.Equal(0))
			gomega.Expect(out.String()).To(gomega.Equal(
				"verdict=refuse phase=none gate=/vault-cli:execute-goal\n"))
		})

		ginkgo.It("refuses when vault-api errors", func() {
			page := filepath.Join(root, "24 Goals", "g.md")
			lister := &phasePreconditionLister{err: stderrors.New("outage")}
			var out, errOut bytes.Buffer
			code := RunPhasePrecondition(ctx, lister, vaultLister, page, "goal", &out, &errOut)
			gomega.Expect(code).To(gomega.Equal(0))
			gomega.Expect(out.String()).To(gomega.ContainSubstring("verdict=refuse"))
		})

		ginkgo.It("exits 2 on an unknown branch", func() {
			var out, errOut bytes.Buffer
			code := RunPhasePrecondition(ctx, &phasePreconditionLister{}, vaultLister, "x", "task", &out, &errOut)
			gomega.Expect(code).To(gomega.Equal(2))
			gomega.Expect(errOut.String()).To(gomega.ContainSubstring("goal or topic"))
		})
	})
})
