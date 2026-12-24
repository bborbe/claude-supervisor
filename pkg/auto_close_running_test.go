// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"context"
	"errors"
	"fmt"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

// recordingStopCloser answers CloseGuarded and CloseStopGuarded separately, so a
// test can tell which closer the tick chose for which reason.
type recordingStopCloser struct {
	recordingCloser
	stopCalls []string
}

func (r *recordingStopCloser) CloseStopGuarded(
	_ context.Context, kind, sessionID string,
) (string, string) {
	r.stopCalls = append(r.stopCalls, kind+":"+sessionID)
	return r.result, r.detail
}

var _ = ginkgo.Describe("ClosableRows: a row the page says should stop", func() {
	var ctx context.Context

	ginkgo.BeforeEach(func() { ctx = context.Background() })

	source := func(client VaultAPIClient, children ...Session) VaultAPIFlaggedRowsSource {
		return VaultAPIFlaggedRowsSource{
			Client:     client,
			Supervisor: nativeSupervisor{children: children},
			Registry:   &scriptedRegistry{},
		}
	}

	ginkgo.It("returns a live row carrying running: false", func() {
		client := fakeVaultAPI{all: map[string][]VaultAPIRow{"task": {
			{ID: "t1", Title: "Stopped", Status: "in_progress", Vault: "private-personal",
				SessionID: "s1", Running: false, RunningSet: true},
		}}}

		rows, err := source(client, Session{ID: "s1", State: StateIdle}).ClosableRows(ctx)

		gomega.Expect(err).To(gomega.BeNil())
		gomega.Expect(rows).To(gomega.HaveLen(1))
		gomega.Expect(rows[0].Reason).To(gomega.Equal("stopped"))
		gomega.Expect(rows[0].SessionID).To(gomega.Equal("s1"))
	})

	ginkgo.It("leaves a live row carrying running: true alone", func() {
		client := fakeVaultAPI{all: map[string][]VaultAPIRow{"task": {
			{ID: "t1", Title: "Running", Status: "in_progress", Vault: "private-personal",
				SessionID: "s1", Running: true, RunningSet: true},
		}}}

		rows, err := source(client, Session{ID: "s1", State: StateIdle}).ClosableRows(ctx)

		gomega.Expect(err).To(gomega.BeNil())
		gomega.Expect(rows).To(gomega.BeEmpty())
	})

	ginkgo.DescribeTable("a live flagged row carrying running: false",
		func(kind, setBy, status, deferDate, wantReason string) {
			client := fakeVaultAPI{all: map[string][]VaultAPIRow{kind: {
				{ID: "r1", Title: "Row", Status: status, Vault: "private-personal",
					SessionID: "s1", RunningSet: true, Flag: true, FlagSetBy: setBy, DeferDate: deferDate},
			}}}

			rows, err := source(client, Session{ID: "s1", State: StateIdle}).ClosableRows(ctx)

			gomega.Expect(err).To(gomega.BeNil())
			if wantReason == "" {
				gomega.Expect(rows).To(gomega.BeEmpty())
				return
			}
			gomega.Expect(rows).To(gomega.HaveLen(1))
			gomega.Expect(rows[0].Reason).To(gomega.Equal(wantReason))
		},
		ginkgo.Entry("operator-flagged task stays", "task", "operator", "in_progress", "", ""),
		ginkgo.Entry("operator-flagged goal stays", "goal", "operator", "in_progress", "", ""),
		ginkgo.Entry("legacy-flagged topic stays", "topic", "legacy", "in_progress", "", ""),
		ginkgo.Entry("agent-flagged task closes", "task", "agent", "in_progress", "", "stopped"),
		ginkgo.Entry("unrecorded flag closes", "task", "", "in_progress", "", "stopped"),
		ginkgo.Entry("hold beats the flag", "task", "operator", "hold", "", "hold"),
		ginkgo.Entry("defer beats the flag", "task", "operator", "in_progress", "2999-01-01", "deferred"),
	)

	ginkgo.DescribeTable("a live session on a finished row",
		func(status, otherKind, otherStatus string, want int) {
			all := map[string][]VaultAPIRow{"task": {
				{ID: "t1", Title: "Done", Status: status, Vault: "private-personal", SessionID: "s1"},
			}}
			if otherKind != "" {
				all[otherKind] = append(all[otherKind], VaultAPIRow{ID: "o1", Title: "Other",
					Status: otherStatus, Vault: "private-personal", SessionID: "s1", Running: true, RunningSet: true})
			}
			rows, err := source(fakeVaultAPI{all: all}, Session{ID: "s1", State: StateIdle}).ClosableRows(ctx)
			gomega.Expect(err).To(gomega.BeNil())
			gomega.Expect(rows).To(gomega.HaveLen(want))
			for _, row := range rows {
				gomega.Expect(row.Reason).To(gomega.Equal("finished"))
			}
		},
		ginkgo.Entry("completed", "completed", "", "", 1),
		ginkgo.Entry("aborted", "aborted", "", "", 1),
		ginkgo.Entry("not started again", "next", "", "", 0),
		ginkgo.Entry("the session also holds a live task", "completed", "task", "in_progress", 0),
		ginkgo.Entry("the session also holds a live goal", "completed", "goal", "in_progress", 0),
		ginkgo.Entry("its goal is finished too", "completed", "goal", "completed", 2),
	)

	ginkgo.It("leaves a live row with no running key alone", func() {
		client := fakeVaultAPI{all: map[string][]VaultAPIRow{"task": {
			{ID: "t1", Title: "Unset", Status: "in_progress", Vault: "private-personal",
				SessionID: "s1"},
		}}}

		rows, err := source(client, Session{ID: "s1", State: StateIdle}).ClosableRows(ctx)

		gomega.Expect(err).To(gomega.BeNil())
		gomega.Expect(rows).To(gomega.BeEmpty())
	})
})

var _ = ginkgo.Describe("the tick's auto-close uses the stop closer for a stopped row", func() {
	it := func(source FlaggedRowSource, autoClose AutoCloser, lines *[]string) *FlaggedTick {
		return &FlaggedTick{
			Source:    source,
			AutoClose: autoClose, StoppedRows: confirmedStop{},
			OwnVault: DaemonVault{Name: "private-personal"},
			Logf: func(format string, args ...any) {
				*lines = append(*lines, fmt.Sprintf(format, args...))
			},
		}
	}

	ginkgo.It("calls CloseStopGuarded for a running: false row and CloseGuarded for a held row", func() {
		ctx := context.Background()
		lines := []string(nil)
		closer := &recordingStopCloser{
			recordingCloser: recordingCloser{result: "closed", detail: "closed"},
		}
		source := closableSource{rows: []ClosableRow{
			{Kind: "task", Vault: "private-personal", Name: "Stopped", SessionID: "s1", Reason: "stopped"},
			{Kind: "task", Vault: "private-personal", Name: "Held", SessionID: "s2", Reason: "hold"},
		}}

		it(source, closer, &lines).closeHeldAndDeferred(ctx)

		gomega.Expect(closer.stopCalls).To(gomega.Equal([]string{"task:s1"}))
		gomega.Expect(closer.calls).To(gomega.Equal([]string{"task:s2"}))
		gomega.Expect(lines).To(gomega.HaveLen(2))
		gomega.Expect(lines[0]).To(gomega.ContainSubstring("reason=stopped"))
		gomega.Expect(lines[1]).To(gomega.ContainSubstring("reason=hold"))
	})

	ginkgo.DescribeTable("re-reads the page before closing a stopped row",
		func(fields map[string]string, readErr error, wantClosed bool, wantResult string) {
			lines := []string(nil)
			closer := &recordingStopCloser{
				recordingCloser: recordingCloser{result: "closed", detail: "closed"},
			}
			source := closableSource{rows: []ClosableRow{
				{Kind: "task", Vault: "private-personal", Name: "Stopped", SessionID: "s1", Reason: "stopped"},
			}}
			tick := it(source, closer, &lines)
			tick.StoppedRows = VaultCLIStoppedRowConfirmer{
				VaultCLI: &reconcileFakeVaultCLI{fields: fields, err: readErr},
			}

			tick.closeHeldAndDeferred(context.Background())

			gomega.Expect(len(closer.stopCalls) == 1).To(gomega.Equal(wantClosed))
			gomega.Expect(closer.calls).To(gomega.BeEmpty())
			gomega.Expect(lines).To(gomega.HaveLen(1))
			gomega.Expect(lines[0]).To(gomega.ContainSubstring("result=" + wantResult))
		},
		ginkgo.Entry("the page still says stopped",
			map[string]string{"status": "in_progress", "claude_session_id": "s1", "running": "false"},
			nil, true, "closed"),
		ginkgo.Entry("the operator flagged the row since the list read",
			map[string]string{"status": "in_progress", "claude_session_id": "s1", "running": "false", "flag": "true", "flag_set_by": "operator"},
			nil, false, "refused:page-changed"),
		ginkgo.Entry("the row was started since the list read",
			map[string]string{"status": "in_progress", "claude_session_id": "s1", "running": "true"},
			nil, false, "refused:page-changed"),
		ginkgo.Entry("another session owns the row now",
			map[string]string{"status": "in_progress", "claude_session_id": "s2", "running": "false"},
			nil, false, "refused:page-changed"),
		ginkgo.Entry("the page cannot be read",
			nil, errors.New("vault-cli failed"), false, "refused:page-unreadable"),
	)

	ginkgo.It("falls back to CloseGuarded when the closer implements only the plain interface", func() {
		ctx := context.Background()
		lines := []string(nil)
		closer := &recordingCloser{result: "closed", detail: "closed"}
		source := closableSource{rows: []ClosableRow{
			{Kind: "task", Vault: "private-personal", Name: "Stopped", SessionID: "s1", Reason: "stopped"},
		}}

		it(source, closer, &lines).closeHeldAndDeferred(ctx)

		gomega.Expect(closer.calls).To(gomega.Equal([]string{"task:s1"}))
	})
})

// confirmedStop answers that every page still asks its session to stop.
type confirmedStop struct{}

func (confirmedStop) ConfirmStopped(context.Context, ClosableRow) (bool, error) {
	return true, nil
}
