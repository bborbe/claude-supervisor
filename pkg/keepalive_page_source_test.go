// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"context"
	stderrors "errors"
	"net/http"
	"net/http/httptest"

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

	ginkgo.It("skips ONE failing vault, logs it, and keeps the healthy vault's pages", func() {
		// Partial outage: the healthy vault still ticks. Only a TOTAL outage is
		// an error (next spec), because there the empty set would read as a
		// quiet fleet.
		logged := &[]string{}
		source := NewKeepalivePageSource(
			[]Vault{{Name: "bad"}, {Name: "good"}}, "task",
			&twoVaultLister{bad: ErrVaultAPIUnavailable, good: []VaultAPIRow{{Title: "task-a", Vault: "good"}}},
			func(line string) { *logged = append(*logged, line) },
		)

		pages, err := source(ctx)
		gomega.Expect(err).To(gomega.Not(gomega.HaveOccurred()))
		gomega.Expect(pages).To(gomega.HaveLen(1))
		gomega.Expect(pages[0].Vault).To(gomega.Equal("good"))
		gomega.Expect(*logged).To(gomega.HaveLen(1))
		gomega.Expect((*logged)[0]).To(gomega.ContainSubstring("result=error"))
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

	ginkgo.It("fails closed on a TOTAL outage instead of reporting an empty fleet", func() {
		// SC4/SC1d: an outage must not read as "no pages". An empty page set means
		// "nothing to keep alive", so a total outage would leave every session
		// unkept with nothing on the daemon saying why. The error is what makes
		// the tick skip and log instead.
		logged := &[]string{}
		source := NewKeepalivePageSource(
			[]Vault{{Name: "a"}, {Name: "b"}}, "task",
			&fakeTaskLister{listErr: stderrors.New("boom")},
			func(line string) { *logged = append(*logged, line) },
		)

		pages, err := source(ctx)
		gomega.Expect(err).To(gomega.HaveOccurred())
		gomega.Expect(err.Error()).To(gomega.ContainSubstring("refusing to report an empty fleet"))
		gomega.Expect(pages).To(gomega.BeNil())
		gomega.Expect(*logged).To(gomega.HaveLen(2))
	})

	ginkgo.It("does not call a vault with no derivable name an outage", func() {
		// A name-less vault has nothing to list; counting it as a failure would
		// make a fleet of name-less vaults fail closed on no evidence.
		source := NewKeepalivePageSource(
			[]Vault{{}, {}}, "task", &fakeTaskLister{listErr: stderrors.New("boom")}, nil,
		)
		pages, err := source(ctx)
		gomega.Expect(err).To(gomega.Not(gomega.HaveOccurred()))
		gomega.Expect(pages).To(gomega.BeEmpty())
	})

	ginkgo.It("scopes each vault's topics to that vault", func() {
		// The topic read is unfiltered server-side and scoped inside ListVault. A
		// client that returned every vault's topics would have pagesForVault stamp
		// the iterated vault onto each row, which is how a topic is resumed under
		// the wrong vault.
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"items":[
				{"id":"a","title":"Only A","vault":"a"},
				{"id":"b","title":"Only B","vault":"b"}]}`))
		}))
		defer server.Close()

		source := NewKeepalivePageSource(
			[]Vault{{Name: "a"}, {Name: "b"}}, "topic",
			HTTPVaultAPIClient{BaseURL: server.URL + "/api/v1"}, nil,
		)
		pages, err := source(ctx)
		gomega.Expect(err).To(gomega.Not(gomega.HaveOccurred()))
		byVault := map[string]string{}
		for _, page := range pages {
			byVault[page.Vault] = page.Name
		}
		gomega.Expect(byVault).To(gomega.Equal(map[string]string{"a": "Only A", "b": "Only B"}))
	})
})

// twoVaultLister answers per vault name, so one spec can hold a failing vault
// and a healthy one in the same call — the partial-outage shape fakeTaskLister
// cannot express, since it fails every vault or none.
type twoVaultLister struct {
	bad  error
	good []VaultAPIRow
}

func (l *twoVaultLister) ListVault(_ context.Context, _, vault string) ([]VaultAPIRow, error) {
	if vault == "bad" {
		return nil, l.bad
	}
	return l.good, nil
}

func (l *twoVaultLister) Page(context.Context, string, string, string) (VaultAPIPage, error) {
	return VaultAPIPage{}, nil
}
