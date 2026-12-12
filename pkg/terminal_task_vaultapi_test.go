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
	rows    []VaultAPIRow
	pages   map[string]VaultAPIPage
	listErr error
	pageErr error

	listCalls  int
	listKind   string
	listVault  string
	pageIDArgs []string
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

func (f *fakeTaskLister) Page(
	_ context.Context,
	_ string,
	id string,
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

	ginkgo.It("scopes the list to the named vault and the task kind", func() {
		// The vault filter is what keeps this read cheaper than the directory
		// scan it replaces; an unscoped list is 42 MB across ten vaults.
		_, err := NewVaultAPIAnchoredTaskResolver(lister, []string{"seibert-personal"}).
			Resolve(ctx, sessionID)
		gomega.Expect(err).To(gomega.BeNil())
		gomega.Expect(lister.listKind).To(gomega.Equal("task"))
		gomega.Expect(lister.listVault).To(gomega.Equal("seibert-personal"))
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
