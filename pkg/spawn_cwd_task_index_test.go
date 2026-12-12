// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"context"
	"os"
	"path/filepath"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

// writeTaskPage writes one task page into a vault's first task folder and
// returns the vault root.
//
// Kept for the specs that still exercise a DIRECTORY scan (task_index_wiring_test.go
// drives the resolver wiring). The converted readers below take rows, not pages.
func writeTaskPage(root, title, sessionID, status string) {
	folder := filepath.Join(root, taskFolders[0])
	gomega.Expect(os.MkdirAll(folder, 0o755)).To(gomega.Succeed())
	body := "---\n"
	if sessionID != "" {
		body += "claude_session_id: " + sessionID + "\n"
	}
	body += "status: " + status + "\n---\n\n# Success Criteria\n"
	gomega.Expect(
		os.WriteFile(filepath.Join(folder, title+".md"), []byte(body), 0o600),
	).To(gomega.Succeed())
}

var _ = ginkgo.Describe("the session-id task index", func() {
	var ctx context.Context

	ginkgo.BeforeEach(func() {
		ctx = context.Background()
	})

	ginkgo.Describe("NewTaskIndexFromRows", func() {
		ginkgo.It("answers the row's own triple", func() {
			index := NewTaskIndexFromRows([]VaultAPIRow{
				{Title: "Some Task", Status: "in_progress", Vault: "v1", SessionID: "s-1"},
			})
			ref, ok := index.Lookup("s-1")
			gomega.Expect(ok).To(gomega.BeTrue())
			gomega.Expect(ref).To(gomega.Equal(TaskRef{
				Title: "Some Task", Status: "in_progress", Vault: "v1",
			}))
		})

		ginkgo.It("skips a row that names no session", func() {
			index := NewTaskIndexFromRows([]VaultAPIRow{
				{Title: "Never Opened", Status: "next", Vault: "v1", SessionID: ""},
			})
			_, ok := index.Lookup("")
			gomega.Expect(ok).To(gomega.BeFalse())
		})

		ginkgo.It("refuses an id two rows carry, because the list decides that case", func() {
			index := NewTaskIndexFromRows([]VaultAPIRow{
				{Title: "First", Status: "completed", Vault: "v1", SessionID: "dup"},
				{Title: "Second", Status: "in_progress", Vault: "v2", SessionID: "dup"},
			})
			_, ok := index.Lookup("dup")
			gomega.Expect(ok).To(gomega.BeFalse())
		})

		ginkgo.It("still answers an id that is not the duplicated one", func() {
			index := NewTaskIndexFromRows([]VaultAPIRow{
				{Title: "First", Status: "completed", Vault: "v1", SessionID: "dup"},
				{Title: "Second", Status: "in_progress", Vault: "v2", SessionID: "dup"},
				{Title: "Other", Status: "in_progress", Vault: "v1", SessionID: "solo"},
			})
			ref, ok := index.Lookup("solo")
			gomega.Expect(ok).To(gomega.BeTrue())
			gomega.Expect(ref.Title).To(gomega.Equal("Other"))
		})
	})

	ginkgo.Describe("TaskBySessionIDWithIndex", func() {
		ginkgo.It("treats a nil index as a no-op and still answers from the rows", func() {
			rows := &fakeVaultTaskRows{rows: map[string][]VaultAPIRow{
				"v1": {{Title: "Anchored", Status: "in_progress", Vault: "v1", SessionID: "s-1"}},
			}}
			vaults := []Vault{{Name: "v1", Path: "/nonexistent/v1"}}

			ref, err := TaskBySessionIDWithIndex(ctx, rows, vaults, nil, "s-1")
			gomega.Expect(err).To(gomega.BeNil())
			gomega.Expect(ref).NotTo(gomega.BeNil())
			gomega.Expect(ref.Title).To(gomega.Equal("Anchored"))
			gomega.Expect(ref.Vault).To(gomega.Equal("v1"))
		})

		ginkgo.It("takes the status from the current row, not from the snapshot", func() {
			// The snapshot still says in_progress; the row says completed. The guard
			// must see `completed`.
			rows := &fakeVaultTaskRows{rows: map[string][]VaultAPIRow{
				"v1": {{Title: "Anchored", Status: "completed", Vault: "v1", SessionID: "s-1"}},
			}}
			vaults := []Vault{{Name: "v1", Path: "/nonexistent/v1"}}
			index := NewTaskIndexFromRows([]VaultAPIRow{
				{Title: "Anchored", Status: "in_progress", Vault: "v1", SessionID: "s-1"},
			})

			ref, err := TaskBySessionIDWithIndex(ctx, rows, vaults, holderFrom(index), "s-1")
			gomega.Expect(err).To(gomega.BeNil())
			gomega.Expect(ref).NotTo(gomega.BeNil())
			gomega.Expect(ref.Status).To(gomega.Equal("completed"))
		})

		ginkgo.It("reads the row the index names, not the list's first hit", func() {
			// Two rows carry the id in different vaults. The list returns v1's first;
			// the index names v2. The answer follows the index, which is what proves
			// the list did not decide.
			rows := &fakeVaultTaskRows{rows: map[string][]VaultAPIRow{
				"v1": {{Title: "Earlier", Status: "in_progress", Vault: "v1", SessionID: "s-1"}},
				"v2": {{Title: "Later", Status: "in_progress", Vault: "v2", SessionID: "s-1"}},
			}}
			vaults := []Vault{{Name: "v1", Path: "/nonexistent/v1"}, {Name: "v2", Path: "/nonexistent/v2"}}
			index := NewTaskIndexFromRows([]VaultAPIRow{
				{Title: "Later", Status: "in_progress", Vault: "v2", SessionID: "s-1"},
			})

			ref, err := TaskBySessionIDWithIndex(ctx, rows, vaults, holderFrom(index), "s-1")
			gomega.Expect(err).To(gomega.BeNil())
			gomega.Expect(ref).NotTo(gomega.BeNil())
			gomega.Expect(ref.Title).To(gomega.Equal("Later"))
			gomega.Expect(ref.Vault).To(gomega.Equal("v2"))
		})

		ginkgo.It("falls back to the list when the id has moved off the row", func() {
			// The index still names this page, but the row now belongs to a
			// successor. Answering from the index would be the stale-identity bug.
			rows := &fakeVaultTaskRows{rows: map[string][]VaultAPIRow{
				"v1": {{Title: "Anchored", Status: "in_progress", Vault: "v1", SessionID: "s-2"}},
			}}
			vaults := []Vault{{Name: "v1", Path: "/nonexistent/v1"}}
			index := NewTaskIndexFromRows([]VaultAPIRow{
				{Title: "Anchored", Status: "in_progress", Vault: "v1", SessionID: "s-1"},
			})

			ref, err := TaskBySessionIDWithIndex(ctx, rows, vaults, holderFrom(index), "s-1")
			gomega.Expect(err).To(gomega.BeNil())
			gomega.Expect(ref).To(gomega.BeNil())
		})

		ginkgo.It("falls back to the list for an id the index does not hold", func() {
			rows := &fakeVaultTaskRows{rows: map[string][]VaultAPIRow{
				"v1": {{Title: "Anchored", Status: "in_progress", Vault: "v1", SessionID: "s-1"}},
			}}
			vaults := []Vault{{Name: "v1", Path: "/nonexistent/v1"}}
			index := NewTaskIndexFromRows([]VaultAPIRow{
				{Title: "Other", Status: "in_progress", Vault: "v1", SessionID: "s-9"},
			})

			ref, err := TaskBySessionIDWithIndex(ctx, rows, vaults, holderFrom(index), "s-1")
			gomega.Expect(err).To(gomega.BeNil())
			gomega.Expect(ref).NotTo(gomega.BeNil())
			gomega.Expect(ref.Title).To(gomega.Equal("Anchored"))
		})

		ginkgo.It("falls back to the list for a duplicated id and agrees with it", func() {
			rows := &fakeVaultTaskRows{rows: map[string][]VaultAPIRow{
				"v1": {{Title: "Earlier", Status: "completed", Vault: "v1", SessionID: "dup"}},
				"v2": {{Title: "Later", Status: "in_progress", Vault: "v2", SessionID: "dup"}},
			}}
			vaults := []Vault{{Name: "v1", Path: "/nonexistent/v1"}, {Name: "v2", Path: "/nonexistent/v2"}}
			index := NewTaskIndexFromRows([]VaultAPIRow{
				{Title: "Later", Status: "in_progress", Vault: "v2", SessionID: "dup"},
				{Title: "Earlier", Status: "completed", Vault: "v1", SessionID: "dup"},
			})

			listed, err := TaskBySessionID(ctx, rows, vaults, "dup")
			gomega.Expect(err).To(gomega.BeNil())
			indexed, err := TaskBySessionIDWithIndex(ctx, rows, vaults, holderFrom(index), "dup")
			gomega.Expect(err).To(gomega.BeNil())
			gomega.Expect(indexed).To(gomega.Equal(listed))
			gomega.Expect(indexed).NotTo(gomega.BeNil())
			gomega.Expect(indexed.Title).To(gomega.Equal("Earlier"))
		})

		ginkgo.It("answers nil for an id no vault holds, indexed or not", func() {
			rows := &fakeVaultTaskRows{rows: map[string][]VaultAPIRow{
				"v1": {{Title: "Anchored", Status: "in_progress", Vault: "v1", SessionID: "s-1"}},
			}}
			vaults := []Vault{{Name: "v1", Path: "/nonexistent/v1"}}
			index := NewTaskIndexFromRows([]VaultAPIRow{
				{Title: "Ghost", Status: "in_progress", Vault: "v1", SessionID: "s-ghost"},
			})

			ref, err := TaskBySessionIDWithIndex(ctx, rows, vaults, holderFrom(index), "s-ghost")
			gomega.Expect(err).To(gomega.BeNil())
			gomega.Expect(ref).To(gomega.BeNil())
			ref, err = TaskBySessionID(ctx, rows, vaults, "s-ghost")
			gomega.Expect(err).To(gomega.BeNil())
			gomega.Expect(ref).To(gomega.BeNil())
		})

		ginkgo.It("answers nil for an empty session id without touching the index", func() {
			rows := &fakeVaultTaskRows{}
			vaults := []Vault{{Name: "v1", Path: "/nonexistent/v1"}}
			index := NewTaskIndexFromRows([]VaultAPIRow{
				{Title: "Anchored", Status: "in_progress", Vault: "v1", SessionID: "s-1"},
			})

			ref, err := TaskBySessionIDWithIndex(ctx, rows, vaults, holderFrom(index), "  ")
			gomega.Expect(err).To(gomega.BeNil())
			gomega.Expect(ref).To(gomega.BeNil())
			gomega.Expect(rows.calls).To(gomega.BeEmpty())
		})

		ginkgo.It("fails closed when the index is unavailable", func() {
			rows := &fakeVaultTaskRows{err: ErrVaultAPIUnavailable}
			vaults := []Vault{{Name: "v1", Path: "/nonexistent/v1"}}
			index := NewTaskIndexFromRows([]VaultAPIRow{
				{Title: "Anchored", Status: "in_progress", Vault: "v1", SessionID: "s-1"},
			})

			ref, err := TaskBySessionIDWithIndex(ctx, rows, vaults, holderFrom(index), "s-1")
			gomega.Expect(err).NotTo(gomega.BeNil())
			gomega.Expect(ref).To(gomega.BeNil())
		})
	})
})

// holderFrom wraps an index in a fresh holder, so the slice-1 specs keep passing
// a plain index while the production path passes the holder that also counts.
func holderFrom(index TaskIndex) *TaskIndexHolder {
	holder := &TaskIndexHolder{}
	holder.Set(index)
	return holder
}
