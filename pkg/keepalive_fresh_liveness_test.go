// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"context"
	"testing"

	"github.com/bborbe/claude-supervisor/pkg/sessionidentity"
)

const freshTestSessionID = "f76d94b3-4c45-49d9-9fd8-1737d03d8608"

// snapshotSaysAbsentAndLiveSaysLive builds the exact pin the goal manager asked
// for: the per-tick snapshot reads the session ABSENT (the candidate-selection
// word), while the fresh check immediately before the act reads it LIVE.
func snapshotSaysAbsentAndLiveSaysLive(t *testing.T) (SessionLivenessProbe, SessionLivenessProbe) {
	t.Helper()
	ctx := context.Background()
	dead := false
	alive := true
	snapshotSources := OracleProbeSources{
		Registry: fakeIdentityRegistry{ok: true, entries: map[string]sessionidentity.Entry{
			freshTestSessionID: {Alive: &dead},
		}},
		Heartbeats: &countingHeartbeatReader{rows: []HeartbeatRow{}},
		PS:         &countingPsReader{table: PsTable{}},
	}
	liveSources := OracleProbeSources{
		Registry: fakeIdentityRegistry{ok: true, entries: map[string]sessionidentity.Entry{
			freshTestSessionID: {Alive: &alive},
		}},
		Heartbeats: &countingHeartbeatReader{rows: []HeartbeatRow{
			{SessionID: freshTestSessionID, Live: true, Source: "mcp-timer"},
		}},
		PS: &countingPsReader{table: PsTable{}},
	}
	snapshotProbe := NewInProcessSnapshotSessionLivenessProbe(SnapshotOracleProbes(ctx, snapshotSources))
	liveProbe := NewInProcessSessionLivenessProbe(liveSources)
	if got, _ := snapshotProbe(ctx, freshTestSessionID); got != SessionVerdictAbsent {
		t.Fatalf("snapshot probe = %q, want %q", got, SessionVerdictAbsent)
	}
	if got, _ := liveProbe(ctx, freshTestSessionID); got != SessionVerdictLive {
		t.Fatalf("live probe = %q, want %q", got, SessionVerdictLive)
	}
	return snapshotProbe, liveProbe
}

// ⚠️ The snapshot says ABSENT, the fresh check says LIVE → NO act. Resuming onto
// a session that became live after the snapshot was taken starts a second writer.
func TestDecisionParkedWorkerFreshLiveWithholdsAct(t *testing.T) {
	ctx := context.Background()
	snapshotProbe, liveProbe := snapshotSaysAbsentAndLiveSaysLive(t)
	acts := 0
	procedure := &DecisionParkedWorkerProcedure{
		Decide: func(context.Context) (LapsedManagerDecision, error) {
			// Decide ran the snapshot probe: it says ABSENT, so the row is a candidate.
			if verdict, _ := snapshotProbe(ctx, freshTestSessionID); verdict != SessionVerdictAbsent {
				t.Errorf("snapshot probe = %q, want %q", verdict, SessionVerdictAbsent)
			}
			return LapsedManagerDecision{
				Verdict:   "resume",
				SessionID: freshTestSessionID,
				Name:      "Some Task",
				Vault:     "private-personal",
				VaultPath: "/vault",
			}, nil
		},
		Act: func(context.Context, string, LapsedManagerDecision) error {
			acts++
			return nil
		},
		Fresh: liveProbe,
	}

	effect, err := procedure.Run(ctx)

	if err != nil {
		t.Fatalf("Run errored: %v", err)
	}
	if acts != 0 {
		t.Fatalf("act calls = %d, want 0 (fresh LIVE must withhold the act)", acts)
	}
	if effect.Result != KeepaliveResultKept || effect.SessionID != freshTestSessionID || effect.Reason != "fresh-live" {
		t.Fatalf("effect = %+v, want kept reason=fresh-live for %s", effect, freshTestSessionID)
	}
}

func TestDeadWorkerFreshLiveWithholdsAct(t *testing.T) {
	ctx := context.Background()
	_, liveProbe := snapshotSaysAbsentAndLiveSaysLive(t)
	acts := 0
	claims := 0
	procedure := &DeadWorkerProcedure{
		Decisions: func(context.Context) ([]DeadWorkerDecision, error) {
			return []DeadWorkerDecision{{
				Vault:     "private-personal",
				VaultPath: "/vault",
				Task:      "Some Task",
				SessionID: freshTestSessionID,
				Verdict:   "resume",
			}}, nil
		},
		Claim: func(context.Context, string, string, string, string) (bool, error) {
			claims++
			return true, nil
		},
		Act: func(context.Context, string, LapsedManagerDecision) error {
			acts++
			return nil
		},
		Fresh: liveProbe,
	}

	effect, err := procedure.Run(ctx)

	if err != nil {
		t.Fatalf("Run errored: %v", err)
	}
	if acts != 0 {
		t.Fatalf("act calls = %d, want 0 (fresh LIVE must withhold the act)", acts)
	}
	if claims != 0 {
		t.Fatalf("claim calls = %d, want 0 (a withheld act must not spend the claim)", claims)
	}
	if effect.Result != KeepaliveResultKept || effect.SessionID != freshTestSessionID || effect.Reason != "fresh-live" {
		t.Fatalf("effect = %+v, want kept reason=fresh-live for %s", effect, freshTestSessionID)
	}
}

func TestLapsedManagerFreshLiveWithholdsResume(t *testing.T) {
	ctx := context.Background()
	_, liveProbe := snapshotSaysAbsentAndLiveSaysLive(t)
	acts := 0
	claims := 0
	procedure := &LapsedManagerProcedure{
		Decide: func(context.Context) (LapsedManagerDecision, error) {
			return LapsedManagerDecision{
				Verdict:   "resume",
				SessionID: freshTestSessionID,
				Name:      "Some Topic",
				Vault:     "private-personal",
				VaultPath: "/vault",
				Branch:    "topic",
			}, nil
		},
		Claim: func(context.Context, string, string, string, string) (bool, error) {
			claims++
			return true, nil
		},
		Act: func(context.Context, string, LapsedManagerDecision) error {
			acts++
			return nil
		},
		Fresh: liveProbe,
	}

	effect, err := procedure.Run(ctx)

	if err != nil {
		t.Fatalf("Run errored: %v", err)
	}
	if acts != 0 {
		t.Fatalf("act calls = %d, want 0 (fresh LIVE must withhold the resume)", acts)
	}
	if claims != 0 {
		t.Fatalf("claim calls = %d, want 0 (a withheld act must not spend the claim)", claims)
	}
	if effect.Result != KeepaliveResultKept || effect.SessionID != freshTestSessionID || effect.Reason != "fresh-live" {
		t.Fatalf("effect = %+v, want kept reason=fresh-live for %s", effect, freshTestSessionID)
	}
}

// A fresh UNKNOWN (or a probe error) withholds the act too — never folded into
// ABSENT.
func TestConfirmFreshLivenessUnknownWithholdsAct(t *testing.T) {
	ctx := context.Background()
	unknown := func(context.Context, string) (string, error) { return SessionVerdictUnknown, nil }
	ok, skip := confirmFreshLiveness(ctx, unknown, "s1", SessionVerdictAbsent)
	if ok || skip == nil {
		t.Fatalf("fresh UNKNOWN must withhold the act: ok=%v skip=%v", ok, skip)
	}
	if skip.Result != KeepaliveResultSkipped || skip.Reason != "fresh-unknown" {
		t.Fatalf("fresh UNKNOWN skip = %+v, want skipped reason=fresh-unknown", skip)
	}
	failing := func(context.Context, string) (string, error) { return "", context.DeadlineExceeded }
	ok, skip = confirmFreshLiveness(ctx, failing, "s1", SessionVerdictAbsent)
	if ok || skip == nil || skip.Reason != "fresh-unknown" {
		t.Fatalf("failed fresh probe must withhold the act as fresh-unknown: ok=%v skip=%+v", ok, skip)
	}
}

// A restart needs the session LIVE: a fresh ABSENT withholds the restart.
func TestConfirmFreshLivenessRestartNeedsLive(t *testing.T) {
	ctx := context.Background()
	absent := func(context.Context, string) (string, error) { return SessionVerdictAbsent, nil }
	ok, skip := confirmFreshLiveness(ctx, absent, "s1", SessionVerdictLive)
	if ok || skip == nil {
		t.Fatalf("fresh ABSENT must withhold a restart: ok=%v skip=%v", ok, skip)
	}
	if skip.Result != KeepaliveResultSkipped || skip.Reason != "fresh-absent" {
		t.Fatalf("fresh ABSENT skip = %+v, want skipped reason=fresh-absent", skip)
	}
	live := func(context.Context, string) (string, error) { return SessionVerdictLive, nil }
	if ok, _ := confirmFreshLiveness(ctx, live, "s1", SessionVerdictLive); !ok {
		t.Fatal("fresh LIVE must allow a restart")
	}
}

// A nil Fresh probe skips the re-check (tests and unwired callers); the wiring
// sets it on every acting procedure.
func TestConfirmFreshLivenessNilProbeSkipsCheck(t *testing.T) {
	if ok, skip := confirmFreshLiveness(context.Background(), nil, "s1", SessionVerdictAbsent); !ok || skip != nil {
		t.Fatalf("nil probe: ok=%v skip=%+v, want true/nil", ok, skip)
	}
}
