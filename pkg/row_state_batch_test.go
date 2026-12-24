// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"context"
	"fmt"
	"time"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

type fakeRowStateRowsSource struct {
	rows  map[string][]VaultAPIRow
	err   error
	calls []string
}

func (f *fakeRowStateRowsSource) ListRows(
	_ context.Context, kind, vault string,
) ([]VaultAPIRow, error) {
	f.calls = append(f.calls, kind+"|"+vault)
	if f.err != nil {
		return nil, f.err
	}
	return f.rows[kind+"|"+vault], nil
}

type recordingJoiner struct {
	calls [][]int
	panes map[int]string
}

func (j *recordingJoiner) PanesForPIDs(
	_ context.Context, pids []int,
) (map[int]string, error) {
	j.calls = append(j.calls, append([]int(nil), pids...))
	return j.panes, nil
}

var _ = ginkgo.Describe("RowStateBatchSurface", func() {
	var (
		ctx      context.Context
		rows     *fakeRowStateRowsSource
		joiner   *recordingJoiner
		entries  []RegistryEntry
		children []Session
		surface  *RowStateBatchSurface
	)

	ginkgo.BeforeEach(func() {
		ctx = context.Background()
		rows = &fakeRowStateRowsSource{rows: map[string][]VaultAPIRow{
			"task|private-personal": {
				{Title: "Live", SessionID: "s1", Status: "in_progress", Running: true, RunningSet: true},
				{Title: "Idle", Status: "next"},
				{Title: "Closing", SessionID: "s2", Status: "in_progress", Running: false, RunningSet: true},
			},
		}}
		joiner = &recordingJoiner{panes: map[int]string{10: "7", 20: "8"}}
		entries = nil
		children = []Session{
			{ID: "s1", State: StateIdle, Mode: string(RowSessionTypeHeadless)},
			{ID: "s2", State: StateIdle, Mode: string(RowSessionTypeHeadless)},
		}
		surface = &RowStateBatchSurface{
			Vaults:   fixedVaultLister{vaults: []Vault{{Name: "private-personal", Path: "/vault"}}},
			OwnVault: DaemonVault{Name: "private-personal"},
			Rows:     rows,
			Registry: &fakeFleetRegistry{entries: entries},
			Children: func(context.Context) ([]Session, error) { return children, nil },
			Heartbeats: func(context.Context) ([]HeartbeatRow, error) {
				return nil, nil
			},
			Joiner: joiner,
			Now:    fixedNow(time.Date(2026, 12, 22, 12, 0, 0, 0, time.UTC)),
		}
	})

	ginkgo.It("reads each vault and kind once for many rows and keeps request order", func() {
		result, err := surface.ServeBatch(ctx, RowStateBatchRequest{Rows: []RowStateRequest{
			{Vault: "private-personal", Kind: "task", Name: "Idle"},
			{Vault: "private-personal", Kind: "task", Name: "Live"},
			{Vault: "private-personal", Kind: "task", Name: "Closing"},
			{Vault: "private-personal", Kind: "task", Name: "Live"},
		}})

		gomega.Expect(err).To(gomega.BeNil())
		gomega.Expect(rows.calls).To(gomega.Equal([]string{"task|private-personal"}))
		gomega.Expect(result.Rows).To(gomega.HaveLen(4))
		gomega.Expect(result.Rows[0].Name).To(gomega.Equal("Idle"))
		gomega.Expect(result.Rows[0].State).To(gomega.Equal(RowSessionStateNoSession))
		gomega.Expect(result.Rows[1].State).To(gomega.Equal(RowSessionStateLive))
		gomega.Expect(result.Rows[1].SessionType).To(gomega.Equal(RowSessionTypeHeadless))
		gomega.Expect(result.Rows[2].State).To(gomega.Equal(RowSessionStateClosing))
		gomega.Expect(result.Rows[3].State).To(gomega.Equal(RowSessionStateLive))
	})

	ginkgo.It("keeps the first row a duplicated title carries", func() {
		rows.rows["task|private-personal"] = []VaultAPIRow{
			{Title: "Dup", SessionID: "s1", Status: "in_progress", Running: true, RunningSet: true},
			{Title: "Dup", SessionID: "s2", Status: "in_progress", Running: true, RunningSet: true},
		}

		result, err := surface.ServeBatch(ctx, RowStateBatchRequest{Rows: []RowStateRequest{
			{Vault: "private-personal", Kind: "task", Name: "Dup"},
		}})

		gomega.Expect(err).To(gomega.BeNil())
		gomega.Expect(result.Rows[0].SessionID).To(gomega.Equal("s1"))
		gomega.Expect(result.Rows[0].State).To(gomega.Equal(RowSessionStateLive))
	})

	ginkgo.It("keeps the first row a duplicated title carries through the cached index", func() {
		rows.rows["task|private-personal"] = []VaultAPIRow{
			{Title: "Dup", SessionID: "s1", Status: "in_progress", Running: true, RunningSet: true},
			{Title: "Dup", SessionID: "s2", Status: "in_progress", Running: true, RunningSet: true},
		}

		result, err := surface.ServeBatch(ctx, RowStateBatchRequest{Rows: []RowStateRequest{
			{Vault: "private-personal", Kind: "task", Name: "Dup"},
			{Vault: "private-personal", Kind: "task", Name: "Missing"},
		}})

		gomega.Expect(err).To(gomega.BeNil())
		gomega.Expect(result.Rows[0].SessionID).To(gomega.Equal("s1"))
		gomega.Expect(result.Rows[1].State).To(gomega.Equal(RowSessionStateUnknown))
	})

	ginkgo.It("reuses the title index across batches while the row list is the same", func() {
		request := RowStateBatchRequest{Rows: []RowStateRequest{
			{Vault: "private-personal", Kind: "task", Name: "Idle"},
			{Vault: "private-personal", Kind: "task", Name: "Live"},
		}}

		_, err := surface.ServeBatch(ctx, request)
		gomega.Expect(err).To(gomega.BeNil())
		group := rowStateGroup{vault: "private-personal", kind: "task"}
		first, cached := surface.titleIndexes.byGroup[group]
		gomega.Expect(cached).To(gomega.BeTrue())

		_, err = surface.ServeBatch(ctx, request)
		gomega.Expect(err).To(gomega.BeNil())
		second, cached := surface.titleIndexes.byGroup[group]
		gomega.Expect(cached).To(gomega.BeTrue())
		gomega.Expect(fmt.Sprintf("%p", second.index)).
			To(gomega.Equal(fmt.Sprintf("%p", first.index)))
		gomega.Expect(&second.rows[0] == &first.rows[0]).To(gomega.BeTrue())
	})

	ginkgo.It("rebuilds the title index when the row list changes", func() {
		request := RowStateBatchRequest{Rows: []RowStateRequest{
			{Vault: "private-personal", Kind: "task", Name: "Idle"},
			{Vault: "private-personal", Kind: "task", Name: "Live"},
		}}
		_, err := surface.ServeBatch(ctx, request)
		gomega.Expect(err).To(gomega.BeNil())
		group := rowStateGroup{vault: "private-personal", kind: "task"}
		first := surface.titleIndexes.byGroup[group]

		rows.rows["task|private-personal"] = []VaultAPIRow{
			{Title: "Idle", SessionID: "s2", Status: "in_progress", Running: true, RunningSet: true},
			{Title: "Live", SessionID: "s1", Status: "in_progress", Running: true, RunningSet: true},
		}
		result, err := surface.ServeBatch(ctx, request)
		gomega.Expect(err).To(gomega.BeNil())
		gomega.Expect(result.Rows[0].SessionID).To(gomega.Equal("s2"))
		gomega.Expect(result.Rows[0].State).To(gomega.Equal(RowSessionStateLive))

		second := surface.titleIndexes.byGroup[group]
		gomega.Expect(fmt.Sprintf("%p", second.index)).
			ToNot(gomega.Equal(fmt.Sprintf("%p", first.index)))
	})

	ginkgo.It("refuses every row of a foreign vault with the same detail", func() {
		surface.Vaults = fixedVaultLister{vaults: []Vault{
			{Name: "private-personal", Path: "/vault"},
			{Name: "seibert-personal", Path: "/foreign"},
		}}
		rows.rows["task|seibert-personal"] = []VaultAPIRow{
			{Title: "A", SessionID: "s1", Status: "in_progress"},
		}

		result, err := surface.ServeBatch(ctx, RowStateBatchRequest{Rows: []RowStateRequest{
			{Vault: "seibert-personal", Kind: "task", Name: "A"},
			{Vault: "seibert-personal", Kind: "task", Name: "A"},
		}})

		gomega.Expect(err).To(gomega.BeNil())
		gomega.Expect(result.Rows[0].State).To(gomega.Equal(RowSessionStateUnknown))
		gomega.Expect(result.Rows[0].Detail).To(gomega.ContainSubstring("refusing to open a row from vault"))
		gomega.Expect(result.Rows[1].Detail).To(gomega.Equal(result.Rows[0].Detail))
		gomega.Expect(rows.calls).To(gomega.BeEmpty())
	})

	ginkgo.It("reports unknown with a detail for an unknown vault and a missing page", func() {
		result, err := surface.ServeBatch(ctx, RowStateBatchRequest{Rows: []RowStateRequest{
			{Vault: "other", Kind: "task", Name: "Live"},
			{Vault: "private-personal", Kind: "task", Name: "Missing"},
		}})

		gomega.Expect(err).To(gomega.BeNil())
		gomega.Expect(result.Rows[0].State).To(gomega.Equal(RowSessionStateUnknown))
		gomega.Expect(result.Rows[0].Detail).To(gomega.ContainSubstring("not configured"))
		gomega.Expect(result.Rows[1].State).To(gomega.Equal(RowSessionStateUnknown))
		gomega.Expect(result.Rows[1].Detail).To(gomega.ContainSubstring("not found"))
	})

	ginkgo.It("reports unknown for every row when the vault list fails", func() {
		rows.err = context.DeadlineExceeded

		result, err := surface.ServeBatch(ctx, RowStateBatchRequest{Rows: []RowStateRequest{
			{Vault: "private-personal", Kind: "task", Name: "Live"},
		}})

		gomega.Expect(err).To(gomega.BeNil())
		gomega.Expect(result.Rows[0].State).To(gomega.Equal(RowSessionStateUnknown))
		gomega.Expect(result.Rows[0].Detail).NotTo(gomega.BeEmpty())
	})

	ginkgo.It("resolves interactive panes in one join call", func() {
		children = []Session{
			{ID: "s1", State: StateIdle, Mode: string(RowSessionTypeInteractive)},
			{ID: "s2", State: StateIdle, Mode: string(RowSessionTypeInteractive)},
		}
		entries = []RegistryEntry{{SessionID: "s1", PID: 10}, {SessionID: "s2", PID: 20}}
		surface.Registry = &fakeFleetRegistry{entries: entries}

		result, err := surface.ServeBatch(ctx, RowStateBatchRequest{Rows: []RowStateRequest{
			{Vault: "private-personal", Kind: "task", Name: "Live"},
			{Vault: "private-personal", Kind: "task", Name: "Closing"},
		}})

		gomega.Expect(err).To(gomega.BeNil())
		gomega.Expect(result.Rows[0].SessionType).To(gomega.Equal(RowSessionTypeInteractive))
		gomega.Expect(result.Rows[0].Pane).To(gomega.Equal("7"))
		gomega.Expect(result.Rows[1].Pane).To(gomega.Equal("8"))
		gomega.Expect(joiner.calls).To(gomega.HaveLen(1))
		gomega.Expect(joiner.calls[0]).To(gomega.ConsistOf(10, 20))
	})

	ginkgo.It("rejects a malformed row and an oversized batch", func() {
		_, err := surface.ServeBatch(ctx, RowStateBatchRequest{Rows: []RowStateRequest{
			{Vault: "private-personal", Kind: "bogus", Name: "Live"},
		}})
		gomega.Expect(err).To(gomega.HaveOccurred())
		gomega.Expect(err).To(gomega.MatchError(ErrInvalidRowStateRequest))

		many := make([]RowStateRequest, MaxRowStateBatchRows+1)
		for i := range many {
			many[i] = RowStateRequest{Vault: "private-personal", Kind: "task", Name: "Live"}
		}
		_, err = surface.ServeBatch(ctx, RowStateBatchRequest{Rows: many})
		gomega.Expect(err).To(gomega.MatchError(ErrInvalidRowStateRequest))
	})
})

var _ = ginkgo.DescribeTable("RowStateBatchSurface keeps an operator-flagged row out of closing",
	func(row VaultAPIRow, closing bool) {
		row.RunningSet = true
		gomega.Expect((&RowStateBatchSurface{}).wantsClosed(row)).To(gomega.Equal(closing))
	},
	ginkgo.Entry("operator flag", VaultAPIRow{Status: "in_progress", Flag: true, FlagSetBy: "operator"}, false),
	ginkgo.Entry("legacy flag", VaultAPIRow{Status: "in_progress", Flag: true, FlagSetBy: "legacy"}, false),
	ginkgo.Entry("agent flag", VaultAPIRow{Status: "in_progress", Flag: true, FlagSetBy: "agent"}, true),
	ginkgo.Entry("no flag", VaultAPIRow{Status: "in_progress"}, true),
	ginkgo.Entry("held", VaultAPIRow{Status: "hold", Flag: true, FlagSetBy: "operator"}, true),
	ginkgo.Entry("finished", VaultAPIRow{Status: "completed", Flag: true, FlagSetBy: "operator"}, true),
)

var _ = ginkgo.It("projects the flag and its writer for the batch row state", func() {
	gomega.Expect(rowStateListFields).To(gomega.ContainElements("flag", "flag_set_by", "mode"))
})
