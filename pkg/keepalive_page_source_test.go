// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"context"
	stderrors "errors"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

var _ = ginkgo.Describe("NewKeepalivePageSource", func() {
	ctx := context.Background()

	ginkgo.It("reads status and claude_session_id off the typed rows", func() {
		lister := &fakeTaskLister{rows: []VaultAPIRow{
			{Title: "task-a", Status: "in_progress", SessionID: "s1", Vault: "v"},
			{Title: "task-b", Status: "completed", Vault: "v"},
		}}

		source := NewKeepalivePageSource([]Vault{{Name: "v"}}, "task", lister, nil)
		pages, err := source(ctx)

		gomega.Expect(err).To(gomega.Not(gomega.HaveOccurred()))
		gomega.Expect(pages).To(gomega.ConsistOf(
			KeepalivePage{Vault: "v", Name: "task-a", SessionID: "s1", Status: "in_progress"},
			KeepalivePage{Vault: "v", Name: "task-b", SessionID: "", Status: "completed"},
		))
		gomega.Expect(lister.listKind).To(gomega.Equal("task"))
	})

	ginkgo.It("scopes the list to the configured vault name", func() {
		lister := &fakeTaskLister{}
		source := NewKeepalivePageSource([]Vault{{Name: "seibert-personal"}}, "topic", lister, nil)

		_, err := source(ctx)
		gomega.Expect(err).To(gomega.Not(gomega.HaveOccurred()))
		gomega.Expect(lister.listVault).To(gomega.Equal("seibert-personal"))
	})

	ginkgo.It("derives the vault name from the path when no name is set", func() {
		// A daemon configured with `-vault <path>` alone carries no Name, and
		// reading only the name made the whole enumeration empty.
		lister := &fakeTaskLister{}
		source := NewKeepalivePageSource(
			[]Vault{{Path: "/Users/b/Documents/Obsidian/private-personal"}}, "task", lister, nil,
		)

		_, err := source(ctx)
		gomega.Expect(err).To(gomega.Not(gomega.HaveOccurred()))
		gomega.Expect(lister.listVault).To(gomega.Equal("private-personal"))
	})

	ginkgo.It("skips a vault whose list call fails and continues", func() {
		logged := &[]string{}
		bad := &fakeTaskLister{listErr: ErrVaultAPIUnavailable}
		good := &fakeTaskLister{rows: []VaultAPIRow{{Title: "task-a", Vault: "good"}}}

		source := NewKeepalivePageSource(
			[]Vault{{Name: "bad"}}, "task", bad,
			func(line string) { *logged = append(*logged, line) },
		)
		pages, err := source(ctx)
		gomega.Expect(err).To(gomega.Not(gomega.HaveOccurred()))
		gomega.Expect(pages).To(gomega.BeEmpty())
		gomega.Expect(*logged).To(gomega.HaveLen(1))
		gomega.Expect((*logged)[0]).To(gomega.ContainSubstring("result=error"))

		healthy, err := NewKeepalivePageSource([]Vault{{Name: "good"}}, "task", good, nil)(ctx)
		gomega.Expect(err).To(gomega.Not(gomega.HaveOccurred()))
		gomega.Expect(healthy).To(gomega.HaveLen(1))
		gomega.Expect(healthy[0].Vault).To(gomega.Equal("good"))
	})

	ginkgo.It("logs result=none and skips a vault that names neither name nor path", func() {
		logged := &[]string{}
		source := NewKeepalivePageSource(
			[]Vault{{}}, "task", &fakeTaskLister{},
			func(line string) { *logged = append(*logged, line) },
		)

		pages, err := source(ctx)
		gomega.Expect(err).To(gomega.Not(gomega.HaveOccurred()))
		gomega.Expect(pages).To(gomega.BeEmpty())
		gomega.Expect(*logged).To(gomega.HaveLen(1))
		gomega.Expect((*logged)[0]).To(gomega.ContainSubstring("result=none"))
	})

	ginkgo.It("never treats an outage as an empty fleet by returning an error", func() {
		// The lister only KEEPS sessions, so a skipped vault leaves them alone.
		// Returning the error would stop the whole tick and skip every other
		// vault — the direction that closes nothing but also keeps nothing.
		source := NewKeepalivePageSource(
			[]Vault{{Name: "v"}}, "task",
			&fakeTaskLister{listErr: stderrors.New("boom")}, nil,
		)
		_, err := source(ctx)
		gomega.Expect(err).To(gomega.Not(gomega.HaveOccurred()))
	})
})
