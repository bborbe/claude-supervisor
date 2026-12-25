// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package main

import (
	"context"
	"testing"
	"time"

	"github.com/bborbe/claude-supervisor/pkg"
	"github.com/bborbe/claude-supervisor/pkg/sessionidentity"
)

type fakeOraclePsTable struct{ table pkg.PsTable }

func (f fakeOraclePsTable) Table(context.Context) (pkg.PsTable, error) {
	return f.table, nil
}

type fakeOracleHeartbeatRows struct{ rows []pkg.HeartbeatRow }

func (f fakeOracleHeartbeatRows) Rows(context.Context) ([]pkg.HeartbeatRow, error) {
	return f.rows, nil
}

type fakeOracleRegistry struct {
	entries map[string]sessionidentity.Entry
}

func (f fakeOracleRegistry) Read() (map[string]sessionidentity.Entry, bool) {
	return f.entries, true
}

// The due-watch liveness check answers from the tick's oracle snapshot while it
// is fresh, so a session the oracle endpoint calls `unknown` (no heartbeat row)
// does not pay the full in-process gather (SnapshotOracleProbes) per due watch.
func TestInProcessParkEventLivenessAnswersFromFreshTickSnapshot(t *testing.T) {
	ctx := context.Background()
	liveSid := "f76d94b3-4c45-49d9-9fd8-1737d03d8608"
	deadSid := "0f8fad5b-d9cb-469f-a165-70867728950e"
	snapshot := pkg.SnapshotOracleProbes(ctx, pkg.OracleProbeSources{
		Registry: fakeOracleRegistry{entries: map[string]sessionidentity.Entry{}},
		Heartbeats: fakeOracleHeartbeatRows{rows: []pkg.HeartbeatRow{
			{SessionID: liveSid, Live: true, Source: "mcp-timer"},
			{SessionID: deadSid, Live: false, Source: "mcp-timer"},
		}},
		PS: fakeOraclePsTable{table: pkg.PsTable{}},
	})
	keepaliveOracleSnapshot.Set(snapshot)
	defer keepaliveOracleSnapshot.Set(nil)

	if got := inProcessParkEventLiveness(ctx, liveSid); got != "yes" {
		t.Fatalf("live session from snapshot = %q, want %q", got, "yes")
	}
	if got := inProcessParkEventLiveness(ctx, deadSid); got != "no" {
		t.Fatalf("dead session from snapshot = %q, want %q", got, "no")
	}
}

// GetFresh drops a snapshot older than maxAge, so the event-wake leg (which
// runs the due-park procedure between ticks) does not answer from the previous
// tick's snapshot.
func TestKeepaliveOracleSnapshotGetFreshHonoursAge(t *testing.T) {
	ctx := context.Background()
	snapshot := pkg.SnapshotOracleProbes(ctx, pkg.OracleProbeSources{
		Registry:   fakeOracleRegistry{entries: map[string]sessionidentity.Entry{}},
		Heartbeats: fakeOracleHeartbeatRows{rows: []pkg.HeartbeatRow{}},
		PS:         fakeOraclePsTable{table: pkg.PsTable{}},
	})
	keepaliveOracleSnapshot.Set(snapshot)
	defer keepaliveOracleSnapshot.Set(nil)

	if got := keepaliveOracleSnapshot.GetFresh(parkEventLivenessSnapshotMaxAge); got == nil {
		t.Fatal("fresh snapshot: GetFresh returned nil, want the snapshot")
	}
	keepaliveOracleSnapshot.mu.Lock()
	keepaliveOracleSnapshot.at = time.Now().Add(-2 * parkEventLivenessSnapshotMaxAge)
	keepaliveOracleSnapshot.mu.Unlock()
	if got := keepaliveOracleSnapshot.GetFresh(parkEventLivenessSnapshotMaxAge); got != nil {
		t.Fatal("stale snapshot: GetFresh returned a snapshot older than maxAge")
	}
}
