// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"context"
	"os"
	"strings"
	"time"

	libtime "github.com/bborbe/time"

	"github.com/bborbe/claude-supervisor/pkg/sessionidentity"
)

// OracleProbeSources bundles the inputs the in-process liveness oracle reads.
//
// A nil field is left out of the request, which the oracle treats as unreadable
// for that source — never as "nothing is live". That direction is load-bearing:
// ABSENT is the one verdict that authorises a resume, so a source that did not
// run must never manufacture it.
type OracleProbeSources struct {
	Registry   SessionIdentityReader
	Heartbeats HeartbeatReader
	PS         PsReader
	Cluster    OracleClusterSource
	Transcript OracleTranscriptSource
	// RegistryDir is the registry directory the read used; "" means the default.
	// It appears in the unreadable-registry message, as the Python prints it.
	RegistryDir string
}

// DefaultOracleProbeSources builds the sources from the daemon's own defaults.
//
// attentionURL is the attention-controller base URL the daemon was started
// with; an empty value leaves the heartbeat store unreadable, which is safe —
// the oracle then answers from the registry and the process table and never
// answers ABSENT from a store it could not read.
func DefaultOracleProbeSources(
	attentionURL string,
	now libtime.CurrentDateTimeGetter,
) OracleProbeSources {
	base := resolveAttentionBase(attentionURL)
	return OracleProbeSources{
		Registry:   sessionidentity.NewRegistry(""),
		Heartbeats: NewHeartbeatClient(base, nil),
		PS:         NewPsReader(OraclePsTimeout),
		Cluster:    NewClusterSource(ClusterHeartbeatDir(), ClusterReachabilityTTL, now),
		Transcript: NewTranscriptSource(DefaultProjectsDir(), now),
	}
}

// resolveAttentionBase answers the attention-store base URL, honouring the
// caller's override and otherwise the same default the Python instrument used.
//
// ⚠️ An empty URL is NOT "no store": `NewHeartbeatClient("")` refuses every read,
// which makes the heartbeat source permanently unreadable and ABSENT unreachable.
// The Python instrument defaulted to `$ATTENTION_STORE_URL` or `localhost:18080`;
// resolving that here keeps a caller that omits the flag (the round-readings leg
// does) reading the store.
func resolveAttentionBase(attentionURL string) string {
	if base := strings.TrimSpace(attentionURL); base != "" {
		return base
	}
	return SpawnLedgerEndpointBase(strings.TrimSpace(os.Getenv("ATTENTION_STORE_URL")))
}

// livenessWordByState maps the oracle's state to the word SessionVerdict speaks.
//
// It is a total map over AllLivenessStates; the probe answers UNKNOWN for any
// state missing here, so adding a state without a case fails closed.
var livenessWordByState = map[LivenessState]string{
	LivenessLive:      SessionVerdictLive,
	LivenessNotLive:   SessionVerdictAbsent,
	LivenessUnknown:   SessionVerdictUnknown,
	LivenessAmbiguous: SessionVerdictAmbiguous,
	LivenessMalformed: SessionVerdictMalformed,
}

// NewInProcessSessionLivenessProbe answers one session's liveness word from the
// in-process oracle, replacing the Python `--check` exec.
//
// The word it returns is the oracle's own answer, not a second judgement: the
// state→word mapping is the only translation, and `not-live` is the oracle's
// measured ABSENT (it can only be reached by a measurement that ran).
func NewInProcessSessionLivenessProbe(s OracleProbeSources) SessionLivenessProbe {
	return func(ctx context.Context, sessionID string) (string, error) {
		verdict := InProcessOracleVerdict(ctx, s, sessionID)
		word := livenessWordByState[verdict.State]
		if word == "" {
			return SessionVerdictUnknown, nil
		}
		return word, nil
	}
}

// InProcessOracleVerdict answers one session's liveness from the in-process
// sources: the same registry, heartbeat store, process table, cluster marker and
// transcript tree the `/api/1.0/liveness/oracle` route reads, gathered without an
// HTTP hop. It is the Go home of the Python `--check`'s local fallback —
// the caller maps the returned state to its exit code and prints the message.
func InProcessOracleVerdict(
	ctx context.Context,
	s OracleProbeSources,
	sessionID string,
) OracleResult {
	storeRows, rowsReadable := inProcessStoreRows(ctx, s)
	rows := OracleRows(storeRows)
	// The list route was readable and matched nothing for this id: confirm
	// against the per-id route before the oracle may licence ABSENT — the
	// same second look the Python `--check` pays. Without it
	// OracleVerdict takes its default UNKNOWN branch ("the per-id route did
	// not answer") and never reaches absentLicensed, whose holder scan is
	// what answers LIVE for a live process holding an id the store holds no
	// row for.
	var rowFound, rowMissing bool
	var row OracleRow
	if rowsReadable && IsSessionID(sessionID) && !oracleListMatches(rows, sessionID) {
		row, rowFound, rowMissing = confirmHeartbeatRowByID(ctx, s.Heartbeats, sessionID)
	}
	registry := inProcessRegistry(s)
	var storeLiveIDs []string
	for _, row := range rows {
		if row.Live != nil && *row.Live {
			storeLiveIDs = append(storeLiveIDs, row.SessionID)
		}
	}
	var reachable *bool
	if s.Cluster != nil {
		reachable = s.Cluster.Reachable(ctx)
	}
	holder, holderDetail := inProcessHolder(ctx, s, sessionID)
	var idle *time.Duration
	if s.Transcript != nil {
		idle = s.Transcript.Snapshot(ctx).Idle(sessionID)
	}
	return OracleVerdict(OracleInput{
		SessionID:        sessionID,
		Rows:             rows,
		Readable:         rowsReadable,
		Registry:         registry,
		RegistryDir:      s.RegistryDir,
		StoreLiveIDs:     storeLiveIDs,
		StoreReadable:    rowsReadable,
		ClusterReachable: reachable,
		Holder:           holder,
		HolderDetail:     holderDetail,
		TranscriptIdle:   idle,
		Row:              row,
		RowFound:         rowFound,
		RowMissing:       rowMissing,
	})
}

// inProcessRegistry reads the identity registry; an unwired or unreadable
// registry is Readable=false so OracleVerdict's local fallback checks the
// process-table holder first, matching the Python fallback.
func inProcessRegistry(s OracleProbeSources) OracleRegistry {
	if s.Registry == nil {
		return OracleRegistry{Readable: false}
	}
	entries, ok := s.Registry.Read()
	if !ok {
		return OracleRegistry{Readable: false}
	}
	registry := OracleRegistry{
		Readable: true,
		Entries:  make(map[string]OracleEntry, len(entries)),
	}
	// The identity registry is THREE-state — true, false, nil ("cannot tell")
	// — and the oracle needs all three: false is the exited shape, nil is a
	// pid it cannot prove. Collapsing either into "no entry" would change which
	// verdicts ABSENT is licensed for.
	for sid, entry := range entries {
		pid := entry.PID
		registry.Entries[sid] = OracleEntry{Alive: entry.Alive, PID: &pid}
	}
	return registry
}

// inProcessHolder scans the process table for a live holder of the id; an
// unwired or failing table is unreadable. The detail text is the scan's own,
// matching the Python `_live_holder`.
func inProcessHolder(
	ctx context.Context,
	s OracleProbeSources,
	sessionID string,
) (OracleHolderState, string) {
	holder := OracleHolderUnreadable
	detail := "the process table could not be read"
	if s.PS != nil {
		if table, tableErr := s.PS.Table(ctx); tableErr == nil {
			holder, detail = NewHolderIndex(table).Lookup(table, sessionID)
		}
	}
	return holder, detail
}

// inProcessStoreRows reads the heartbeat list for the in-process oracle and
// reports whether it was readable; an unwired or failing reader is unreadable.
func inProcessStoreRows(ctx context.Context, s OracleProbeSources) ([]HeartbeatRow, bool) {
	if s.Heartbeats == nil {
		return nil, false
	}
	read, rowsErr := s.Heartbeats.Rows(ctx)
	if rowsErr != nil {
		return nil, false
	}
	return read, true
}

// confirmHeartbeatRowByID confirms a heartbeat-list miss against the per-id
// route: found=true with the row when the store answers 200, missing=true when
// it answers 404, and both false when the route could not be read (or the
// reader exposes no per-id route) — which keeps the verdict UNKNOWN, never a
// guess.
func confirmHeartbeatRowByID(
	ctx context.Context,
	heartbeats HeartbeatReader,
	sessionID string,
) (OracleRow, bool, bool) {
	perID, ok := heartbeats.(HeartbeatRowReader)
	if !ok {
		return OracleRow{}, false, false
	}
	read, found, err := perID.Row(ctx, sessionID)
	if err != nil {
		return OracleRow{}, false, false
	}
	if !found {
		return OracleRow{}, false, true
	}
	converted := OracleRows([]HeartbeatRow{read})
	if len(converted) != 1 {
		return OracleRow{}, false, false
	}
	return converted[0], true, false
}

// oracleListMatches reports whether the list route already holds a row the
// oracle would match for sessionID — an exact case-folded match or a prefix
// match, the same two steps OracleVerdict takes.
func oracleListMatches(rows []OracleRow, sessionID string) bool {
	sid := strings.ToLower(strings.TrimSpace(sessionID))
	if sid == "" {
		return false
	}
	if _, ok := exactRow(rows, sid); ok {
		return true
	}
	return len(prefixRows(rows, sid)) > 0
}

// SessionIdentityReader is the part of the identity registry the roster probe
// reads: every record, keyed by session id, with its name, former names and
// three-state liveness.
type SessionIdentityReader interface {
	Read() (map[string]sessionidentity.Entry, bool)
}

// NewInProcessLiveSessionNamesProbe answers the names LIVE sessions carry from
// the identity registry, replacing the Python `--list --json`.
//
// ⚠️ A live session's FORMER names are included, not only its current one. A
// manager renamed while live still answers to the name it was spawned under, and
// the keeper's "is this name already taken?" check must see it — dropping former
// names reintroduces the duplicate-manager path the roster exists to close.
//
// ⚠️ An unreadable registry is `readable=false`, never an empty list: "no live
// session carries this name" is the answer that licenses an open, so a failed
// read must be undecidable rather than empty.
func NewInProcessLiveSessionNamesProbe(registry SessionIdentityReader) LiveSessionNamesProbe {
	return func(ctx context.Context) ([]string, bool, error) {
		if registry == nil {
			return nil, false, nil
		}
		entries, ok := registry.Read()
		if !ok {
			return nil, false, nil
		}
		names := make([]string, 0, len(entries))
		for _, entry := range entries {
			// `Alive == nil` is "cannot tell", not death. A session the registry
			// cannot prove must still count its names: dropping it would let a
			// second manager open under a name a live-but-unprovable one holds.
			if entry.Alive != nil && !*entry.Alive {
				continue
			}
			for _, name := range append([]string{entry.Name}, entry.FormerNames...) {
				if trimmed := strings.TrimSpace(name); trimmed != "" {
					names = append(names, trimmed)
				}
			}
		}
		return names, true, nil
	}
}

// NewInProcessLiveSessionNamesProbeDefault builds the roster probe over the
// environment's identity registry.
func NewInProcessLiveSessionNamesProbeDefault() LiveSessionNamesProbe {
	return NewInProcessLiveSessionNamesProbe(sessionidentity.NewRegistry(""))
}

// NewSessionIdentityRegistry builds the three-state identity registry the oracle
// sources read, at dir (empty resolves the environment's directory).
func NewSessionIdentityRegistry(dir string) SessionIdentityReader {
	return sessionidentity.NewRegistry(dir)
}
