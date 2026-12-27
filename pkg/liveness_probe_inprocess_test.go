// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"context"
	"errors"
	"reflect"
	"testing"
	"time"

	"github.com/bborbe/claude-supervisor/pkg/sessionidentity"
)

// fakeIdentityRegistry answers the identity-registry read the probes use: the
// whole record set (three-state liveness, names, former names) plus readability.
type fakeIdentityRegistry struct {
	entries map[string]sessionidentity.Entry
	ok      bool
}

func (f fakeIdentityRegistry) Read() (map[string]sessionidentity.Entry, bool) {
	return f.entries, f.ok
}

// fakeHeartbeatReader answers the list route and the per-id route, counting the
// per-id reads so a spec can assert the second look runs only on a list miss.
type fakeHeartbeatReader struct {
	rows     []HeartbeatRow
	row      HeartbeatRow
	found    bool
	rowErr   error
	rowCalls int
}

func (f *fakeHeartbeatReader) Rows(context.Context) ([]HeartbeatRow, error) {
	return f.rows, nil
}

func (f *fakeHeartbeatReader) Row(_ context.Context, _ string) (HeartbeatRow, bool, error) {
	f.rowCalls++
	return f.row, f.found, f.rowErr
}

// A live process holds an id the heartbeat list has no row for: the per-id route
// answers 404, and the holder scan must licence LIVE rather than the oracle
// falling to its default UNKNOWN ("the per-id route did not answer").
// Regression for the readings leg recording live workers UNKNOWN.
func TestInProcessSessionLivenessProbeLiveHolderWithNoListRow(t *testing.T) {
	ctx := context.Background()
	sid := "f76d94b3-4c45-49d9-9fd8-1737d03d8608"
	heartbeats := &fakeHeartbeatReader{rows: []HeartbeatRow{}, found: false}
	probe := NewInProcessSessionLivenessProbe(OracleProbeSources{
		Registry:   fakeIdentityRegistry{ok: true, entries: map[string]sessionidentity.Entry{}},
		Heartbeats: heartbeats,
		PS:         fakePsReader{table: PsTable{{"17105", "claude --resume " + sid}}},
	})
	got, err := probe(ctx, sid)
	if err != nil {
		t.Fatalf("probe errored: %v", err)
	}
	if got != SessionVerdictLive {
		t.Fatalf("probe-live id with no heartbeat row: verdict = %q, want %q", got, SessionVerdictLive)
	}
	if heartbeats.rowCalls != 1 {
		t.Fatalf("per-id route calls = %d, want 1", heartbeats.rowCalls)
	}
}

// A live process holding the id outranks an unreadable registry record: the
// Python fallback checks the holder first, so the Go port must too.
func TestInProcessSessionLivenessProbeHolderOutranksUnreadableRegistry(t *testing.T) {
	ctx := context.Background()
	sid := "f76d94b3-4c45-49d9-9fd8-1737d03d8608"
	probe := NewInProcessSessionLivenessProbe(OracleProbeSources{
		Registry:   fakeIdentityRegistry{ok: false},
		Heartbeats: &fakeHeartbeatReader{rows: []HeartbeatRow{}, found: false},
		PS:         fakePsReader{table: PsTable{{"17105", "claude --resume " + sid}}},
	})
	got, err := probe(ctx, sid)
	if err != nil {
		t.Fatalf("probe errored: %v", err)
	}
	if got != SessionVerdictLive {
		t.Fatalf("holder with unreadable registry: verdict = %q, want %q", got, SessionVerdictLive)
	}
}

// A list row already answers the question: the per-id route must not be called.
func TestInProcessSessionLivenessProbeSkipsPerIDWhenListMatches(t *testing.T) {
	ctx := context.Background()
	sid := "f76d94b3-4c45-49d9-9fd8-1737d03d8608"
	heartbeats := &fakeHeartbeatReader{rows: []HeartbeatRow{
		{SessionID: sid, Live: true, Source: "mcp-timer"},
	}}
	probe := NewInProcessSessionLivenessProbe(OracleProbeSources{
		Registry:   fakeIdentityRegistry{ok: true, entries: map[string]sessionidentity.Entry{}},
		Heartbeats: heartbeats,
		PS:         fakePsReader{table: PsTable{}},
	})
	got, _ := probe(ctx, sid)
	if got != SessionVerdictLive {
		t.Fatalf("list-row live verdict = %q, want %q", got, SessionVerdictLive)
	}
	if heartbeats.rowCalls != 0 {
		t.Fatalf("per-id route calls = %d, want 0", heartbeats.rowCalls)
	}
}

// fakeTranscriptSnapshot answers transcript idle durations from a fixed map; a
// missing id has no transcript (nil), the same as the real snapshot.
type fakeTranscriptSnapshot map[string]time.Duration

func (f fakeTranscriptSnapshot) Idle(sid string) *time.Duration {
	idle, ok := f[sid]
	if !ok {
		return nil
	}
	return &idle
}

// fakeTranscriptSource serves one fakeTranscriptSnapshot.
type fakeTranscriptSource struct{ idle fakeTranscriptSnapshot }

func (f fakeTranscriptSource) Snapshot(context.Context) OracleTranscriptSnapshot {
	return f.idle
}

// A finished task's session skips the per-id confirmation GET on a heartbeat-list
// miss, and the verdict matches what the per-id 404 would have produced: ABSENT
// when the registry, holder scan and transcript licence it.
func TestInProcessFinishedSessionLivenessProbeSkipsPerIDAndMatchesNormalVerdict(t *testing.T) {
	ctx := context.Background()
	sid := "f76d94b3-4c45-49d9-9fd8-1737d03d8608"
	sources := func(heartbeats *fakeHeartbeatReader) OracleProbeSources {
		return OracleProbeSources{
			Registry:   fakeIdentityRegistry{ok: true, entries: map[string]sessionidentity.Entry{}},
			Heartbeats: heartbeats,
			PS:         fakePsReader{table: PsTable{}},
			Transcript: fakeTranscriptSource{idle: fakeTranscriptSnapshot{
				sid: 2 * time.Hour,
			}},
		}
	}

	finishedHeartbeats := &fakeHeartbeatReader{rows: []HeartbeatRow{}, found: false}
	finished, err := NewInProcessFinishedSessionLivenessProbe(sources(finishedHeartbeats))(ctx, sid)
	if err != nil {
		t.Fatalf("finished probe errored: %v", err)
	}
	if finished != SessionVerdictAbsent {
		t.Fatalf("finished probe verdict = %q, want %q", finished, SessionVerdictAbsent)
	}
	if finishedHeartbeats.rowCalls != 0 {
		t.Fatalf("finished probe per-id calls = %d, want 0", finishedHeartbeats.rowCalls)
	}

	// The same session read by the open-row probe still confirms per id and gives
	// the identical verdict.
	openHeartbeats := &fakeHeartbeatReader{rows: []HeartbeatRow{}, found: false}
	open, err := NewInProcessSessionLivenessProbe(sources(openHeartbeats))(ctx, sid)
	if err != nil {
		t.Fatalf("open probe errored: %v", err)
	}
	if open != finished {
		t.Fatalf("open verdict = %q, finished verdict = %q, want identical", open, finished)
	}
	if openHeartbeats.rowCalls != 1 {
		t.Fatalf("open probe per-id calls = %d, want 1", openHeartbeats.rowCalls)
	}
}

// The finished-row probe still answers LIVE for a live process holding the id,
// with no per-id GET — and never manufactures ABSENT when nothing licenses it.
func TestInProcessFinishedSessionLivenessProbeNeverManufacturesAbsentWithoutLicence(t *testing.T) {
	ctx := context.Background()
	sid := "f76d94b3-4c45-49d9-9fd8-1737d03d8608"

	// No transcript resolves: absentLicensed's startup shape must stay UNKNOWN.
	heartbeats := &fakeHeartbeatReader{rows: []HeartbeatRow{}, found: false}
	got, _ := NewInProcessFinishedSessionLivenessProbe(OracleProbeSources{
		Registry:   fakeIdentityRegistry{ok: true, entries: map[string]sessionidentity.Entry{}},
		Heartbeats: heartbeats,
		PS:         fakePsReader{table: PsTable{}},
	})(ctx, sid)
	if got != SessionVerdictUnknown {
		t.Fatalf("finished probe with no transcript = %q, want %q", got, SessionVerdictUnknown)
	}
	if heartbeats.rowCalls != 0 {
		t.Fatalf("finished probe per-id calls = %d, want 0", heartbeats.rowCalls)
	}

	// A live holder outranks the list miss: LIVE, still with no per-id GET.
	heartbeats = &fakeHeartbeatReader{rows: []HeartbeatRow{}, found: false}
	got, _ = NewInProcessFinishedSessionLivenessProbe(OracleProbeSources{
		Registry:   fakeIdentityRegistry{ok: true, entries: map[string]sessionidentity.Entry{}},
		Heartbeats: heartbeats,
		PS:         fakePsReader{table: PsTable{{"17105", "claude --resume " + sid}}},
	})(ctx, sid)
	if got != SessionVerdictLive {
		t.Fatalf("finished probe with live holder = %q, want %q", got, SessionVerdictLive)
	}
	if heartbeats.rowCalls != 0 {
		t.Fatalf("finished probe per-id calls = %d, want 0", heartbeats.rowCalls)
	}

	// A registry entry still held non-dead keeps the verdict UNKNOWN, never ABSENT.
	alive := true
	heartbeats = &fakeHeartbeatReader{rows: []HeartbeatRow{}, found: false}
	got, _ = NewInProcessFinishedSessionLivenessProbe(OracleProbeSources{
		Registry: fakeIdentityRegistry{ok: true, entries: map[string]sessionidentity.Entry{
			sid: {Alive: &alive},
		}},
		Heartbeats: heartbeats,
		PS:         fakePsReader{table: PsTable{}},
	})(ctx, sid)
	if got != SessionVerdictUnknown {
		t.Fatalf("finished probe with non-dead registry entry = %q, want %q", got, SessionVerdictUnknown)
	}
	if heartbeats.rowCalls != 0 {
		t.Fatalf("finished probe per-id calls = %d, want 0", heartbeats.rowCalls)
	}
}

func TestInProcessLivenessWordByStateCoversEveryState(t *testing.T) {
	for _, state := range AllLivenessStates {
		if word := livenessWordByState[state]; word == "" {
			t.Fatalf("state %q has no SessionVerdict word", state)
		}
	}
}

func TestInProcessSessionLivenessProbe(t *testing.T) {
	ctx := context.Background()
	alive := true

	live := NewInProcessSessionLivenessProbe(OracleProbeSources{
		Registry: fakeIdentityRegistry{ok: true, entries: map[string]sessionidentity.Entry{
			"3e8680ff-28b7-4a5d-a26c-58a0badfe598": {Alive: &alive},
		}},
		PS: fakePsReader{table: PsTable{}},
	})
	if got, _ := live(ctx, "3e8680ff-28b7-4a5d-a26c-58a0badfe598"); got != SessionVerdictLive {
		t.Fatalf("live registry entry: verdict = %q, want %q", got, SessionVerdictLive)
	}

	unreadable := NewInProcessSessionLivenessProbe(OracleProbeSources{
		Registry: fakeIdentityRegistry{ok: false},
		PS:       fakePsReader{table: PsTable{}},
	})
	if got, _ := unreadable(ctx, "3e8680ff-28b7-4a5d-a26c-58a0badfe598"); got != SessionVerdictUnknown {
		t.Fatalf("unreadable registry: verdict = %q, want %q", got, SessionVerdictUnknown)
	}

	// An empty registry with no heartbeat store and no process table must never
	// answer ABSENT: ABSENT is the one verdict that authorises a resume, and a
	// measurement that did not run cannot license it.
	bare := NewInProcessSessionLivenessProbe(OracleProbeSources{
		Registry: fakeIdentityRegistry{ok: true},
		PS:       fakePsReader{table: PsTable{}},
	})
	if got, _ := bare(ctx, "0f8fad5b-d9cb-469f-a165-70867728950e"); got != SessionVerdictUnknown {
		t.Fatalf("bare sources: verdict = %q, want %q (never ABSENT)", got, SessionVerdictUnknown)
	}

	if got, _ := NewInProcessSessionLivenessProbe(OracleProbeSources{})(ctx, "s"); got != SessionVerdictUnknown {
		t.Fatalf("nil registry: verdict = %q, want %q", got, SessionVerdictUnknown)
	}
}

func TestInProcessLiveSessionNamesProbe(t *testing.T) {
	ctx := context.Background()
	alive, dead := true, false

	names, readable, err := NewInProcessLiveSessionNamesProbe(fakeIdentityRegistry{
		ok: true,
		entries: map[string]sessionidentity.Entry{
			"a": {Name: "worker-a", Alive: &alive},
			"b": {Name: "worker-b", Alive: &alive, FormerNames: []string{"worker-old"}},
			"c": {Name: "worker-c", Alive: &dead},
			// "cannot tell" is NOT death: the session's names must still count.
			"d": {Name: "worker-unproven"},
			"e": {Name: " "},
		},
	})(ctx)
	if err != nil || !readable {
		t.Fatalf("readable roster: readable = %v, err = %v", readable, err)
	}
	// A live session's FORMER name must be included: a manager renamed while live
	// still answers to its spawn name, and dropping it reopens the duplicate path.
	want := []string{"worker-a", "worker-b", "worker-old", "worker-unproven"}
	if len(names) != len(want) {
		t.Fatalf("names = %v, want %v", names, want)
	}
	seen := map[string]bool{}
	for _, n := range names {
		seen[n] = true
	}
	for _, w := range want {
		if !seen[w] {
			t.Fatalf("names = %v, missing %q", names, w)
		}
	}
	if seen["worker-c"] {
		t.Fatalf("names = %v, included a proven-dead session", names)
	}

	if _, readable, _ := NewInProcessLiveSessionNamesProbe(fakeIdentityRegistry{ok: false})(ctx); readable {
		t.Fatal("unreadable registry must answer readable=false, never an empty roster")
	}
}

// countingIdentityRegistry counts the registry reads so a spec can assert a
// snapshot reads it once for many sessions.
type countingIdentityRegistry struct {
	calls int
	inner SessionIdentityReader
}

func (c *countingIdentityRegistry) Read() (map[string]sessionidentity.Entry, bool) {
	c.calls++
	return c.inner.Read()
}

// countingPsReader counts the process-table reads.
type countingPsReader struct {
	calls int
	table PsTable
	err   error
}

func (c *countingPsReader) Table(context.Context) (PsTable, error) {
	c.calls++
	return c.table, c.err
}

// countingTranscriptSource counts the transcript-tree snapshots.
type countingTranscriptSource struct {
	calls int
}

func (c *countingTranscriptSource) Snapshot(context.Context) OracleTranscriptSnapshot {
	c.calls++
	return countingTranscriptSnapshot{}
}

type countingTranscriptSnapshot struct{}

func (countingTranscriptSnapshot) Idle(string) *time.Duration { return nil }

// countingHeartbeatReader counts the heartbeat-list reads and can fail.
type countingHeartbeatReader struct {
	rowsCalls int
	rows      []HeartbeatRow
	rowsErr   error
}

func (c *countingHeartbeatReader) Rows(context.Context) ([]HeartbeatRow, error) {
	c.rowsCalls++
	return c.rows, c.rowsErr
}

func (c *countingHeartbeatReader) Row(context.Context, string) (HeartbeatRow, bool, error) {
	return HeartbeatRow{}, false, nil
}

// One snapshot per tick: many session verdicts read the identity registry, the
// process table, the transcript tree and the heartbeat list ONCE, not per
// session — the per-session re-reads were the KeepaliveJob CPU root.
func TestSnapshotOracleProbesReadsSourcesOnceForManySessions(t *testing.T) {
	ctx := context.Background()
	sid1 := "f76d94b3-4c45-49d9-9fd8-1737d03d8608"
	sid2 := "0f8fad5b-d9cb-469f-a165-70867728950e"
	sid3 := "3e8680ff-28b7-4a5d-a26c-58a0badfe598"
	registry := &countingIdentityRegistry{
		inner: fakeIdentityRegistry{ok: true, entries: map[string]sessionidentity.Entry{}},
	}
	ps := &countingPsReader{table: PsTable{{"17105", "claude --resume " + sid1}}}
	transcript := &countingTranscriptSource{}
	heartbeats := &countingHeartbeatReader{rows: []HeartbeatRow{
		{SessionID: sid1, Live: true, Source: "mcp-timer"},
	}}
	snapshot := SnapshotOracleProbes(ctx, OracleProbeSources{
		Registry:   registry,
		Heartbeats: heartbeats,
		PS:         ps,
		Transcript: transcript,
	})
	for _, sid := range []string{sid1, sid2, sid3} {
		_ = snapshot.Verdict(ctx, sid)
	}
	if registry.calls != 1 || ps.calls != 1 || transcript.calls != 1 || heartbeats.rowsCalls != 1 {
		t.Fatalf(
			"snapshot reads: registry=%d ps=%d transcript=%d heartbeats=%d, want 1 each",
			registry.calls, ps.calls, transcript.calls, heartbeats.rowsCalls,
		)
	}
	probe := NewInProcessSnapshotSessionLivenessProbe(snapshot)
	if got, _ := probe(ctx, sid1); got != SessionVerdictLive {
		t.Fatalf("snapshot verdict for live holder = %q, want %q", got, SessionVerdictLive)
	}
}

// ⚠️ A failed snapshot read must stay UNKNOWN, never ABSENT: ABSENT is the one
// verdict that authorises a resume, and a read that did not run cannot license it.
func TestSnapshotOracleProbesFailedReadStaysUnknown(t *testing.T) {
	ctx := context.Background()
	sid := "f76d94b3-4c45-49d9-9fd8-1737d03d8608"
	snapshot := SnapshotOracleProbes(ctx, OracleProbeSources{
		Registry:   fakeIdentityRegistry{ok: false},
		Heartbeats: &countingHeartbeatReader{rowsErr: errors.New("heartbeat store down")},
		PS:         &countingPsReader{err: errors.New("ps failed")},
	})
	probe := NewInProcessSnapshotSessionLivenessProbe(snapshot)
	got, err := probe(ctx, sid)
	if err != nil {
		t.Fatalf("probe errored: %v", err)
	}
	if got != SessionVerdictUnknown {
		t.Fatalf("failed snapshot read: verdict = %q, want %q (never ABSENT)", got, SessionVerdictUnknown)
	}
	if got, _ := NewInProcessSnapshotSessionLivenessProbe(nil)(ctx, sid); got != SessionVerdictUnknown {
		t.Fatalf("nil snapshot: verdict = %q, want %q", got, SessionVerdictUnknown)
	}
}

// The snapshot's verdict for a session that is absent by the oracle's own
// measurement is ABSENT (not-live) — the candidate-selection word that an act
// then re-checks fresh before acting.
func TestSnapshotOracleProbesAnswersAbsentForDeadSession(t *testing.T) {
	ctx := context.Background()
	sid := "f76d94b3-4c45-49d9-9fd8-1737d03d8608"
	dead := false
	snapshot := SnapshotOracleProbes(ctx, OracleProbeSources{
		Registry: fakeIdentityRegistry{ok: true, entries: map[string]sessionidentity.Entry{
			sid: {Alive: &dead},
		}},
		Heartbeats: &countingHeartbeatReader{rows: []HeartbeatRow{}},
		PS:         &countingPsReader{table: PsTable{}},
	})
	probe := NewInProcessSnapshotSessionLivenessProbe(snapshot)
	if got, _ := probe(ctx, sid); got != SessionVerdictAbsent {
		t.Fatalf("dead session snapshot verdict = %q, want %q", got, SessionVerdictAbsent)
	}
}

func TestDefaultOwnershipProbesResolveInProcess(t *testing.T) {
	probe := DefaultOwnershipProbes().SessionVerdict
	if probe == nil {
		t.Fatal("DefaultOwnershipProbes().SessionVerdict is nil")
	}
	// A default probe must answer from the on-disk sources, never by exec'ing the
	// Python instrument; an error here would mean the in-process path is not wired.
	if _, err := probe(context.Background(), "3e8680ff-28b7-4a5d-a26c-58a0badfe598"); err != nil {
		t.Fatalf("default probe errored: %v", err)
	}
}

func TestDefaultOwnershipProbesShared(t *testing.T) {
	first := DefaultOwnershipProbes()
	second := DefaultOwnershipProbes()
	if reflect.ValueOf(first.SessionVerdict).Pointer() != reflect.ValueOf(second.SessionVerdict).Pointer() {
		t.Fatal("DefaultOwnershipProbes rebuilt SessionVerdict — the probe caches would be discarded per call")
	}
	if reflect.ValueOf(first.LoopState).Pointer() != reflect.ValueOf(second.LoopState).Pointer() {
		t.Fatal("DefaultOwnershipProbes rebuilt LoopState — the manager-liveness caches would be discarded per call")
	}
}

func TestResolveAttentionBase(t *testing.T) {
	// An empty override must resolve a NON-empty base: `NewHeartbeatClient("")`
	// refuses every read, which would make ABSENT unreachable.
	if got := resolveAttentionBase(""); got == "" {
		t.Fatal("empty override resolved an empty base — the heartbeat source would be unreadable")
	}
	if got := resolveAttentionBase("http://example:1"); got != "http://example:1" {
		t.Fatalf("override = %q, want http://example:1", got)
	}
}

// fakeSessionRecordReader answers the session-record list route.
type fakeSessionRecordReader struct {
	rows []SessionRecordLiveness
	err  error
}

func (f fakeSessionRecordReader) Records(context.Context) ([]SessionRecordLiveness, error) {
	return f.rows, f.err
}

// The cli-session regression through the in-process oracle: a fresh-started
// interactive `cli` tab carries no session id on its command line (the holder
// scan finds nothing) and the heartbeat poster skips it (the tab record writer
// owns it), so its session record is the only live source.
func TestInProcessSessionLivenessProbeCliTabReadsLiveFromSessionRecord(t *testing.T) {
	ctx := context.Background()
	sid := "e8f9cb17-84c0-4592-b1b9-18ee3603083d"
	alive := true
	probe := NewInProcessSessionLivenessProbe(OracleProbeSources{
		Registry: fakeIdentityRegistry{ok: true, entries: map[string]sessionidentity.Entry{
			sid: {Alive: &alive, PID: 12199},
		}},
		Heartbeats: &fakeHeartbeatReader{rows: []HeartbeatRow{}, found: false},
		Records: fakeSessionRecordReader{rows: []SessionRecordLiveness{{
			SessionID: sid,
			Live:      true,
			Activity:  "busy",
		}}},
		PS: fakePsReader{table: PsTable{{"12199", "claude --settings {} --model x"}}},
	})
	got, err := probe(ctx, sid)
	if err != nil {
		t.Fatalf("probe errored: %v", err)
	}
	if got != SessionVerdictLive {
		t.Fatalf("cli tab with fresh session record: verdict = %q, want %q", got, SessionVerdictLive)
	}
}

// A fresh-started `cli` tab whose session record is stale (the session ended and
// its record aged out) must not read LIVE.
func TestInProcessSessionLivenessProbeCliTabStaleRecordIsNotLive(t *testing.T) {
	ctx := context.Background()
	sid := "918506dc-93d5-4579-b32b-3d92cdc9c41f"
	alive := true
	probe := NewInProcessSessionLivenessProbe(OracleProbeSources{
		Registry: fakeIdentityRegistry{ok: true, entries: map[string]sessionidentity.Entry{
			sid: {Alive: &alive, PID: 95593},
		}},
		Heartbeats: &fakeHeartbeatReader{rows: []HeartbeatRow{}, found: false},
		Records: fakeSessionRecordReader{rows: []SessionRecordLiveness{{
			SessionID: sid,
			Live:      false,
			Activity:  "unknown",
		}}},
		PS: fakePsReader{table: PsTable{{"95593", "claude --settings {} --model x"}}},
	})
	got, err := probe(ctx, sid)
	if err != nil {
		t.Fatalf("probe errored: %v", err)
	}
	if got == SessionVerdictLive {
		t.Fatalf("cli tab with stale session record: verdict = %q, want not %q", got, SessionVerdictLive)
	}
}
