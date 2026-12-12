// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"context"
	"os"
	"strings"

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
	// `ATTENTION_STORE_URL` is honoured here because THIS is the caller that
	// resolves the environment override — SpawnLedgerEndpointBase refuses to read
	// it so the library stays testable. Without it a caller pointed at another
	// store read the default one and answered a different fleet's liveness.
	storeBase := SpawnLedgerEndpointBase(strings.TrimSpace(os.Getenv("ATTENTION_STORE_URL")))
	heartbeats := NewHeartbeatClient(storeBase, nil)
	ledger := NewLedgerClient(storeBase, nil, libtime.NewCurrentDateTime())
	verdicts := NewKeepaliveVerdicts(
		// The registry override is honoured for the same reason: a caller pointed
		// at a fabricated registry must not have its liveness join read the real
		// one, and under a test HOME the real one does not exist at all.
		NewSessionRegistry(strings.TrimSpace(os.Getenv("SUPERVISOR_SESSIONS_DIR"))),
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
