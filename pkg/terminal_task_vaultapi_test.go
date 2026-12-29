// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"context"
	stderrors "errors"
	"os"
	"path/filepath"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"

	"github.com/bborbe/claude-supervisor/pkg/sweepgate"
)

// fakeTaskLister is a VaultScopedTaskLister driven by a fixture, so a spec can
// make the API and the disk disagree on purpose.
type fakeTaskLister struct {
	rows      []VaultAPIRow
	pages     map[string]VaultAPIPage
	listErr   error
	fieldsErr error
	pageErr   error

	listCalls  int
	listKind   string
	listVault  string
	fieldsAsks [][]string
	pageIDArgs []string
	// pageTexts serves the page-text read by vault-relative path (a task's log
	// file); a path not in the map is a 404, which is "no log file".
	pageTexts map[string]string
}

// PageTextInVault serves the log-file read by vault-relative path.
func (f *fakeTaskLister) PageTextInVault(
	_ context.Context, _, relPath string,
) (string, bool, error) {
	content, ok := f.pageTexts[relPath]
	if !ok {
		return "", false, nil
	}
	return content, true, nil
}

func (f *fakeTaskLister) ListVault(
	_ context.Context,
	kind string,
	vault string,
) ([]VaultAPIRow, error) {
	f.listCalls++
	f.listKind = kind
	f.listVault = vault
	if f.listErr != nil {
		return nil, f.listErr
	}
	return f.rows, nil
}

func (f *fakeTaskLister) ListVaultFields(
	_ context.Context,
	kind string,
	vault string,
	fields []string,
) ([]VaultAPIRow, error) {
	f.listCalls++
	f.listKind = kind
	f.listVault = vault
	f.fieldsAsks = append(f.fieldsAsks, append([]string(nil), fields...))
	if f.fieldsErr != nil {
		return nil, f.fieldsErr
	}
	if f.listErr != nil {
		return nil, f.listErr
	}
	return f.rows, nil
}

// unprojectedTaskLister is a VaultScopedTaskLister that serves no field
// projection, standing in for a client without ListVaultFields.
type unprojectedTaskLister struct {
	list *fakeTaskLister
}

func (u unprojectedTaskLister) ListVault(
	ctx context.Context, kind, vault string,
) ([]VaultAPIRow, error) {
	return u.list.ListVault(ctx, kind, vault)
}

func (u unprojectedTaskLister) Page(
	ctx context.Context, kind, id, vault string,
) (VaultAPIPage, error) {
	return u.list.Page(ctx, kind, id, vault)
}

func (f *fakeTaskLister) Page(
	_ context.Context,
	_ string,
	id, _ string,
) (VaultAPIPage, error) {
	f.pageIDArgs = append(f.pageIDArgs, id)
	if f.pageErr != nil {
		return VaultAPIPage{}, f.pageErr
	}
	return f.pages[id], nil
}

var _ = ginkgo.Describe("vaultAPIAnchoredTaskResolver", func() {
	const sessionID = "11111111-1111-1111-1111-111111111111"

	var (
		ctx    context.Context
		lister *fakeTaskLister
	)

	ginkgo.BeforeEach(func() {
		ctx = context.Background()
		lister = &fakeTaskLister{
			pages: map[string]VaultAPIPage{},
		}
	})

	ginkgo.It("resolves the task whose row carries the session id", func() {
		lister.rows = []VaultAPIRow{
			{ID: "other", Title: "Other", Path: "25 Tasks/Other.md", SessionID: "someone-else"},
			{
				ID:        "abc",
				Title:     "Anchored",
				Path:      "25 Tasks/Anchored.md",
				Status:    "in_progress",
				DeferDate: "2026-12-20",
				SessionID: sessionID,
			},
		}
		lister.pages["abc"] = VaultAPIPage{Body: "\n# Progress\n\n- [x] one\n"}

		resolved, err := NewVaultAPIAnchoredTaskResolver(lister, []string{"private-personal"}).
			Resolve(ctx, sessionID)
		gomega.Expect(err).To(gomega.BeNil())
		gomega.Expect(resolved.Matches).To(gomega.Equal(1))
		gomega.Expect(resolved.Path).To(gomega.Equal("25 Tasks/Anchored.md"))
		gomega.Expect(resolved.Status).To(gomega.Equal("in_progress"))
		gomega.Expect(resolved.DeferDate).To(gomega.Equal("2026-12-20"))
		gomega.Expect(resolved.Progress).ToNot(gomega.BeEmpty())
	})

	ginkgo.It("reads the progress fingerprint from the log file when one exists", func() {
		lister.rows = []VaultAPIRow{{
			ID: "abc", Title: "Anchored", Path: "25 Tasks/Anchored.md", SessionID: sessionID,
		}}
		lister.pages["abc"] = VaultAPIPage{Body: "\n# Progress\n\n- 2026-12-29 — page entry\n"}
		lister.pageTexts = map[string]string{
			sweepgate.TaskLogPath("Anchored"): "---\npage_type: log\n---\n\n- 2026-12-29 — log entry\n",
		}

		resolved, err := NewVaultAPIAnchoredTaskResolver(lister, []string{"private-personal"}).
			Resolve(ctx, sessionID)
		gomega.Expect(err).To(gomega.BeNil())
		gomega.Expect(resolved.Progress).To(gomega.HavePrefix(
			sweepgate.LogProgressHash(lister.pageTexts[sweepgate.TaskLogPath("Anchored")]) + "|",
		))
	})

	ginkgo.It("keeps the page's progress fingerprint when the task has no log file", func() {
		lister.rows = []VaultAPIRow{{
			ID: "abc", Title: "Anchored", Path: "25 Tasks/Anchored.md", SessionID: sessionID,
		}}
		lister.pages["abc"] = VaultAPIPage{Body: "\n# Progress\n\n- 2026-12-29 — page entry\n"}

		resolved, err := NewVaultAPIAnchoredTaskResolver(lister, []string{"private-personal"}).
			Resolve(ctx, sessionID)
		gomega.Expect(err).To(gomega.BeNil())
		gomega.Expect(resolved.Progress).To(gomega.Equal(
			sweepgate.ProgressHash(lister.pages["abc"].Body) + "|" +
				sweepgate.CheckboxCount(lister.pages["abc"].Body, ""),
		))
	})

	ginkgo.It("scopes the list to the named vault and the task kind", func() {
		// The vault filter is what keeps this read cheaper than the directory
		// scan it replaces; an unscoped list is 42 MB across ten vaults.
		_, err := NewVaultAPIAnchoredTaskResolver(lister, []string{"seibert-personal"}).
			Resolve(ctx, sessionID)
		gomega.Expect(err).To(gomega.BeNil())
		gomega.Expect(lister.listKind).To(gomega.Equal("task"))
		gomega.Expect(lister.listVault).To(gomega.Equal("seibert-personal"))
	})

	ginkgo.It("asks for the narrow projection the resolver reads", func() {
		lister.rows = []VaultAPIRow{{ID: "a", Path: "25 Tasks/A.md", SessionID: sessionID}}

		_, err := NewVaultAPIAnchoredTaskResolver(lister, []string{"private-personal"}).
			Resolve(ctx, sessionID)
		gomega.Expect(err).To(gomega.BeNil())
		gomega.Expect(lister.fieldsAsks).To(gomega.Equal([][]string{anchoredTaskLookupFields}))
	})

	ginkgo.It("falls back to the full vault list when the index refuses a projected field", func() {
		lister.fieldsErr = ErrVaultAPIUnknownField
		lister.rows = []VaultAPIRow{{ID: "a", Path: "25 Tasks/A.md", SessionID: sessionID}}

		resolved, err := NewVaultAPIAnchoredTaskResolver(lister, []string{"private-personal"}).
			Resolve(ctx, sessionID)
		gomega.Expect(err).To(gomega.BeNil())
		gomega.Expect(resolved.Matches).To(gomega.Equal(1))
		gomega.Expect(lister.listCalls).To(gomega.Equal(2))
	})

	ginkgo.It("does not fall back on an outage", func() {
		lister.fieldsErr = ErrVaultAPIUnavailable

		_, err := NewVaultAPIAnchoredTaskResolver(lister, []string{"private-personal"}).
			Resolve(ctx, sessionID)
		gomega.Expect(stderrors.Is(err, ErrVaultAPIUnavailable)).To(gomega.BeTrue())
		gomega.Expect(lister.listCalls).To(gomega.Equal(1))
	})

	ginkgo.It("reads the full vault list when the client serves no projection", func() {
		lister.rows = []VaultAPIRow{{ID: "a", Path: "25 Tasks/A.md", SessionID: sessionID}}

		resolved, err := NewVaultAPIAnchoredTaskResolver(
			unprojectedTaskLister{list: lister}, []string{"private-personal"},
		).Resolve(ctx, sessionID)
		gomega.Expect(err).To(gomega.BeNil())
		gomega.Expect(resolved.Matches).To(gomega.Equal(1))
		gomega.Expect(lister.listCalls).To(gomega.Equal(1))
		gomega.Expect(lister.fieldsAsks).To(gomega.BeEmpty())
	})

	ginkgo.It("counts every row carrying the session id", func() {
		lister.rows = []VaultAPIRow{
			{ID: "a", Path: "25 Tasks/A.md", SessionID: sessionID},
			{ID: "b", Path: "25 Tasks/B.md", SessionID: sessionID},
		}

		resolved, err := NewVaultAPIAnchoredTaskResolver(lister, []string{"private-personal"}).
			Resolve(ctx, sessionID)
		gomega.Expect(err).To(gomega.BeNil())
		gomega.Expect(resolved.Matches).To(gomega.Equal(2))
	})

	ginkgo.It("reports no match when no row carries the session id", func() {
		lister.rows = []VaultAPIRow{
			{ID: "a", Path: "25 Tasks/A.md", SessionID: "someone-else"},
		}

		resolved, err := NewVaultAPIAnchoredTaskResolver(lister, []string{"private-personal"}).
			Resolve(ctx, sessionID)
		gomega.Expect(err).To(gomega.BeNil())
		gomega.Expect(resolved.Matches).To(gomega.BeZero())
		gomega.Expect(lister.pageIDArgs).To(gomega.BeEmpty())
	})

	ginkgo.It("returns an outage as an error, never as no anchored task", func() {
		// An outage read as "no anchored task" would let the close-on-terminal
		// sweep act on the opposite of the truth.
		lister.listErr = ErrVaultAPIUnavailable

		resolved, err := NewVaultAPIAnchoredTaskResolver(lister, []string{"private-personal"}).
			Resolve(ctx, sessionID)
		gomega.Expect(resolved.Matches).To(gomega.BeZero())
		gomega.Expect(err).ToNot(gomega.BeNil())
		gomega.Expect(stderrors.Is(err, ErrVaultAPIUnavailable)).To(gomega.BeTrue())
	})

	ginkgo.It("keeps the match when the record fails to load, with an empty reading", func() {
		// The session id came from the list, so the row exists whether or not the
		// record loads. Dropping the match would change the match count, and the
		// continuation already reads an empty reading as "unchanged".
		lister.rows = []VaultAPIRow{
			{ID: "abc", Path: "25 Tasks/Anchored.md", SessionID: sessionID},
		}
		lister.pageErr = ErrVaultAPIUnavailable

		resolved, err := NewVaultAPIAnchoredTaskResolver(lister, []string{"private-personal"}).
			Resolve(ctx, sessionID)
		gomega.Expect(err).To(gomega.BeNil())
		gomega.Expect(resolved.Matches).To(gomega.Equal(1))
		gomega.Expect(resolved.Progress).To(gomega.BeEmpty())
	})

	ginkgo.It("computes the same progress reading the directory resolver does", func() {
		// Parity is the point of the conversion: the fingerprint feeds the stall
		// clock and the resume cap, so a different formula would change behaviour
		// while every test still passed.
		dir := ginkgo.GinkgoT().TempDir()
		path := filepath.Join(dir, "Anchored.md")
		content := "---\nstatus: in_progress\n---\n\n# Progress\n\n- [x] one\n- [ ] two\n"
		gomega.Expect(os.WriteFile(path, []byte(content), 0o600)).To(gomega.Succeed())

		body, err := readPageBody(path)
		gomega.Expect(err).To(gomega.BeNil())

		lister.rows = []VaultAPIRow{
			{ID: "abc", Path: path, SessionID: sessionID},
		}
		lister.pages["abc"] = VaultAPIPage{Body: body}

		resolved, err := NewVaultAPIAnchoredTaskResolver(lister, []string{"private-personal"}).
			Resolve(ctx, sessionID)
		gomega.Expect(err).To(gomega.BeNil())
		gomega.Expect(resolved.Progress).To(gomega.Equal(progressReadingFor(path)))
		gomega.Expect(resolved.Progress).To(gomega.Equal(
			sweepgate.ProgressHash(body) + "|" + sweepgate.CheckboxCount(body, ""),
		))
	})
})

var _ = ginkgo.Describe("vaultAPIAnchoredTaskResolver.ResolveAll", func() {
	const (
		sessionA = "11111111-1111-1111-1111-111111111111"
		sessionB = "22222222-2222-2222-2222-222222222222"
	)

	var (
		ctx    context.Context
		lister *fakeTaskLister
	)

	// bulkOf is the bulk-capable view of the production constructor. The
	// constructor returns AnchoredTaskResolver because that is what the reaper
	// field holds; the reaper reaches the batch method by the same assertion, and
	// a constructor that stopped implementing it would fail here rather than
	// silently falling back to one read per session.
	bulkOf := func(vaults []string) AnchoredTaskBulkResolver {
		bulk, ok := NewVaultAPIAnchoredTaskResolver(lister, vaults).(AnchoredTaskBulkResolver)
		gomega.Expect(ok).To(gomega.BeTrue(), "the resolver must implement AnchoredTaskBulkResolver")
		return bulk
	}

	ginkgo.BeforeEach(func() {
		ctx = context.Background()
		lister = &fakeTaskLister{
			pages: map[string]VaultAPIPage{},
		}
	})

	ginkgo.It("reads each vault once however many sessions it is asked about", func() {
		// The defect this exists to remove: the reaper resolved every live session
		// through Resolve, and each call downloaded the whole vault again.
		lister.rows = []VaultAPIRow{
			{ID: "a", Path: "25 Tasks/A.md", SessionID: sessionA},
			{ID: "b", Path: "25 Tasks/B.md", SessionID: sessionB},
		}

		resolved, failed := bulkOf([]string{"private-personal"}).
			ResolveAll(ctx, []string{sessionA, sessionB, "33333333-3333-3333-3333-333333333333"})
		gomega.Expect(failed).To(gomega.BeEmpty())
		gomega.Expect(resolved).To(gomega.HaveLen(3))
		gomega.Expect(lister.listCalls).To(gomega.Equal(1))
	})

	ginkgo.It("reads every configured vault once", func() {
		lister.rows = []VaultAPIRow{{ID: "a", Path: "25 Tasks/A.md", SessionID: sessionA}}

		_, _ = bulkOf(
			[]string{"private-personal", "seibert-personal"},
		).ResolveAll(ctx, []string{sessionA, sessionB})
		gomega.Expect(lister.listCalls).To(gomega.Equal(2))
	})

	ginkgo.It("answers every session exactly as the single-session Resolve does", func() {
		// Parity is the contract: the bulk path must not change a match count, a
		// status or a progress reading.
		lister.rows = []VaultAPIRow{
			{ID: "other", Path: "25 Tasks/Other.md", SessionID: "someone-else"},
			{
				ID: "abc", Path: "25 Tasks/Anchored.md", Status: "in_progress",
				DeferDate: "2026-12-20", SessionID: sessionA,
			},
			{ID: "def", Path: "25 Tasks/Second.md", SessionID: sessionB},
		}
		lister.pages["abc"] = VaultAPIPage{Body: "\n# Progress\n\n- [x] one\n"}

		resolver := NewVaultAPIAnchoredTaskResolver(lister, []string{"private-personal"})
		bulk, failed := bulkOf([]string{"private-personal"}).
			ResolveAll(ctx, []string{sessionA, sessionB, "nobody"})
		gomega.Expect(failed).To(gomega.BeEmpty())

		for _, sessionID := range []string{sessionA, sessionB, "nobody"} {
			single, err := resolver.Resolve(ctx, sessionID)
			gomega.Expect(err).To(gomega.BeNil())
			gomega.Expect(bulk[sessionID]).To(gomega.Equal(single))
		}
	})

	ginkgo.It("reports a vault outage for every session rather than as no anchored task", func() {
		lister.listErr = ErrVaultAPIUnavailable

		resolved, failed := bulkOf([]string{"private-personal"}).
			ResolveAll(ctx, []string{sessionA, sessionB})
		gomega.Expect(resolved).To(gomega.BeEmpty())
		gomega.Expect(failed).To(gomega.HaveLen(2))
		for _, err := range failed {
			gomega.Expect(stderrors.Is(err, ErrVaultAPIUnavailable)).To(gomega.BeTrue())
		}
	})
})
