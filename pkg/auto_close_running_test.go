// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"context"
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
			AutoClose: autoClose,
			OwnVault:  DaemonVault{Name: "private-personal"},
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
