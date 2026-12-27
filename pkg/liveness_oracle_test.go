// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"time"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

func liveFlag(value bool) *bool { return &value }

func duration(value time.Duration) *time.Duration { return &value }

// oracleCase is one row of the verdict table. `wantState` and `wantSource` are
// the exact pair the oracle must return — asserting both is what stops a case
// from passing for the wrong reason.
type oracleCase struct {
	name       string
	input      OracleInput
	wantState  LivenessState
	wantSource LivenessSource
}

// oracleCases is the parity table. Every state and every source in the exported
// slices must appear here at least once; the specs below assert that.
//
// It is split across four functions only to stay inside the lint's function
// length; the split is by theme, not by verdict.
func oracleCases() []oracleCase {
	endpoint := oracleCasesEndpoint()
	shape := oracleCasesShape()
	licence := oracleCasesLicence()
	record := oracleCasesRecord()
	all := make([]oracleCase, 0, len(endpoint)+len(shape)+len(licence)+len(record))
	all = append(all, endpoint...)
	all = append(all, shape...)
	all = append(all, licence...)
	all = append(all, record...)
	return all
}

// oracleCasesRecord covers the session-record source: the cli-session
// regression where the heartbeat store holds no row and no holder holds the id.
func oracleCasesRecord() []oracleCase {
	return []oracleCase{
		{
			// The cli-session regression: a fresh interactive tab is stamped by
			// neither the heartbeat poster (it skips the tab the tab record writer
			// owns) nor the holder scan (a fresh-started tab carries no session id on
			// its command line), so the session record is the only live source.
			name: "live: a fresh session record answers when the heartbeat store holds no row",
			input: OracleInput{
				SessionID:  "aaaa1111-2222-3333-4444-555555555555",
				Readable:   true,
				Rows:       nil,
				RowMissing: true,
				Registry: OracleRegistry{Readable: true, Entries: map[string]OracleEntry{
					"aaaa1111-2222-3333-4444-555555555555": {Alive: liveFlag(true)},
				}},
				Records: []OracleRecord{{
					SessionID: "aaaa1111-2222-3333-4444-555555555555",
					Live:      true,
					Activity:  "busy",
				}},
				RecordsReadable: true,
			},
			wantState:  LivenessLive,
			wantSource: LivenessSourceSessionRecord,
		},
		{
			// The record is a POSITIVE source only: a stale record (the store
			// projects its activity to `unknown`) must not answer LIVE, and it must
			// not be read as ABSENT either — the heartbeat paths decide unchanged.
			name: "unknown: a stale session record does not answer LIVE",
			input: OracleInput{
				SessionID:  "aaaa1111-2222-3333-4444-555555555555",
				Readable:   true,
				RowMissing: true,
				Registry: OracleRegistry{Readable: true, Entries: map[string]OracleEntry{
					"aaaa1111-2222-3333-4444-555555555555": {Alive: liveFlag(true)},
				}},
				Records: []OracleRecord{{
					SessionID: "aaaa1111-2222-3333-4444-555555555555",
					Live:      false,
					Activity:  "unknown",
				}},
				RecordsReadable: true,
			},
			wantState:  LivenessUnknown,
			wantSource: LivenessSourceRegistry,
		},
	}
}

// oracleCasesEndpoint covers the plain endpoint and registry answers.
func oracleCasesEndpoint() []oracleCase {
	return []oracleCase{
		{
			name: "live: the endpoint serves a live row",
			input: OracleInput{
				SessionID: "aaaa1111-2222-3333-4444-555555555555",
				Readable:  true,
				Rows:      []OracleRow{{SessionID: "aaaa1111-2222-3333-4444-555555555555", Live: liveFlag(true)}},
				Registry:  OracleRegistry{Readable: true, Entries: map[string]OracleEntry{}},
			},
			wantState:  LivenessLive,
			wantSource: LivenessSourceEndpoint,
		},
		{
			// Python parity: `_absent_licensed` reads a registry entry whose
			// alive is not false as UNKNOWN, not LIVE — the endpoint's coverage
			// is incomplete, so it can neither license ABSENT nor claim the
			// registry alone proves the session. The invariant this port exists
			// for is only that it is never ABSENT; the wrapper's binary
			// `/api/1.0/liveness` answers live here, which is why PR 2 must
			// serve the oracle on a sibling route rather than replace it.
			name: "unknown: a live pid with NO heartbeat row (never absent, never live)",
			input: OracleInput{
				SessionID: "aaaa1111-2222-3333-4444-555555555555",
				Readable:  true,
				Rows:      nil,
				Registry: OracleRegistry{Readable: true, Entries: map[string]OracleEntry{
					"aaaa1111-2222-3333-4444-555555555555": {Alive: liveFlag(true)},
				}},
				RowMissing: true,
			},
			wantState:  LivenessUnknown,
			wantSource: LivenessSourceRegistry,
		},
		{
			name: "not-live: the registry holds the entry as dead and nothing disproves it",
			input: OracleInput{
				SessionID: "aaaa1111-2222-3333-4444-555555555555",
				Readable:  true,
				Rows: []OracleRow{{
					SessionID: "aaaa1111-2222-3333-4444-555555555555",
					Live:      liveFlag(false),
				}},
				Registry: OracleRegistry{Readable: true, Entries: map[string]OracleEntry{
					"aaaa1111-2222-3333-4444-555555555555": {Alive: liveFlag(false)},
				}},
			},
			wantState:  LivenessNotLive,
			wantSource: LivenessSourceRegistry,
		},
		{
			name: "unknown: the identity registry could not be read",
			input: OracleInput{
				SessionID:  "aaaa1111-2222-3333-4444-555555555555",
				Readable:   true,
				RowMissing: true,
				Registry:   OracleRegistry{Readable: false},
			},
			wantState:  LivenessUnknown,
			wantSource: LivenessSourceRegistry,
		},
	}
}

// oracleCasesShape covers the argument-shape and cluster arms.
func oracleCasesShape() []oracleCase {
	return []oracleCase{
		{
			name: "ambiguous: a prefix matches two sessions",
			input: OracleInput{
				SessionID: "aaaa1111",
				Readable:  true,
				Rows: []OracleRow{
					{SessionID: "aaaa1111-2222-3333-4444-555555555551", Live: liveFlag(true)},
					{SessionID: "aaaa1111-2222-3333-4444-555555555552", Live: liveFlag(true)},
				},
				Registry: OracleRegistry{Readable: true, Entries: map[string]OracleEntry{}},
			},
			wantState:  LivenessAmbiguous,
			wantSource: LivenessSourceEndpoint,
		},
		{
			name: "malformed: the argument could never have named a session",
			input: OracleInput{
				SessionID: "not-an-id-at-all",
				Readable:  true,
				Registry:  OracleRegistry{Readable: true, Entries: map[string]OracleEntry{}},
			},
			wantState:  LivenessMalformed,
			wantSource: LivenessSourceEndpoint,
		},
		{
			name: "unknown: a cluster row whose reachability marker is unresolvable",
			input: OracleInput{
				SessionID: "aaaa1111-2222-3333-4444-555555555555",
				Readable:  true,
				Rows: []OracleRow{{
					SessionID: "aaaa1111-2222-3333-4444-555555555555",
					Live:      liveFlag(false),
					Source:    "cluster",
				}},
				Registry: OracleRegistry{Readable: true, Entries: map[string]OracleEntry{
					"aaaa1111-2222-3333-4444-555555555555": {Alive: liveFlag(false)},
				}},
				ClusterReachable: nil,
			},
			wantState:  LivenessUnknown,
			wantSource: LivenessSourceCluster,
		},
		{
			name: "not-live: a cluster row whose reachability marker is fresh",
			input: OracleInput{
				SessionID: "aaaa1111-2222-3333-4444-555555555555",
				Readable:  true,
				Rows: []OracleRow{{
					SessionID: "aaaa1111-2222-3333-4444-555555555555",
					Live:      liveFlag(false),
					Source:    "cluster",
				}},
				Registry: OracleRegistry{Readable: true, Entries: map[string]OracleEntry{
					"aaaa1111-2222-3333-4444-555555555555": {Alive: liveFlag(false)},
				}},
				ClusterReachable: liveFlag(true),
			},
			wantState:  LivenessNotLive,
			wantSource: LivenessSourceRegistry,
		},
	}
}

// oracleCasesLicence covers the two ABSENT licences and the endpoint-down
// fallback — the arms where a wrong answer resumes onto a live session.
func oracleCasesLicence() []oracleCase {
	return []oracleCase{
		{
			name: "not-live: the expired-row shape, separated from startup by the transcript",
			input: OracleInput{
				SessionID:      "aaaa1111-2222-3333-4444-555555555555",
				Readable:       true,
				RowMissing:     true,
				Registry:       OracleRegistry{Readable: true, Entries: map[string]OracleEntry{}},
				TranscriptIdle: duration(TranscriptIdleThreshold + time.Minute),
			},
			wantState:  LivenessNotLive,
			wantSource: LivenessSourceTranscript,
		},
		{
			name: "unknown: a session spawned moments ago — no entry, no row, no transcript",
			input: OracleInput{
				SessionID:  "aaaa1111-2222-3333-4444-555555555555",
				Readable:   true,
				RowMissing: true,
				Registry:   OracleRegistry{Readable: true, Entries: map[string]OracleEntry{}},
			},
			wantState:  LivenessUnknown,
			wantSource: LivenessSourceRegistry,
		},
		{
			name: "unknown: the registry computes death but the transcript was written moments ago",
			input: OracleInput{
				SessionID: "aaaa1111-2222-3333-4444-555555555555",
				Readable:  true,
				Rows: []OracleRow{{
					SessionID: "aaaa1111-2222-3333-4444-555555555555",
					Live:      liveFlag(false),
				}},
				Registry: OracleRegistry{Readable: true, Entries: map[string]OracleEntry{
					"aaaa1111-2222-3333-4444-555555555555": {Alive: liveFlag(false)},
				}},
				TranscriptIdle: duration(TranscriptRecentThreshold - time.Second),
			},
			wantState:  LivenessUnknown,
			wantSource: LivenessSourceTranscript,
		},
		{
			name: "live: the endpoint is down and a live headless stamp answers",
			input: OracleInput{
				SessionID:     "aaaa1111-2222-3333-4444-555555555555",
				Readable:      false,
				Registry:      OracleRegistry{Readable: true, Entries: map[string]OracleEntry{}},
				StoreReadable: true,
				StoreLiveIDs:  []string{"aaaa1111-2222-3333-4444-555555555555"},
			},
			wantState:  LivenessLive,
			wantSource: LivenessSourceStore,
		},
		{
			// Python parity: the union of registry keys and headless-store ids is
			// de-duplicated CASE-SENSITIVELY (`sorted(set(matched) | set(hits))`),
			// so two ids differing only in case are two matches and the answer is
			// AMBIGUOUS. Folding case would resolve the collision instead of
			// refusing it — the unsafe direction.
			name: "ambiguous: two ids differing only in case are two matches, not one",
			input: OracleInput{
				SessionID: "aaaa1111-2222-3333-4444-555555555555",
				Readable:  false,
				Registry: OracleRegistry{Readable: true, Entries: map[string]OracleEntry{
					"AAAA1111-2222-3333-4444-555555555555": {},
				}},
				StoreReadable: true,
				StoreLiveIDs:  []string{"aaaa1111-2222-3333-4444-555555555555"},
			},
			wantState:  LivenessAmbiguous,
			wantSource: LivenessSourceRegistry,
		},
		{
			name: "unknown: the endpoint is down and the headless store is unreadable", input: OracleInput{
				SessionID: "aaaa1111-2222-3333-4444-555555555555",
				Readable:  false,
				Registry: OracleRegistry{Readable: true, Entries: map[string]OracleEntry{
					"aaaa1111-2222-3333-4444-555555555555": {Alive: liveFlag(false)},
				}},
				StoreReadable: false,
			},
			wantState:  LivenessUnknown,
			wantSource: LivenessSourceStore,
		},
	}
}

var _ = ginkgo.Describe("OracleVerdict", func() {
	ginkgo.Describe("the parity table", func() {
		for _, spec := range oracleCases() {
			spec := spec
			ginkgo.It("returns the exact (state, source) pair: "+spec.name, func() {
				got := OracleVerdict(spec.input)
				gomega.Expect(got.State).To(gomega.Equal(spec.wantState))
				gomega.Expect(got.Source).To(gomega.Equal(spec.wantSource))
				gomega.Expect(got.Message).ToNot(gomega.BeEmpty())
			})
		}
	})

	ginkgo.Describe("the table", func() {
		ginkgo.It("covers every exported state", func() {
			seen := map[LivenessState]bool{}
			for _, spec := range oracleCases() {
				seen[spec.wantState] = true
			}
			for _, state := range AllLivenessStates {
				gomega.Expect(seen).To(gomega.HaveKey(state),
					"no table case returns state %q — add one rather than deleting the constant", state)
			}
		})

		ginkgo.It("covers every exported source", func() {
			seen := map[LivenessSource]bool{}
			for _, spec := range oracleCases() {
				seen[spec.wantSource] = true
			}
			for _, source := range AllLivenessSources {
				gomega.Expect(seen).To(gomega.HaveKey(source),
					"no table case turns on source %q — add one rather than deleting the constant", source)
			}
		})
	})

	ginkgo.Describe("the safety invariant", func() {
		// This is the property the whole port exists to preserve: ABSENT
		// authorises a resume, so a session that any source calls live must
		// never read not-live. Each case below feeds a live signal and a
		// tempting reason to answer not-live.
		ginkgo.DescribeTable("never returns not-live for a live session",
			func(name string, input OracleInput) {
				got := OracleVerdict(input)
				gomega.Expect(got.State).ToNot(gomega.Equal(LivenessNotLive),
					name+": a live session must never read not-live — that authorises a resume onto it")
			},
			ginkgo.Entry("live row, empty registry",
				"live row",
				OracleInput{
					SessionID: "aaaa1111-2222-3333-4444-555555555555",
					Readable:  true,
					Rows:      []OracleRow{{SessionID: "aaaa1111-2222-3333-4444-555555555555", Live: liveFlag(true)}},
					Registry:  OracleRegistry{Readable: true, Entries: map[string]OracleEntry{}},
				}),
			ginkgo.Entry("live registry pid, no heartbeat row",
				"live pid",
				OracleInput{
					SessionID:  "aaaa1111-2222-3333-4444-555555555555",
					Readable:   true,
					RowMissing: true,
					Registry: OracleRegistry{Readable: true, Entries: map[string]OracleEntry{
						"aaaa1111-2222-3333-4444-555555555555": {Alive: liveFlag(true)},
					}},
				}),
			ginkgo.Entry("a live holder outranks a dead record",
				"holder",
				OracleInput{
					SessionID: "aaaa1111-2222-3333-4444-555555555555",
					Readable:  true,
					Rows:      []OracleRow{{SessionID: "aaaa1111-2222-3333-4444-555555555555", Live: liveFlag(false)}},
					Registry: OracleRegistry{Readable: true, Entries: map[string]OracleEntry{
						"aaaa1111-2222-3333-4444-555555555555": {Alive: liveFlag(false)},
					}},
					Holder: OracleHolderHeld,
				}),
			ginkgo.Entry("a live headless stamp outranks a dead registry row",
				"stamp",
				OracleInput{
					SessionID:     "aaaa1111-2222-3333-4444-555555555555",
					Readable:      false,
					Registry:      OracleRegistry{Readable: true, Entries: map[string]OracleEntry{}},
					StoreReadable: true,
					StoreLiveIDs:  []string{"aaaa1111-2222-3333-4444-555555555555"},
				}),
		)
	})

	ginkgo.Describe("the argument shape", func() {
		ginkgo.It("accepts a full UUID and every prefix of it", func() {
			gomega.Expect(IsSessionID("aaaa1111-2222-3333-4444-555555555555")).To(gomega.BeTrue())
			gomega.Expect(IsSessionID("aaaa1111")).To(gomega.BeTrue())
			gomega.Expect(IsSessionID("aaaa1111-2222")).To(gomega.BeTrue())
		})

		ginkgo.It("rejects prose and a hyphen outside the UUID separator offsets", func() {
			gomega.Expect(IsSessionID("not-an-id-at-all")).To(gomega.BeFalse())
			gomega.Expect(IsSessionID("")).To(gomega.BeFalse())
			gomega.Expect(IsSessionID("has space")).To(gomega.BeFalse())
		})
	})
})
