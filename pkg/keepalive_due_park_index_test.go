// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"context"

	"github.com/bborbe/errors"
	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

// ⚠️ The counting fake is flagged_snapshot_test.go's: it already counts per kind,
// and its ListAllCalls reports the transport total LoadDueParkIndex reads.

var _ = ginkgo.Describe("LoadDueParkIndex", func() {
	ctx := context.Background()

	// ⚠️ The whole point of the row: one read per kind, whatever the due depth.
	// The per-row readers this replaces issued 3 downloads per due task.
	ginkgo.It("reads each kind exactly once per load", func() {
		client := newCountingVaultAPI(fakeVaultAPI{all: map[string][]VaultAPIRow{
			"task": {{Title: "Gated Row", Vault: "private-personal", Status: "in_progress"}},
			"goal": {{Title: "Some Goal", Vault: "private-personal", Status: "in_progress"}},
		}})

		index, err := LoadDueParkIndex(ctx, client)

		gomega.Expect(err).To(gomega.Not(gomega.HaveOccurred()))
		gomega.Expect(client.ListAllCount("task")).To(gomega.Equal(1))
		gomega.Expect(client.ListAllCount("goal")).To(gomega.Equal(1))
		gomega.Expect(index.Calls).To(gomega.Equal(int64(2)))
		gomega.Expect(index.Counted).To(gomega.BeTrue())
		gomega.Expect(index.TaskRows).To(gomega.HaveLen(1))
	})

	ginkgo.It("surfaces a list failure rather than answering an empty index", func() {
		client := newCountingVaultAPI(fakeVaultAPI{err: errors.New(ctx, "vault-api unavailable")})

		_, err := LoadDueParkIndex(ctx, client)

		gomega.Expect(err).To(gomega.HaveOccurred())
	})

	ginkgo.It("refuses a load wired without a client", func() {
		_, err := LoadDueParkIndex(ctx, nil)

		gomega.Expect(err).To(gomega.HaveOccurred())
	})

	// The projection must carry `blocked_by`: the fake blanks any field the
	// request did not name, so a missing field would silently report every gated
	// row as unblocked.
	ginkgo.It("reads blocked_by through the projection", func() {
		client := newCountingVaultAPI(fakeVaultAPI{all: map[string][]VaultAPIRow{
			"task": {
				{Title: "Gated Row", Vault: "private-personal", Status: "in_progress", BlockedBy: []string{"[[Blocker A]]"}},
				{Title: "Blocker A", Vault: "private-personal", Status: "in_progress"},
			},
		}})

		index, err := LoadDueParkIndex(ctx, client)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		blockers, err := index.Blockers("Gated Row")

		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(blockers).To(gomega.Equal([]string{"Blocker A"}))
	})

	// The goal list stays the full-row read (vault-api's goalTopicQuery refuses
	// `fields`): a blocker naming an open goal must stay unresolved.
	ginkgo.It("reads goal statuses through the full goal list", func() {
		client := newCountingVaultAPI(fakeVaultAPI{all: map[string][]VaultAPIRow{
			"task": {
				{Title: "Gated Row", Vault: "private-personal", Status: "in_progress", BlockedBy: []string{"[[Some Goal]]"}},
			},
			"goal": {
				{Title: "Some Goal", Vault: "private-personal", Status: "in_progress"},
			},
		}})

		index, err := LoadDueParkIndex(ctx, client)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		blockers, err := index.Blockers("Gated Row")

		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(blockers).To(gomega.Equal([]string{"Some Goal"}))
	})

	// The shared index projection is the same request the flagged tick, the
	// session census and the close pass make, so the read cache serves all of them
	// from one unfiltered task download. A vault-api that predates one of those
	// fields answers 400 unknown_field and the loader falls back to the narrow
	// due-park projection.
	ginkgo.It("asks for the shared index projection and falls back on an unknown field", func() {
		client := &unknownFieldVaultAPI{fakeVaultAPI: fakeVaultAPI{all: map[string][]VaultAPIRow{
			"task": {
				{Title: "Gated Row", Vault: "private-personal", Status: "in_progress", BlockedBy: []string{"[[Blocker A]]"}},
				{Title: "Blocker A", Vault: "private-personal", Status: "in_progress"},
			},
		}}}

		index, err := LoadDueParkIndex(ctx, client)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(client.asked).To(gomega.Equal([][]string{
			VaultIndexFields("task"), dueParkTaskFields,
		}))
		blockers, err := index.Blockers("Gated Row")
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(blockers).To(gomega.Equal([]string{"Blocker A"}))
	})
})

// unknownFieldVaultAPI refuses any projection naming `goals` with
// ErrVaultAPIUnknownField and serves the rest, standing in for an index that
// predates one of the shared index fields.
type unknownFieldVaultAPI struct {
	fakeVaultAPI
	asked [][]string
}

func (u *unknownFieldVaultAPI) ListFields(
	ctx context.Context, kind string, fields []string,
) ([]VaultAPIRow, error) {
	u.asked = append(u.asked, append([]string(nil), fields...))
	for _, name := range fields {
		if name == "goals" {
			return nil, ErrVaultAPIUnknownField
		}
	}
	return u.fakeVaultAPI.ListFields(ctx, kind, fields)
}

var _ = ginkgo.Describe("DueParkIndex.Blockers", func() {
	indexOf := func(rows ...VaultAPIRow) DueParkIndex {
		return DueParkIndex{TaskRows: rows, GoalStatus: map[string]string{}}
	}

	ginkgo.It("returns the unresolved blocker of a gated task", func() {
		index := indexOf(
			VaultAPIRow{Title: "Gated Row", Vault: "private-personal", Status: "in_progress", BlockedBy: []string{"[[Blocker A]]"}},
			VaultAPIRow{Title: "Blocker A", Vault: "private-personal", Status: "in_progress"},
		)

		blockers, err := index.Blockers("Gated Row")

		gomega.Expect(err).To(gomega.Not(gomega.HaveOccurred()))
		gomega.Expect(blockers).To(gomega.Equal([]string{"Blocker A"}))
	})

	// ⚠️ The resolved-blocker control: a blocker the index reports `completed`
	// must NOT keep the row gated, or a naive `len(blocked_by) > 0` skip would
	// gate every row forever once its blocker had closed.
	ginkgo.It("returns nothing when every blocker is completed", func() {
		index := indexOf(
			VaultAPIRow{Title: "Freed Row", Vault: "private-personal", Status: "in_progress", BlockedBy: []string{"[[Blocker A]]"}},
			VaultAPIRow{Title: "Blocker A", Vault: "private-personal", Status: "completed"},
		)

		blockers, err := index.Blockers("Freed Row")

		gomega.Expect(err).To(gomega.Not(gomega.HaveOccurred()))
		gomega.Expect(blockers).To(gomega.BeEmpty())
	})

	ginkgo.It("keeps a row gated by an open goal", func() {
		index := DueParkIndex{
			TaskRows: []VaultAPIRow{
				{Title: "Gated Row", Vault: "private-personal", Status: "in_progress", BlockedBy: []string{"[[Some Goal]]"}},
			},
			GoalStatus: map[string]string{
				vaultSubjectKey("private-personal", "goal", "some goal"): "in_progress",
			},
		}

		blockers, err := index.Blockers("Gated Row")

		gomega.Expect(err).To(gomega.Not(gomega.HaveOccurred()))
		gomega.Expect(blockers).To(gomega.Equal([]string{"Some Goal"}))
	})

	ginkgo.It("returns nothing for a task the index does not carry", func() {
		index := indexOf(
			VaultAPIRow{Title: "Some Other Row", Vault: "private-personal", Status: "in_progress"},
		)

		blockers, err := index.Blockers("Unknown Row")

		gomega.Expect(err).To(gomega.Not(gomega.HaveOccurred()))
		gomega.Expect(blockers).To(gomega.BeEmpty())
	})
})

var _ = ginkgo.Describe("DueParkIndex.TaskStatus", func() {
	indexOf := func(rows ...VaultAPIRow) DueParkIndex {
		return DueParkIndex{TaskRows: rows}
	}

	ginkgo.DescribeTable("answers the status the per-row reader answered",
		func(rows []VaultAPIRow, task, want string) {
			status, err := indexOf(rows...).TaskStatus(task)

			gomega.Expect(err).To(gomega.Not(gomega.HaveOccurred()))
			gomega.Expect(status).To(gomega.Equal(want))
		},
		ginkgo.Entry("an open row",
			[]VaultAPIRow{{Title: "Row", Status: "in_progress"}}, "Row", "in_progress"),
		ginkgo.Entry("a completed row",
			[]VaultAPIRow{{Title: "Row", Status: "completed"}}, "Row", "completed"),
		ginkgo.Entry("a held row",
			[]VaultAPIRow{{Title: "Row", Status: "hold"}}, "Row", "hold"),
		ginkgo.Entry("a row the index does not carry",
			[]VaultAPIRow{{Title: "Other", Status: "in_progress"}}, "Row", ""),
		// ⚠️ A same-titled row in another vault that is NOT terminal answers its own
		// status: releasing on this one's behalf would drop a live watch.
		ginkgo.Entry("a same-titled row in another vault that is open",
			[]VaultAPIRow{
				{Title: "Row", Vault: "other", Status: "completed"},
				{Title: "Row", Vault: "private-personal", Status: "in_progress"},
			}, "Row", "in_progress"),
	)
})
