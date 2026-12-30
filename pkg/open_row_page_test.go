// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"context"
	"time"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

// pageRecordingOpenExecutor records the OpenRows the tick hands it.
type pageRecordingOpenExecutor struct {
	rows []OpenRow
}

func (p *pageRecordingOpenExecutor) OpenRequest(
	_ context.Context,
	_ []OpenRow,
	_ string,
) []OpenVerdict {
	return nil
}

func (p *pageRecordingOpenExecutor) OpenTick(
	_ context.Context,
	rows []OpenRow,
) []OpenVerdict {
	p.rows = rows
	return nil
}

// countingPageLister is a VaultScopedTaskLister that counts its list calls, so a
// spec can assert the open executor read the vault list or did not.
type countingPageLister struct {
	listCalls int
	rows      []VaultAPIRow
}

func (c *countingPageLister) ListVault(
	_ context.Context,
	_, _ string,
) ([]VaultAPIRow, error) {
	c.listCalls++
	return c.rows, nil
}

func (c *countingPageLister) Page(
	_ context.Context,
	_, _, _ string,
) (VaultAPIPage, error) {
	return VaultAPIPage{}, nil
}

var _ = ginkgo.Describe("the flagged row's OpenPage", func() {
	ctx := context.Background()

	ginkgo.It("uses the row's OpenPage in tick mode and does not list the vault", func() {
		lister := &countingPageLister{}
		exec, ok := NewOpenExecutor(OpenExecutorDeps{Pages: lister}).(*openExecutor)
		gomega.Expect(ok).To(gomega.BeTrue())
		row := FlaggedRow{
			Kind: OpenKindTask, Vault: "v", Name: "T", Flag: true, FlagSetBy: "operator",
			Role: "agent", RawRole: "agent", Mode: "headless", Status: "in_progress",
			Running: true, RunningSet: true, Path: "25 Tasks/T.md", PageCarried: true,
		}
		facts := exec.openRowFacts(ctx, Vault{Name: "v", Path: "/tmp/v"}, openRowFor(row, true), openModeTick, "")
		gomega.Expect(lister.listCalls).To(gomega.Equal(0))
		gomega.Expect(facts.Page.Found).To(gomega.BeTrue())
		gomega.Expect(facts.Page.Path).To(gomega.Equal("/tmp/v/25 Tasks/T.md"))
		gomega.Expect(facts.Page.Fields).To(gomega.HaveKeyWithValue("status", "in_progress"))
		gomega.Expect(facts.Page.Fields).To(gomega.HaveKeyWithValue("flag", "true"))
		gomega.Expect(facts.Page.Fields).To(gomega.HaveKeyWithValue("running", "true"))
	})

	ginkgo.It("reads the page fresh in request mode even when the row carries one", func() {
		lister := &countingPageLister{
			rows: []VaultAPIRow{{Title: "T", Path: "25 Tasks/T.md", Vault: "v"}},
		}
		exec, ok := NewOpenExecutor(OpenExecutorDeps{Pages: lister}).(*openExecutor)
		gomega.Expect(ok).To(gomega.BeTrue())
		row := FlaggedRow{
			Kind: OpenKindTask, Vault: "v", Name: "T", Flag: true,
			Path: "25 Tasks/T.md", PageCarried: true,
		}
		_ = exec.openRowFacts(ctx, Vault{Name: "v", Path: "/tmp/v"}, openRowFor(row, true), openModeRequest, "")
		gomega.Expect(lister.listCalls).To(gomega.Equal(1))
	})

	ginkgo.It("falls back to the vault list when the row carries no page", func() {
		lister := &countingPageLister{
			rows: []VaultAPIRow{{Title: "T", Path: "25 Tasks/T.md", Vault: "v"}},
		}
		exec, ok := NewOpenExecutor(OpenExecutorDeps{Pages: lister}).(*openExecutor)
		gomega.Expect(ok).To(gomega.BeTrue())
		row := OpenRow{Kind: OpenKindTask, Vault: "v", Name: "T"}
		facts := exec.openRowFacts(ctx, Vault{Name: "v", Path: "/tmp/v"}, row, openModeTick, "")
		gomega.Expect(lister.listCalls).To(gomega.Equal(1))
		gomega.Expect(facts.Page.Found).To(gomega.BeTrue())
	})

	ginkgo.It("renders the same fields the page reader renders for a task", func() {
		row := VaultAPIRow{
			ID: "id-1", Title: "T", Vault: "v", Path: "25 Tasks/T.md",
			Role: "agent", Mode: "headless", SessionID: "11111111-2222-3333-4444-555555555555",
			Flag: true, FlagSetBy: "operator", Running: true, RunningSet: true,
			Status: "in_progress", GoalLoop: true, Shipping: true, Target: "dev",
		}
		index := &openPageIndex{rows: map[string][]VaultAPIRow{"task": {row}}}
		page := readOpenPage(ctx, index, Vault{Name: "v", Path: "/tmp/v"}, OpenKindTask, "T")
		flagged := FlaggedRow{
			Kind: OpenKindTask, Vault: "v", Name: "T", Path: row.Path,
			Role: "agent", RawRole: "agent", Mode: "headless", SessionID: row.SessionID,
			Flag: true, FlagSetBy: "operator", Running: true, RunningSet: true,
			Status: "in_progress", GoalLoop: true, Shipping: true, Target: "dev",
			PageCarried: true,
		}
		got := flagged.OpenPage()
		gomega.Expect(got.Fields).To(gomega.Equal(page.Fields))
		// The row carries the vault-relative path; the executor makes it absolute.
		gomega.Expect(openPagePath(Vault{Name: "v", Path: "/tmp/v"}, got.Path)).
			To(gomega.Equal(page.Path))
	})

	ginkgo.It("emits the RAW role, never the normalised one", func() {
		// An empty raw role must stay absent from the fields: the open decision
		// refuses an invalid task role with undecidable-role and writes the default
		// back, which a normalised "agent" would hide.
		flagged := FlaggedRow{
			Kind: OpenKindTask, Vault: "v", Name: "T", Role: "agent", RawRole: "",
			PageCarried: true,
		}
		got := flagged.OpenPage()
		gomega.Expect(got.Fields).NotTo(gomega.HaveKey("role"))

		flagged.RawRole = "bogus"
		gomega.Expect(flagged.OpenPage().Fields).To(gomega.HaveKeyWithValue("role", "bogus"))
	})

	ginkgo.It("answers nil for a row whose own page could not be read or was never carried", func() {
		row := FlaggedRow{Kind: OpenKindTask, Vault: "v", Name: "T", RowError: "boom", PageCarried: true}
		gomega.Expect(row.OpenPage()).To(gomega.BeNil())
		gomega.Expect(openRowFor(row, true).Page).To(gomega.BeNil())

		// A row from the exec source or a fixture carries no page fields.
		uncarried := FlaggedRow{Kind: OpenKindTask, Vault: "v", Name: "T"}
		gomega.Expect(uncarried.OpenPage()).To(gomega.BeNil())
		gomega.Expect(openRowFor(uncarried, true).Page).To(gomega.BeNil())
	})
})

var _ = ginkgo.Describe("the tick's carried page freshness", func() {
	ctx := context.Background()

	row := FlaggedRow{
		Kind: OpenKindTask, Vault: "v", Name: "T", Flag: true, FlagSetBy: "operator",
		Role: "agent", RawRole: "agent", Path: "25 Tasks/T.md", PageCarried: true,
	}
	now := time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC)

	ginkgo.It("carries the page for a row set within the served-set bound", func() {
		exec := &pageRecordingOpenExecutor{}
		tick := &FlaggedTick{Open: exec, Now: fixedNow(now)}
		tick.openPending(
			ctx, []FlaggedRow{row}, []bool{false}, map[string]time.Time{}, now, true,
			&FlaggedTickResult{},
		)
		gomega.Expect(exec.rows).To(gomega.HaveLen(1))
		gomega.Expect(exec.rows[0].Page).NotTo(gomega.BeNil())
	})

	ginkgo.It("does not carry the page for a stale row set", func() {
		// A persisted set or a stale read after predicate failures is older than
		// the served-set bound: the page must be read fresh so a page change since
		// the read still reaches the open refusals.
		exec := &pageRecordingOpenExecutor{}
		tick := &FlaggedTick{Open: exec, Now: fixedNow(now)}
		tick.openPending(
			ctx, []FlaggedRow{row}, []bool{false}, map[string]time.Time{}, now, false,
			&FlaggedTickResult{},
		)
		gomega.Expect(exec.rows).To(gomega.HaveLen(1))
		gomega.Expect(exec.rows[0].Page).To(gomega.BeNil())
	})
})
