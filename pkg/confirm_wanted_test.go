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

// pageFieldRunner answers `vault-cli … get -- <name> <key>` from a field map.
type pageFieldRunner struct {
	fields map[string]string
	err    error
}

func (r pageFieldRunner) Run(_ context.Context, _ string, args ...string) ([]byte, error) {
	return []byte(r.fields[args[len(args)-1]]), r.err
}

var _ = ginkgo.Describe("the tick re-reads an admitted row's page before opening it", func() {
	// openStale opens a row the cached list still shows as flagged and unmarked.
	openStale := func(runner pageFieldRunner) ([]string, *FlaggedTickResult) {
		setter := &recordingRunningSetter{}
		tick := &FlaggedTick{
			Running:    setter,
			WantedRows: VaultCLIStoppedRowConfirmer{VaultCLI: runner},
		}
		row := FlaggedRow{Kind: "task", Vault: "v", Name: "Row", Flag: true, Provenance: ProvenanceOperator}
		result := &FlaggedTickResult{}
		rows, _ := tick.confirmWanted(context.Background(), []FlaggedRow{row}, []bool{false}, map[string]openableGate{}, result)
		names := make([]string, 0, len(rows))
		for _, kept := range rows {
			names = append(names, kept.Name)
		}
		return names, result
	}

	ginkgo.It("does not undo Unflag and stop", func() {
		names, result := openStale(pageFieldRunner{fields: map[string]string{
			"status": "in_progress", "running": "false",
		}})
		gomega.Expect(names).To(gomega.BeEmpty())
		gomega.Expect(result.Skipped).To(gomega.HaveLen(1))
		gomega.Expect(result.Skipped[0]).To(gomega.HaveSuffix(reasonPageChanged))
	})

	ginkgo.It("does not open a row put on hold since", func() {
		names, _ := openStale(pageFieldRunner{fields: map[string]string{
			"status": "hold", "flag": "true", "flag_set_by": "operator",
		}})
		gomega.Expect(names).To(gomega.BeEmpty())
	})

	ginkgo.It("opens a row the operator's flag still wants", func() {
		names, result := openStale(pageFieldRunner{fields: map[string]string{
			"status": "in_progress", "running": "false", "flag": "true", "flag_set_by": "operator",
		}})
		gomega.Expect(names).To(gomega.Equal([]string{"Row"}))
		gomega.Expect(result.Skipped).To(gomega.BeEmpty())
	})

	ginkgo.It("keeps the row when its page cannot be read", func() {
		names, _ := openStale(pageFieldRunner{err: stderrors.New("vault-cli failed")})
		gomega.Expect(names).To(gomega.Equal([]string{"Row"}))
	})

	ginkgo.It("opens nothing more once the tick is cancelled", func() {
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		tick := &FlaggedTick{WantedRows: VaultCLIStoppedRowConfirmer{
			VaultCLI: pageFieldRunner{err: context.Canceled},
		}}
		result := &FlaggedTickResult{}
		rows, retry := tick.confirmWanted(ctx,
			[]FlaggedRow{{Kind: "task", Vault: "v", Name: "A"}, {Kind: "task", Vault: "v", Name: "B"}},
			[]bool{false, true}, map[string]openableGate{}, result)
		gomega.Expect(rows).To(gomega.BeEmpty())
		gomega.Expect(retry).To(gomega.BeEmpty())
		gomega.Expect(result.Refused).To(gomega.HaveLen(2))
		gomega.Expect(result.Refused[1]).To(gomega.HaveSuffix(reasonBodyBudgetExpired))
	})

	ginkgo.It("accounts for every row when the tick is cancelled after a drop", func() {
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		tick := &FlaggedTick{WantedRows: cancellingConfirmer{cancel: cancel}}
		result := &FlaggedTickResult{}
		// One session on two pages: both rows share the session's key.
		rows, _ := tick.confirmWanted(ctx, []FlaggedRow{
			{Kind: "task", Vault: "v", Name: "A", SessionID: "s1"},
			{Kind: "goal", Vault: "v", Name: "B", SessionID: "s1"},
		}, []bool{false, false}, map[string]openableGate{}, result)
		gomega.Expect(rows).To(gomega.BeEmpty())
		gomega.Expect(result.Skipped).To(gomega.HaveLen(1))
		gomega.Expect(result.Refused).To(gomega.HaveLen(1))
	})

	ginkgo.It("reports a dropped row as waiting, not as running or openable", func() {
		row := rowWith("agent", SpawnModeHeadless, "Row")
		row.SessionID, row.Liveness, row.Flag, row.Provenance = "s1", "ABSENT", true, ProvenanceOperator
		opener := &rowCountingExecutor{}
		tick := newTick(staticSource{rows: []FlaggedRow{row}}, nil, &recordingCaps{})
		tick.Open, tick.AsyncOpen = opener, true

		// Control: without the re-read this very row is opened.
		tick.tickFromRows(context.Background(), []FlaggedRow{row})
		tick.asyncOpenWG.Wait()
		gomega.Expect(opener.rows).To(gomega.Equal(1))

		opener.rows = 0
		tick = newTick(staticSource{rows: []FlaggedRow{row}}, nil, &recordingCaps{})
		tick.Open, tick.AsyncOpen = opener, true
		tick.WantedRows = VaultCLIStoppedRowConfirmer{VaultCLI: pageFieldRunner{fields: map[string]string{
			"status": "in_progress", "running": "false",
		}}}
		result := tick.tickFromRows(context.Background(), []FlaggedRow{row})
		tick.asyncOpenWG.Wait()

		gomega.Expect(opener.rows).To(gomega.BeZero())
		gomega.Expect(result.RowStates).To(gomega.HaveLen(1))
		gomega.Expect(result.RowStates[0].State).To(gomega.Equal(RowStateWaiting))
		gomega.Expect(result.RowStates[0].Reason).To(gomega.Equal(reasonPageChanged))
	})

	ginkgo.It("refuses a stopped close without a confirmer", func() {
		closer := &recordingStopCloser{}
		tick := &FlaggedTick{AutoClose: closer}
		refusal, _ := tick.closeClosableRow(
			context.Background(), ClosableRow{Kind: "task", SessionID: "s1", Reason: "stopped"},
		)
		gomega.Expect(refusal).To(gomega.Equal(autoCloseRefusedPageUnreadable))
		gomega.Expect(closer.stopCalls).To(gomega.BeEmpty())
	})
})

// cancellingConfirmer drops the row it is asked about and ends the tick's budget.
type cancellingConfirmer struct{ cancel context.CancelFunc }

func (c cancellingConfirmer) ConfirmWanted(context.Context, FlaggedRow) (bool, error) {
	c.cancel()
	return false, nil
}

// rowCountingExecutor counts the rows it is asked to open.
type rowCountingExecutor struct {
	OpenExecutor
	rows int
}

func (c *rowCountingExecutor) OpenTick(_ context.Context, rows []OpenRow) []OpenVerdict {
	c.rows += len(rows)
	out := make([]OpenVerdict, len(rows))
	for i := range rows {
		out[i] = OpenVerdict{Branch: OpenBranchResume}
	}
	return out
}
