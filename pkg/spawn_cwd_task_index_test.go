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
// The folder comes from `taskFolders` rather than a literal so a fixture never
// drifts from the list the lookup actually walks.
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

		ginkgo.It("refuses an id two rows carry, because the scan decides that case", func() {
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
		ginkgo.It("treats a nil index as a no-op and still scans", func() {
			root := ginkgo.GinkgoT().TempDir()
			writeTaskPage(root, "Anchored", "s-1", "in_progress")
			vaults := []Vault{{Name: "v1", Path: root}}

			ref := TaskBySessionIDWithIndex(ctx, vaults, nil, "s-1")
			gomega.Expect(ref).NotTo(gomega.BeNil())
			gomega.Expect(ref.Title).To(gomega.Equal("Anchored"))
			gomega.Expect(ref.Vault).To(gomega.Equal("v1"))
		})

		ginkgo.It("takes the status from the page, not from the snapshot", func() {
			root := ginkgo.GinkgoT().TempDir()
			// The row was read before the page was completed, so the snapshot
			// still says in_progress. The guard must see `completed`.
			writeTaskPage(root, "Anchored", "s-1", "completed")
			vaults := []Vault{{Name: "v1", Path: root}}
			index := NewTaskIndexFromRows([]VaultAPIRow{
				{Title: "Anchored", Status: "in_progress", Vault: "v1", SessionID: "s-1"},
			})

			ref := TaskBySessionIDWithIndex(ctx, vaults, holderFrom(index), "s-1")
			gomega.Expect(ref).NotTo(gomega.BeNil())
			gomega.Expect(ref.Status).To(gomega.Equal("completed"))
		})

		ginkgo.It("reads the page the index names, not the scan's first hit", func() {
			// Two pages carry the id in different vaults. The scan returns the
			// first vault's page; the index names the second. The answer follows
			// the index, which is what proves the scan did not decide.
			earlier := ginkgo.GinkgoT().TempDir()
			later := ginkgo.GinkgoT().TempDir()
			writeTaskPage(earlier, "Earlier", "s-1", "in_progress")
			writeTaskPage(later, "Later", "s-1", "in_progress")
			vaults := []Vault{{Name: "v1", Path: earlier}, {Name: "v2", Path: later}}
			index := NewTaskIndexFromRows([]VaultAPIRow{
				{Title: "Later", Status: "in_progress", Vault: "v2", SessionID: "s-1"},
			})

			ref := TaskBySessionIDWithIndex(ctx, vaults, holderFrom(index), "s-1")
			gomega.Expect(ref).NotTo(gomega.BeNil())
			gomega.Expect(ref.Title).To(gomega.Equal("Later"))
			gomega.Expect(ref.Vault).To(gomega.Equal("v2"))
		})

		ginkgo.It("falls back to the scan when the id has moved off the page", func() {
			root := ginkgo.GinkgoT().TempDir()
			// The index still names this page, but the page now belongs to a
			// successor. Answering from the index would be the stale-identity bug.
			writeTaskPage(root, "Anchored", "s-2", "in_progress")
			vaults := []Vault{{Name: "v1", Path: root}}
			index := NewTaskIndexFromRows([]VaultAPIRow{
				{Title: "Anchored", Status: "in_progress", Vault: "v1", SessionID: "s-1"},
			})

			gomega.Expect(TaskBySessionIDWithIndex(ctx, vaults, holderFrom(index), "s-1")).To(gomega.BeNil())
		})

		ginkgo.It("falls back to the scan for an id the index does not hold", func() {
			root := ginkgo.GinkgoT().TempDir()
			writeTaskPage(root, "Anchored", "s-1", "in_progress")
			vaults := []Vault{{Name: "v1", Path: root}}
			index := NewTaskIndexFromRows([]VaultAPIRow{
				{Title: "Other", Status: "in_progress", Vault: "v1", SessionID: "s-9"},
			})

			ref := TaskBySessionIDWithIndex(ctx, vaults, holderFrom(index), "s-1")
			gomega.Expect(ref).NotTo(gomega.BeNil())
			gomega.Expect(ref.Title).To(gomega.Equal("Anchored"))
		})

		ginkgo.It("falls back to the scan for a duplicated id and agrees with it", func() {
			earlier := ginkgo.GinkgoT().TempDir()
			later := ginkgo.GinkgoT().TempDir()
			writeTaskPage(earlier, "Earlier", "dup", "completed")
			writeTaskPage(later, "Later", "dup", "in_progress")
			vaults := []Vault{{Name: "v1", Path: earlier}, {Name: "v2", Path: later}}
			index := NewTaskIndexFromRows([]VaultAPIRow{
				{Title: "Later", Status: "in_progress", Vault: "v2", SessionID: "dup"},
				{Title: "Earlier", Status: "completed", Vault: "v1", SessionID: "dup"},
			})

			scanned := TaskBySessionID(ctx, vaults, "dup")
			indexed := TaskBySessionIDWithIndex(ctx, vaults, holderFrom(index), "dup")
			gomega.Expect(indexed).To(gomega.Equal(scanned))
			gomega.Expect(indexed).NotTo(gomega.BeNil())
			gomega.Expect(indexed.Title).To(gomega.Equal("Earlier"))
		})

		ginkgo.It("answers nil for an id no vault holds, indexed or not", func() {
			root := ginkgo.GinkgoT().TempDir()
			writeTaskPage(root, "Anchored", "s-1", "in_progress")
			vaults := []Vault{{Name: "v1", Path: root}}
			index := NewTaskIndexFromRows([]VaultAPIRow{
				{Title: "Ghost", Status: "in_progress", Vault: "v1", SessionID: "s-ghost"},
			})

			gomega.Expect(TaskBySessionIDWithIndex(ctx, vaults, holderFrom(index), "s-ghost")).To(gomega.BeNil())
			gomega.Expect(TaskBySessionID(ctx, vaults, "s-ghost")).To(gomega.BeNil())
		})

		ginkgo.It("answers nil for an empty session id without touching the index", func() {
			root := ginkgo.GinkgoT().TempDir()
			vaults := []Vault{{Name: "v1", Path: root}}
			index := NewTaskIndexFromRows([]VaultAPIRow{
				{Title: "Anchored", Status: "in_progress", Vault: "v1", SessionID: "s-1"},
			})

			gomega.Expect(TaskBySessionIDWithIndex(ctx, vaults, holderFrom(index), "  ")).To(gomega.BeNil())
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
