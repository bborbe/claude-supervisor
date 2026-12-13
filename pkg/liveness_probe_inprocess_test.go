// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"context"
	"testing"
)

// fakeProbeRegistry answers Live from a fixed slice, leaving every other method
// to the embedded nil interface — the probes under test call only Live.
type fakeProbeRegistry struct {
	SessionRegistry
	live []RegistryEntry
	err  error
}

func (f fakeProbeRegistry) Live(context.Context) ([]RegistryEntry, error) {
	return f.live, f.err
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

	live := NewInProcessSessionLivenessProbe(OracleProbeSources{
		Registry: fakeProbeRegistry{live: []RegistryEntry{{SessionID: "3e8680ff-28b7-4a5d-a26c-58a0badfe598"}}},
		PS:       fakePsReader{table: PsTable{}},
	})
	if got, _ := live(ctx, "3e8680ff-28b7-4a5d-a26c-58a0badfe598"); got != SessionVerdictLive {
		t.Fatalf("live registry entry: verdict = %q, want %q", got, SessionVerdictLive)
	}

	unreadable := NewInProcessSessionLivenessProbe(OracleProbeSources{
		Registry: fakeProbeRegistry{err: context.DeadlineExceeded},
		PS:       fakePsReader{table: PsTable{}},
	})
	if got, _ := unreadable(ctx, "3e8680ff-28b7-4a5d-a26c-58a0badfe598"); got != SessionVerdictUnknown {
		t.Fatalf("unreadable registry: verdict = %q, want %q", got, SessionVerdictUnknown)
	}

	// An empty registry with no heartbeat store and no process table must never
	// answer ABSENT: ABSENT is the one verdict that authorises a resume, and a
	// measurement that did not run cannot license it.
	bare := NewInProcessSessionLivenessProbe(OracleProbeSources{
		Registry: fakeProbeRegistry{},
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

	names, readable, err := NewInProcessLiveSessionNamesProbe(fakeProbeRegistry{
		live: []RegistryEntry{{SessionID: "a", Name: "worker-a"}, {SessionID: "b", Name: " "}, {SessionID: "c", Name: "worker-c"}},
	})(ctx)
	if err != nil || !readable {
		t.Fatalf("readable roster: readable = %v, err = %v", readable, err)
	}
	if len(names) != 2 || names[0] != "worker-a" || names[1] != "worker-c" {
		t.Fatalf("names = %v, want [worker-a worker-c]", names)
	}

	if _, readable, _ := NewInProcessLiveSessionNamesProbe(fakeProbeRegistry{
		err: context.DeadlineExceeded,
	})(ctx); readable {
		t.Fatal("unreadable registry must answer readable=false, never an empty roster")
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
