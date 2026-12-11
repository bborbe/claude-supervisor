// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"context"

	libtime "github.com/bborbe/time"

	"github.com/bborbe/claude-supervisor/pkg/managerliveness"
)

// NewLiveWorkerLister adapts the Go live-workers join to the interface the
// manager-liveness runner takes. It replaced the Python exec that used to count
// these through close-worker.py.
//
// It lives here, not in `managerliveness`, because of the import direction: `pkg`
// imports `managerliveness`, never the reverse, so the join (which needs this
// package's ledger and verdicts) cannot be named there.
//
// The join returns an error and the interface returns a `known` flag. An error
// becomes `known=false` — "could not count", never "none live" — because the
// caller must not refuse a stand-down on a read it could not take, and must not
// read a failed probe as an empty fleet.
func NewLiveWorkerLister(
	ledger LedgerReader,
	verdicts func(ctx context.Context) ([]LivenessVerdict, error),
) managerliveness.LiveWorkerLister {
	return &liveWorkerLister{read: NewLiveSpawnedWorkers(ledger, verdicts)}
}

// liveWorkerLister is the adapter. It holds the join's function rather than its
// dependencies so a test can drive it without a store.
type liveWorkerLister struct {
	read func(ctx context.Context, managerID string) ([]string, error)
}

// NewEnvLiveWorkerLister builds the lister from the process environment, for a
// caller that has no ledger or verdicts source in scope.
//
// The ledger and the heartbeat store are both served by attention-controller, so
// one base URL serves both. The verdicts are registry ∪ heartbeat — the same join
// `live_session_ids` makes; the child table is NOT part of it, so an empty source
// is faithful rather than a shortcut.
func NewEnvLiveWorkerLister() managerliveness.LiveWorkerLister {
	storeBase := SpawnLedgerEndpointBase("")
	heartbeats := NewHeartbeatClient(storeBase, nil)
	ledger := NewLedgerClient(storeBase, nil, libtime.NewCurrentDateTime())
	verdicts := NewKeepaliveVerdicts(
		NewSessionRegistry(""),
		func(context.Context) ([]Session, error) { return nil, nil },
		heartbeats.Rows,
	)
	return NewLiveWorkerLister(ledger, verdicts)
}

// LiveWorkers is `read_live_spawned_workers()` behind the runner's interface.
func (l *liveWorkerLister) LiveWorkers(
	ctx context.Context,
	managerSessionID string,
) ([]string, bool) {
	workers, err := l.read(ctx, managerSessionID)
	if err != nil {
		return nil, false
	}
	return workers, true
}
