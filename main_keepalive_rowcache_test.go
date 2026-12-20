// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package main

import (
	"context"
	"errors"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"

	"github.com/bborbe/claude-supervisor/pkg"
)

// fakeKeepaliveRows serves fixed rows and counts list/page reads, so a test can
// prove the tick lists a vault once.
type fakeKeepaliveRows struct {
	rows      []pkg.VaultAPIRow
	err       error
	listCalls int
	pageCalls int
}

func (f *fakeKeepaliveRows) ListVault(
	context.Context,
	string,
	string,
) ([]pkg.VaultAPIRow, error) {
	f.listCalls++
	return f.rows, f.err
}

func (f *fakeKeepaliveRows) Page(
	context.Context,
	string,
	string,
	string,
) (pkg.VaultAPIPage, error) {
	f.pageCalls++
	return pkg.VaultAPIPage{}, nil
}

var _ = ginkgo.Describe("keepaliveRowCache", func() {
	ctx := context.Background()

	ginkgo.It("lists a vault once per tick, and lists again after Reset", func() {
		inner := &fakeKeepaliveRows{rows: []pkg.VaultAPIRow{{Title: "Some Task"}}}
		cache := newKeepaliveRowCache(inner)

		first, err := cache.ListVault(ctx, "task", "private-personal")
		second, err := cache.ListVault(ctx, "task", "private-personal")

		gomega.Expect(err).To(gomega.BeNil())
		gomega.Expect(first).To(gomega.Equal(second))
		gomega.Expect(inner.listCalls).To(gomega.Equal(1))

		cache.Reset()
		_, err = cache.ListVault(ctx, "task", "private-personal")
		gomega.Expect(err).To(gomega.BeNil())
		gomega.Expect(inner.listCalls).To(gomega.Equal(2))
	})

	ginkgo.It("keeps different kinds and vaults apart", func() {
		inner := &fakeKeepaliveRows{rows: []pkg.VaultAPIRow{{Title: "row"}}}
		cache := newKeepaliveRowCache(inner)

		_, err := cache.ListVault(ctx, "task", "private-personal")
		gomega.Expect(err).To(gomega.BeNil())
		_, err = cache.ListVault(ctx, "task", "seibert-brogrammers")
		gomega.Expect(err).To(gomega.BeNil())
		_, err = cache.ListVault(ctx, "goal", "private-personal")
		gomega.Expect(err).To(gomega.BeNil())

		gomega.Expect(inner.listCalls).To(gomega.Equal(3))
	})

	ginkgo.It("caches a list error for the rest of the tick and clears it on Reset", func() {
		inner := &fakeKeepaliveRows{err: errors.New("vault-api down")}
		cache := newKeepaliveRowCache(inner)

		_, firstErr := cache.ListVault(ctx, "task", "private-personal")
		_, secondErr := cache.ListVault(ctx, "task", "private-personal")

		gomega.Expect(firstErr).To(gomega.HaveOccurred())
		gomega.Expect(secondErr).To(gomega.HaveOccurred())
		gomega.Expect(inner.listCalls).To(gomega.Equal(1))

		inner.err = nil
		inner.rows = []pkg.VaultAPIRow{{Title: "recovered"}}
		cache.Reset()
		rows, err := cache.ListVault(ctx, "task", "private-personal")
		gomega.Expect(err).To(gomega.BeNil())
		gomega.Expect(rows).To(gomega.HaveLen(1))
	})

	ginkgo.It("delegates Page without caching it", func() {
		inner := &fakeKeepaliveRows{}
		cache := newKeepaliveRowCache(inner)

		_, _ = cache.Page(ctx, "task", "id-1", "private-personal")
		_, _ = cache.Page(ctx, "task", "id-1", "private-personal")

		gomega.Expect(inner.pageCalls).To(gomega.Equal(2))
	})
})
