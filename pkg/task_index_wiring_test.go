// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"context"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

var _ = ginkgo.Describe("the task-index holder", func() {
	ginkgo.It("answers nothing before anything is published", func() {
		holder := &TaskIndexHolder{}
		gomega.Expect(holder.Get()).To(gomega.BeNil())
	})

	ginkgo.It("returns what was published", func() {
		holder := &TaskIndexHolder{}
		index := NewTaskIndexFromRows([]VaultAPIRow{
			{Title: "Anchored", Status: "in_progress", Vault: "v1", SessionID: "s-1"},
		})
		holder.Set(index)

		ref, ok := holder.Get().Lookup("s-1")
		gomega.Expect(ok).To(gomega.BeTrue())
		gomega.Expect(ref.Title).To(gomega.Equal("Anchored"))
	})

	ginkgo.It("replaces the whole index rather than mutating it", func() {
		holder := &TaskIndexHolder{}
		holder.Set(NewTaskIndexFromRows([]VaultAPIRow{
			{Title: "Old", Status: "in_progress", Vault: "v1", SessionID: "s-1"},
		}))
		holder.Set(NewTaskIndexFromRows([]VaultAPIRow{
			{Title: "New", Status: "in_progress", Vault: "v1", SessionID: "s-1"},
		}))

		ref, ok := holder.Get().Lookup("s-1")
		gomega.Expect(ok).To(gomega.BeTrue())
		gomega.Expect(ref.Title).To(gomega.Equal("New"))
	})

	ginkgo.It("tolerates a nil holder on both ends", func() {
		var holder *TaskIndexHolder
		gomega.Expect(holder.Get()).To(gomega.BeNil())
		gomega.Expect(func() { holder.Set(nil) }).NotTo(gomega.Panic())
	})
})

var _ = ginkgo.Describe("the restart caller's task resolution", func() {
	var ctx context.Context

	ginkgo.BeforeEach(func() {
		ctx = context.Background()
	})

	ginkgo.It("follows the index's page, not the scan's first hit", func() {
		// Two vaults carry the same session id with DIFFERENT titles. The scan
		// returns the earlier vault's page; the index names the later one. A
		// restart prompt built from the scan would anchor the wrong task, so this
		// fails if restart.go still calls the scanning lookup.
		earlier := ginkgo.GinkgoT().TempDir()
		later := ginkgo.GinkgoT().TempDir()
		writeTaskPage(earlier, "Earlier", "s-1", "in_progress")
		writeTaskPage(later, "Later", "s-1", "in_progress")

		holder := &TaskIndexHolder{}
		holder.Set(NewTaskIndexFromRows([]VaultAPIRow{
			{Title: "Later", Status: "in_progress", Vault: "v2", SessionID: "s-1"},
		}))
		server := &RosterToolServer{
			Vaults: &fakeVaultLister{vaults: []Vault{
				{Name: "v1", Path: earlier},
				{Name: "v2", Path: later},
			}},
			TaskIndex: holder,
		}

		prompt, refusal := server.restartPrompt(ctx, restartSessionArgs{SessionID: "s-1"},
			restartPlan{role: RoleAgent})

		gomega.Expect(refusal).To(gomega.BeEmpty())
		gomega.Expect(prompt).To(gomega.ContainSubstring(`"Later"`))
		gomega.Expect(prompt).NotTo(gomega.ContainSubstring(`"Earlier"`))
	})

	ginkgo.It("falls back to the scan when the index holds nothing", func() {
		root := ginkgo.GinkgoT().TempDir()
		writeTaskPage(root, "Anchored", "s-1", "in_progress")
		server := &RosterToolServer{
			Vaults:    &fakeVaultLister{vaults: []Vault{{Name: "v1", Path: root}}},
			TaskIndex: &TaskIndexHolder{},
		}

		prompt, refusal := server.restartPrompt(ctx, restartSessionArgs{SessionID: "s-1"},
			restartPlan{role: RoleAgent})

		gomega.Expect(refusal).To(gomega.BeEmpty())
		gomega.Expect(prompt).To(gomega.ContainSubstring(`"Anchored"`))
	})
})

var _ = ginkgo.Describe("the task-index counters", func() {
	ginkgo.It("counts a hit and a fallback apart", func() {
		holder := &TaskIndexHolder{}
		holder.Set(NewTaskIndexFromRows([]VaultAPIRow{
			{Title: "Anchored", Status: "in_progress", Vault: "v1", SessionID: "s-1"},
		}))
		root := ginkgo.GinkgoT().TempDir()
		writeTaskPage(root, "Anchored", "s-1", "in_progress")
		vaults := []Vault{{Name: "v1", Path: root}}

		gomega.Expect(holder.Stats()).To(gomega.Equal(TaskIndexStats{}))

		// An index hit.
		TaskBySessionIDWithIndex(context.Background(), vaults, holder, "s-1")
		gomega.Expect(holder.Stats()).To(gomega.Equal(TaskIndexStats{Hits: 1}))

		// An id the index does not hold reaches the scan.
		TaskBySessionIDWithIndex(context.Background(), vaults, holder, "s-unknown")
		gomega.Expect(holder.Stats()).To(gomega.Equal(TaskIndexStats{Hits: 1, Fallbacks: 1}))
	})

	ginkgo.It("counts nothing on a nil holder", func() {
		var holder *TaskIndexHolder
		holder.RecordHit()
		holder.RecordFallback()
		gomega.Expect(holder.Stats()).To(gomega.Equal(TaskIndexStats{}))
	})
})
