// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"context"
	"fmt"
	"os"
	"sync"
	"time"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

// fakeLedgerLookup serves one ledger row per session id to the heartbeat
// poster's role lookup.
type fakeLedgerLookup struct {
	rows map[string]LedgerRow
	err  error
}

func (f fakeLedgerLookup) Lookup(_ context.Context, sessionID string) (*LedgerRow, error) {
	if f.err != nil {
		return nil, f.err
	}
	row, ok := f.rows[sessionID]
	if !ok {
		return nil, nil
	}
	return &row, nil
}

// countingBinder mints tok-1, tok-2, … and counts its binds.
type countingBinder struct {
	mutex sync.Mutex
	calls int
}

func (b *countingBinder) bind(_ context.Context, _ string) (string, error) {
	b.mutex.Lock()
	defer b.mutex.Unlock()
	b.calls++
	return fmt.Sprintf("tok-%d", b.calls), nil
}

func (b *countingBinder) count() int {
	b.mutex.Lock()
	defer b.mutex.Unlock()
	return b.calls
}

var _ = ginkgo.Describe("HeartbeatPoster heartbeat-only records", func() {
	newPoster := func(
		registryDir string,
		heartbeats HeartbeatClient,
		writer SessionRecordWriter,
		binder TabRecordBinder,
		ledger LedgerLookup,
		opts ...HeartbeatPosterOption,
	) *heartbeatPoster {
		all := []HeartbeatPosterOption{WithHeartbeatRecords(writer, binder, ledger)}
		all = append(all, opts...)
		return NewHeartbeatPoster(
			NewSessionRegistry(registryDir), heartbeats, nil, time.Hour, all...,
		).(*heartbeatPoster)
	}

	ginkgo.It("writes one record for a heartbeat-only sdk-cli session", func() {
		registryDir := ginkgo.GinkgoT().TempDir()
		writeRegistryEntry(registryDir, registryFile{
			PID: os.Getpid(), SessionID: "hb-1", Status: "busy", Cwd: "/tmp",
			Entrypoint: "sdk-cli",
		})
		heartbeats := &recordingHeartbeatClient{seen: make(chan struct{}, 8)}
		writer := &recordingSessionRecordWriter{seen: make(chan struct{}, 8)}
		binder := &countingBinder{}
		poster := newPoster(registryDir, heartbeats, writer, binder.bind, nil)

		poster.round(context.Background())

		gomega.Expect(heartbeats.snapshot()).To(gomega.HaveLen(1))
		records := writer.snapshot()
		gomega.Expect(records).To(gomega.HaveLen(1))
		// The record carries what the heartbeat path knows: the activity of the
		// heartbeat row it posts, and the session type the entrypoint names.
		gomega.Expect(records[0].SessionID).To(gomega.Equal("hb-1"))
		gomega.Expect(records[0].SessionType).To(gomega.Equal("headless"))
		gomega.Expect(records[0].Activity).To(gomega.Equal(ObservedActivityIdle))
		gomega.Expect(records[0].Role).To(gomega.BeEmpty())
		gomega.Expect(writer.tokens).To(gomega.Equal([]string{"tok-1"}))
	})

	ginkgo.It("does not write a record for a cli tab, which the tab writer owns", func() {
		registryDir := ginkgo.GinkgoT().TempDir()
		writeRegistryEntry(registryDir, registryFile{
			PID: os.Getpid(), SessionID: "tab-1", Status: "idle", Cwd: "/tmp",
			Entrypoint: "cli",
		})
		heartbeats := &recordingHeartbeatClient{seen: make(chan struct{}, 8)}
		writer := &recordingSessionRecordWriter{seen: make(chan struct{}, 8)}
		binder := &countingBinder{}
		poster := newPoster(registryDir, heartbeats, writer, binder.bind, nil)

		poster.round(context.Background())

		gomega.Expect(heartbeats.snapshot()).To(gomega.HaveLen(1))
		gomega.Expect(writer.snapshot()).To(gomega.BeEmpty())
		gomega.Expect(binder.count()).To(gomega.Equal(0))
	})

	ginkgo.It("writes no record and no heartbeat for a headless child the daemon holds", func() {
		registryDir := ginkgo.GinkgoT().TempDir()
		writeRegistryEntry(registryDir, registryFile{
			PID: os.Getpid(), SessionID: "child-1", Status: "busy", Cwd: "/tmp",
			Entrypoint: "sdk-cli",
		})
		heartbeats := &recordingHeartbeatClient{seen: make(chan struct{}, 8)}
		writer := &recordingSessionRecordWriter{seen: make(chan struct{}, 8)}
		binder := &countingBinder{}
		poster := newPoster(
			registryDir, heartbeats, writer, binder.bind, nil,
			WithHeadlessLookup(headlessLookup{"child-1": true}),
		)

		poster.round(context.Background())

		gomega.Expect(heartbeats.snapshot()).To(gomega.BeEmpty())
		gomega.Expect(writer.snapshot()).To(gomega.BeEmpty())
	})

	ginkgo.It("carries the ledger role when the spawn ledger has a row", func() {
		registryDir := ginkgo.GinkgoT().TempDir()
		writeRegistryEntry(registryDir, registryFile{
			PID: os.Getpid(), SessionID: "hb-manager", Status: "busy", Cwd: "/tmp",
			Entrypoint: "sdk-cli",
		})
		heartbeats := &recordingHeartbeatClient{seen: make(chan struct{}, 8)}
		writer := &recordingSessionRecordWriter{seen: make(chan struct{}, 8)}
		binder := &countingBinder{}
		poster := newPoster(
			registryDir, heartbeats, writer, binder.bind,
			fakeLedgerLookup{rows: map[string]LedgerRow{
				"hb-manager": {SessionID: "hb-manager", Role: "manager"},
			}},
		)

		poster.round(context.Background())

		records := writer.snapshot()
		gomega.Expect(records).To(gomega.HaveLen(1))
		gomega.Expect(records[0].Role).To(gomega.Equal("manager"))
	})

	ginkgo.It("re-binds the token on a 403 refusal and posts again with the new one", func() {
		registryDir := ginkgo.GinkgoT().TempDir()
		writeRegistryEntry(registryDir, registryFile{
			PID: os.Getpid(), SessionID: "hb-refused", Status: "busy", Cwd: "/tmp",
			Entrypoint: "sdk-cli",
		})
		heartbeats := &recordingHeartbeatClient{seen: make(chan struct{}, 8)}
		writer := &refusingRecordWriter{refused: "tok-1", seen: make(chan struct{}, 8)}
		binder := &countingBinder{}
		poster := newPoster(registryDir, heartbeats, writer, binder.bind, nil)

		poster.round(context.Background())

		posts := writer.snapshot()
		gomega.Expect(posts).To(gomega.HaveLen(1))
		gomega.Expect(posts[0].token).To(gomega.Equal("tok-2"))
		gomega.Expect(posts[0].record.SessionID).To(gomega.Equal("hb-refused"))
		gomega.Expect(binder.count()).To(gomega.Equal(2))
	})

	ginkgo.It("prunes the cached state of a session it no longer records", func() {
		poster := &heartbeatPoster{
			recordStates: map[string]*heartbeatRecordState{
				"active": {token: "tok-a", roleResolved: true, role: "agent"},
				"gone":   {token: "tok-b"},
			},
		}

		poster.pruneHeartbeatRecords(map[string]bool{"active": true})

		gomega.Expect(poster.recordStates).To(gomega.HaveKey("active"))
		gomega.Expect(poster.recordStates).NotTo(gomega.HaveKey("gone"))
	})
})
