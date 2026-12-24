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

	ginkgo.It("resolves a YAML empty spelling as no managed_by owner", func() {
		placeholder := reader
		placeholder.rows = map[string][]pkg.VaultAPIRow{
			"task": {{Vault: "vault", Title: "Task One", Path: "25 Tasks/Task One.md", ManagedBy: "null"}},
		}
		index := fleetboard.VaultIndexFromVaultAPI(ctx, placeholder, lister, nil)

		owner, ok := index.ManagedByOf("Task One")
		gomega.Expect(ok).To(gomega.BeFalse(), "null is not an owner")
		gomega.Expect(owner).To(gomega.BeEmpty())
	})

	ginkgo.It("lists only the wanted vaults on a scoped read", func() {
		scoped := &scopedIndexReader{indexReader: reader}

		index := fleetboard.VaultIndexFromVaultAPI(ctx, scoped, lister, []string{"/vault"})

		gomega.Expect(index).NotTo(gomega.BeNil())
		gomega.Expect(scoped.calls).NotTo(gomega.BeEmpty())
		for _, vault := range scoped.calls {
			gomega.Expect(vault).To(gomega.Equal("vault"),
				"a scoped read lists only the matched vault, not the whole fleet")
		}
	})

	ginkgo.It("asks for the projected fields on a scoped read when the reader supports it", func() {
		fields := &fieldsIndexReader{scopedIndexReader: scopedIndexReader{indexReader: reader}}

		index := fleetboard.VaultIndexFromVaultAPI(ctx, fields, lister, []string{"/vault"})

		gomega.Expect(index).NotTo(gomega.BeNil())
		gomega.Expect(fields.calls).To(gomega.BeEmpty(), "the full per-vault list is not read")
		gomega.Expect(fields.fieldsCalls).NotTo(gomega.BeEmpty())
		for _, vault := range fields.fieldsCalls {
			gomega.Expect(vault).To(gomega.Equal("vault"))
		}
		for _, fields := range fields.fieldSets {
			gomega.Expect(fields).To(gomega.ContainElements("id", "vault", "path", "title", "goals", "managed_by"))
		}
		gomega.Expect(index.GoalsOf("Task One")).To(gomega.Equal([]string{"Goal A"}))
	})

	ginkgo.It("falls back to the per-vault full list when the projection is refused as unknown_field", func() {
		fields := &fieldsIndexReader{
			scopedIndexReader: scopedIndexReader{indexReader: reader},
			fieldsErr:         pkg.ErrVaultAPIUnknownField,
		}

		index := fleetboard.VaultIndexFromVaultAPI(ctx, fields, lister, []string{"/vault"})

		gomega.Expect(index).NotTo(gomega.BeNil(),
			"an older vault-api must not turn a readable index into nil")
		gomega.Expect(fields.fieldsCalls).NotTo(gomega.BeEmpty())
		gomega.Expect(fields.calls).NotTo(gomega.BeEmpty(), "the full per-vault list is the fallback")
		gomega.Expect(index.GoalsOf("Task One")).To(gomega.Equal([]string{"Goal A"}))
	})

	ginkgo.It("resolves a duplicate title deterministically by vault then path", func() {
		dup := reader
		dup.rows = map[string][]pkg.VaultAPIRow{
			"task": {
				{Vault: "vault", Title: "Same", Path: "50 Notes/Same.md", ManagedBy: "[[Topic Z]]"},
				{Vault: "vault", Title: "Same", Path: "25 Tasks/Same.md", ManagedBy: "[[Topic A]]"},
			},
		}
		index := fleetboard.VaultIndexFromVaultAPI(ctx, dup, lister, nil)

		owner, ok := index.ManagedByOf("Same")
		gomega.Expect(ok).To(gomega.BeTrue())
		gomega.Expect(owner).To(gomega.Equal("Topic Z"),
			"the later path in sorted order wins, whatever the row order")
	})
})

// scopedIndexReader is an indexReader that also supports the per-vault list,
// recording which vaults a scoped read asks for.
type scopedIndexReader struct {
	indexReader
	calls []string
}

func (r *scopedIndexReader) ListVault(_ context.Context, kind, vault string) ([]pkg.VaultAPIRow, error) {
	r.calls = append(r.calls, vault)
	return r.rows[kind], nil
}

// fieldsIndexReader is a scopedIndexReader that also supports the projected
// per-vault list, recording the vaults and field sets it is asked for.
type fieldsIndexReader struct {
	scopedIndexReader
	fieldsCalls []string
	fieldSets   [][]string
	fieldsErr   error
}

func (r *fieldsIndexReader) ListVaultFields(
	_ context.Context, kind, vault string, fields []string,
) ([]pkg.VaultAPIRow, error) {
	r.fieldsCalls = append(r.fieldsCalls, vault)
	r.fieldSets = append(r.fieldSets, fields)
	if r.fieldsErr != nil {
		return nil, r.fieldsErr
	}
	return r.rows[kind], nil
}
