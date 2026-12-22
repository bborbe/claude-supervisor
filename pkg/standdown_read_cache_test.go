// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"context"
	"time"

	"github.com/bborbe/errors"
	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

var _ = ginkgo.Describe("StanddownReadCache", func() {
	var (
		ctx     context.Context
		now     time.Time
		cache   *StanddownReadCache
		fetches int
	)

	ginkgo.BeforeEach(func() {
		ctx = context.Background()
		now = time.Date(2026, 12, 22, 10, 0, 0, 0, time.UTC)
		cache = NewStanddownReadCache(3*time.Minute, func() time.Time { return now })
		fetches = 0
	})

	fetch := func(rows []StanddownRow) func(context.Context) ([]StanddownRow, error) {
		return func(context.Context) ([]StanddownRow, error) {
			fetches++
			return rows, nil
		}
	}

	ginkgo.It("serves a second call inside the ttl from the first fetch", func() {
		rows := []StanddownRow{{Title: "A", Path: "24 Goals/A.md", Vault: "v"}}

		first, err := cache.Rows(ctx, OpenKindTask, fetch(rows))
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		second, err := cache.Rows(ctx, OpenKindTask, fetch(rows))
		gomega.Expect(err).NotTo(gomega.HaveOccurred())

		gomega.Expect(second).To(gomega.Equal(first))
		gomega.Expect(fetches).To(gomega.Equal(1))
	})

	ginkgo.It("refetches once the ttl has passed", func() {
		rows := []StanddownRow{{Title: "A"}}
		_, err := cache.Rows(ctx, OpenKindTask, fetch(rows))
		gomega.Expect(err).NotTo(gomega.HaveOccurred())

		now = now.Add(StanddownReadCacheTTL + time.Second)
		_, err = cache.Rows(ctx, OpenKindTask, fetch(rows))
		gomega.Expect(err).NotTo(gomega.HaveOccurred())

		gomega.Expect(fetches).To(gomega.Equal(2))
	})

	ginkgo.It("keeps one entry per kind", func() {
		_, err := cache.Rows(ctx, OpenKindGoal, fetch([]StanddownRow{{Title: "G"}}))
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		_, err = cache.Rows(ctx, OpenKindTask, fetch([]StanddownRow{{Title: "T"}}))
		gomega.Expect(err).NotTo(gomega.HaveOccurred())

		gomega.Expect(fetches).To(gomega.Equal(2))
	})

	ginkgo.It("does not cache a fetch error", func() {
		_, err := cache.Rows(ctx, OpenKindTask, func(context.Context) ([]StanddownRow, error) {
			return nil, errors.Errorf(ctx, "vault-api down")
		})
		gomega.Expect(err).To(gomega.HaveOccurred())

		rows := []StanddownRow{{Title: "A"}}
		got, err := cache.Rows(ctx, OpenKindTask, fetch(rows))
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(got).To(gomega.Equal(rows))
		gomega.Expect(fetches).To(gomega.Equal(1))
	})

	ginkgo.It("fetches straight through when the cache is nil", func() {
		var nilCache *StanddownReadCache
		rows := []StanddownRow{{Title: "A"}}
		got, err := nilCache.Rows(ctx, OpenKindTask, fetch(rows))
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(got).To(gomega.Equal(rows))
		gomega.Expect(fetches).To(gomega.Equal(1))
	})

	ginkgo.It("returns nil for a ttl of zero or less", func() {
		gomega.Expect(NewStanddownReadCache(0, nil)).To(gomega.BeNil())
		gomega.Expect(NewStanddownReadCache(-time.Second, nil)).To(gomega.BeNil())
	})
})
