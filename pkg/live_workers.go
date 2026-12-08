// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"context"
	"sort"

	"github.com/bborbe/errors"
)

// LiveSpawnedWorkers returns the live sessions whose spawn edge points at
// managerID — the workers a manager must not abandon, because their permission
// gates park with the session that spawned them.
//
// It is the join close-worker.py's `live-workers` guard makes: the spawn ledger's
// `spawner_session_id` edge against the live set. Pure, so the join is testable
// without a store; the result is sorted.
func LiveSpawnedWorkers(managerID string, rows []LedgerRow, verdicts []LivenessVerdict) []string {
	live := make(map[string]struct{}, len(verdicts))
	for _, verdict := range verdicts {
		if verdict.Liveness == LivenessLive {
			live[verdict.SessionID] = struct{}{}
		}
	}
	seen := map[string]struct{}{}
	workers := []string{}
	for _, row := range rows {
		if row.SpawnerSessionID != managerID || row.SessionID == managerID {
			continue
		}
		if _, ok := live[row.SessionID]; !ok {
			continue
		}
		if _, dup := seen[row.SessionID]; dup {
			continue
		}
		seen[row.SessionID] = struct{}{}
		workers = append(workers, row.SessionID)
	}
	sort.Strings(workers)
	return workers
}

// NewLiveSpawnedWorkers reads the spawn ledger and the liveness verdicts and
// returns a manager's live workers.
//
// An unreadable ledger or liveness read is an error, never an empty list: "none
// live" decided on no evidence would close a manager whose workers still need it.
func NewLiveSpawnedWorkers(
	ledger LedgerReader,
	verdicts func(ctx context.Context) ([]LivenessVerdict, error),
) func(ctx context.Context, managerID string) ([]string, error) {
	return func(ctx context.Context, managerID string) ([]string, error) {
		if ledger == nil || verdicts == nil {
			return nil, errors.New(ctx, "live workers need a ledger and a liveness source")
		}
		rows, err := ledger.Rows(ctx)
		if err != nil {
			return nil, errors.Wrap(ctx, err, "read spawn ledger failed")
		}
		if rows == nil {
			return nil, errors.New(ctx, "spawn ledger read returned no rows")
		}
		live, err := verdicts(ctx)
		if err != nil {
			return nil, errors.Wrap(ctx, err, "read liveness verdicts failed")
		}
		return LiveSpawnedWorkers(managerID, rows, live), nil
	}
}
