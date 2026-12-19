// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package fleetboard_test

import (
	"context"
	"errors"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"

	"github.com/bborbe/claude-supervisor/pkg"
	"github.com/bborbe/claude-supervisor/pkg/fleetboard"
)

type indexReader struct {
	rows    map[string][]pkg.VaultAPIRow
	members map[string][]string
	err     error
	pageErr error
}

func (r indexReader) ListAll(_ context.Context, kind string) ([]pkg.VaultAPIRow, error) {
	if r.err != nil {
		return nil, r.err
	}
	return r.rows[kind], nil
}

func (r indexReader) Page(_ context.Context, _, id, _ string) (pkg.VaultAPIPage, error) {
	if r.pageErr != nil {
		return pkg.VaultAPIPage{}, r.pageErr
	}
	return pkg.VaultAPIPage{Members: r.members[id]}, nil
}

type indexLister struct {
	vaults []pkg.Vault
	err    error
}

func (l indexLister) List(context.Context) ([]pkg.Vault, error) {
	return l.vaults, l.err
}

var _ = ginkgo.Describe("VaultIndexFromVaultAPI", func() {
	ctx := context.Background()

	reader := indexReader{
		rows: map[string][]pkg.VaultAPIRow{
			"topic": {{ID: "Topic A", Vault: "vault", Title: "Topic A", Path: "23 Topics/Topic A.md"}},
			"goal":  {{Vault: "vault", Title: "Goal A", Path: "24 Goals/Goal A.md"}},
			"task": {{
				Vault: "vault", Title: "Task One", Path: "25 Tasks/Task One.md",
				Goals: []string{"[[Goal A]]"}, ManagedBy: "[[Topic A]]",
			}},
		},
		members: map[string][]string{"Topic A": {"Goal A"}},
	}
	lister := indexLister{vaults: []pkg.Vault{{Name: "vault", Path: "/vault"}}}

	ginkgo.It("answers the task links and topic membership from the rows", func() {
		index := fleetboard.VaultIndexFromVaultAPI(ctx, reader, lister, nil)

		gomega.Expect(index.GoalsOf("Task One")).To(gomega.Equal([]string{"Goal A"}))
		managedBy, ok := index.ManagedByOf("Task One")
		gomega.Expect(ok).To(gomega.BeTrue())
		gomega.Expect(managedBy).To(gomega.Equal("Topic A"))
		gomega.Expect(index.TopicsOf("Goal A")).To(gomega.Equal([]string{"Topic A"}))
		kind, name, ok := index.Subject("Topic A")
		gomega.Expect(ok).To(gomega.BeTrue())
		gomega.Expect(kind).To(gomega.Equal("topic"))
		gomega.Expect(name).To(gomega.Equal("Topic A"))
	})

	ginkgo.It("returns nil on a vault-api outage so a caller can tell unreadable from empty", func() {
		index := fleetboard.VaultIndexFromVaultAPI(
			ctx, indexReader{err: errors.New("vault-api unavailable")}, lister, nil,
		)

		gomega.Expect(index).To(gomega.BeNil())
	})

	ginkgo.It("returns nil on a cancelled context", func() {
		cancelled, cancel := context.WithCancel(ctx)
		cancel()

		index := fleetboard.VaultIndexFromVaultAPI(cancelled, reader, lister, nil)

		gomega.Expect(index).To(gomega.BeNil())
	})

	ginkgo.It("keeps a nil index from panicking the grouping", func() {
		grouping := fleetboard.BuildGrouping(nil, nil, nil, nil, nil)

		gomega.Expect(grouping).NotTo(gomega.BeNil())
	})

	ginkgo.It("returns nil on a topic Page error rather than a partial index", func() {
		partial := reader
		partial.pageErr = errors.New("vault-api unavailable")

		index := fleetboard.VaultIndexFromVaultAPI(ctx, partial, lister, nil)

		gomega.Expect(index).To(gomega.BeNil(),
			"a dropped topic reads as no manager instead of unreadable")
	})

	ginkgo.It("returns nil when a scoped read matches no configured vault", func() {
		index := fleetboard.VaultIndexFromVaultAPI(ctx, reader, lister, []string{"/other"})

		gomega.Expect(index).To(gomega.BeNil(),
			"a stale or unregistered root is unreadable, not an empty fleet")
	})
})
