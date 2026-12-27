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
	// Records is the session-record store. Nil leaves the record source
	// unreadable, which is safe: the oracle then answers from the other sources
	// and never manufactures ABSENT from a source it could not read.
	Records    SessionRecordReader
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
		Records:    NewSessionRecordReader(base, nil),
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
		return livenessWordOf(InProcessOracleVerdict(ctx, s, sessionID)), nil
	}
}

// livenessWordOf maps an oracle result to the word SessionVerdict speaks. An
// unknown state maps to UNKNOWN so a state missing from the map fails closed.
func livenessWordOf(result OracleResult) string {
	if word := livenessWordByState[result.State]; word != "" {
		return word
	}
	return SessionVerdictUnknown
}

// OracleProbeSnapshot is the in-process oracle's inputs, read ONCE for a
// keepalive tick.
//
// Candidate selection reads the snapshot so each procedure does not re-read the
// identity registry, the process table, the transcript tree and the heartbeat
// store for every session. ⚠️ It is NOT the authority for an act: a procedure
// that resumes, restarts, parks, nudges or closes re-checks that one session
// fresh through InProcessOracleVerdict immediately before acting, because a
// session the snapshot called ABSENT may be LIVE by the time the act runs, and
// resuming onto a live session would start a second writer.
type OracleProbeSnapshot struct {
	rows            []OracleRow
	rowsReadable    bool
	records         []OracleRecord
	recordsReadable bool
	storeLiveIDs    []string
	registry        OracleRegistry
	reachable       *bool
	table           PsTable
	holderIndex     *HolderIndex
	transcript      OracleTranscriptSnapshot
	heartbeats      HeartbeatReader
	registryDir     string
}

// SnapshotOracleProbes reads the in-process oracle's inputs once.
//
// ⚠️ A source that fails to read stays unreadable in the snapshot — the same
// state InProcessOracleVerdict gives it — so a failed snapshot read answers
// UNKNOWN, never ABSENT. ABSENT is the one verdict that authorises a resume,
// and a read that did not run must never manufacture it.
func SnapshotOracleProbes(ctx context.Context, s OracleProbeSources) *OracleProbeSnapshot {
	storeRows, rowsReadable := inProcessStoreRows(ctx, s)
	rows := OracleRows(storeRows)
	var storeLiveIDs []string
	for _, row := range rows {
		if row.Live != nil && *row.Live {
			storeLiveIDs = append(storeLiveIDs, row.SessionID)
		}
	}
	var records []OracleRecord
	recordsReadable := false
	if s.Records != nil {
		if read, recordsErr := s.Records.Records(ctx); recordsErr == nil {
			records = OracleRecords(read)
			recordsReadable = true
		}
	}
	var reachable *bool
	if s.Cluster != nil {
		reachable = s.Cluster.Reachable(ctx)
	}
	var table PsTable
	if s.PS != nil {
		if read, tableErr := s.PS.Table(ctx); tableErr == nil {
			table = read
		}
	}
	var holderIndex *HolderIndex
	if table != nil {
		holderIndex = NewHolderIndex(table)
	}
	var transcript OracleTranscriptSnapshot
	if s.Transcript != nil {
		transcript = s.Transcript.Snapshot(ctx)
	}
	return &OracleProbeSnapshot{
		rows:            rows,
		rowsReadable:    rowsReadable,
		records:         records,
		recordsReadable: recordsReadable,
		storeLiveIDs:    storeLiveIDs,
		registry:        inProcessRegistry(s),
		reachable:       reachable,
		table:           table,
		holderIndex:     holderIndex,
		transcript:      transcript,
		heartbeats:      s.Heartbeats,
		registryDir:     s.RegistryDir,
	}
}

// Verdict answers one session's liveness from the snapshot's inputs.
func (p *OracleProbeSnapshot) Verdict(ctx context.Context, sessionID string) OracleResult {
	return p.verdict(ctx, sessionID, true)
}

// VerdictFinished answers one session's liveness from the snapshot's inputs for
// a session whose task is FINISHED (`completed` / `aborted`).
//
// It is Verdict without the per-id confirmation GET on a heartbeat-list miss: a
// finished task is never resumed, so ABSENT for it authorises nothing, and the
// readable list — one batched read for the whole invocation — is the source that
// answers it. The verdict still goes through the oracle's absentLicensed path,
// so a finished row's list miss reads ABSENT only when the registry, process
// table and transcript license it and UNKNOWN otherwise — the same answer a
// per-id 404 produces, with no per-id request.
//
// ⚠️ Never use this for an open row: a skipped lookup must never manufacture
// ABSENT for a row that is not finished.
func (p *OracleProbeSnapshot) VerdictFinished(ctx context.Context, sessionID string) OracleResult {
	return p.verdict(ctx, sessionID, false)
}

// verdict is the shared body: confirmPerID decides whether a readable-list miss
// is confirmed against the per-id route before the oracle may licence ABSENT.
func (p *OracleProbeSnapshot) verdict(
	ctx context.Context,
	sessionID string,
	confirmPerID bool,
) OracleResult {
	// The list route was readable and matched nothing for this id: confirm
	// against the per-id route before the oracle may licence ABSENT — the
	// same second look the Python `--check` pays. Without it
	// OracleVerdict takes its default UNKNOWN branch ("the per-id route did
	// not answer") and never reaches absentLicensed, whose holder scan is
	// what answers LIVE for a live process holding an id the store holds no
	// row for.
	var rowFound, rowMissing, rowUnconfirmed bool
	var row OracleRow
	if p.rowsReadable && IsSessionID(sessionID) && !oracleListMatches(p.rows, sessionID) {
		if confirmPerID {
			row, rowFound, rowMissing = confirmHeartbeatRowByID(ctx, p.heartbeats, sessionID)
		} else {
			rowUnconfirmed = true
		}
	}
	holder := OracleHolderUnreadable
	detail := "the process table could not be read"
	if p.table != nil && p.holderIndex != nil {
		holder, detail = p.holderIndex.Lookup(p.table, sessionID)
	}
	var idle *time.Duration
	if p.transcript != nil {
		idle = p.transcript.Idle(sessionID)
	}
	return OracleVerdict(OracleInput{
		SessionID:        sessionID,
		Rows:             p.rows,
		Readable:         p.rowsReadable,
		Registry:         p.registry,
		RegistryDir:      p.registryDir,
		StoreLiveIDs:     p.storeLiveIDs,
		StoreReadable:    p.rowsReadable,
		ClusterReachable: p.reachable,
		Holder:           holder,
		HolderDetail:     detail,
		TranscriptIdle:   idle,
		Row:              row,
		RowFound:         rowFound,
		RowMissing:       rowMissing,
		RowUnconfirmed:   rowUnconfirmed,
		Records:          p.records,
		RecordsReadable:  p.recordsReadable,
	})
}

// NewInProcessSnapshotSessionLivenessProbe answers liveness words from a
// per-tick snapshot — candidate selection only. An act must re-check the one
// session fresh through NewInProcessSessionLivenessProbe.
func NewInProcessSnapshotSessionLivenessProbe(snapshot *OracleProbeSnapshot) SessionLivenessProbe {
	return func(ctx context.Context, sessionID string) (string, error) {
		if snapshot == nil {
			return SessionVerdictUnknown, nil
		}
		return livenessWordOf(snapshot.Verdict(ctx, sessionID)), nil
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
	return SnapshotOracleProbes(ctx, s).Verdict(ctx, sessionID)
}

// InProcessOracleVerdictFinished is InProcessOracleVerdict for a session whose
// task is finished: no per-id confirmation GET on a heartbeat-list miss. See
// OracleProbeSnapshot.VerdictFinished for why that is safe only for a finished
// row.
func InProcessOracleVerdictFinished(
	ctx context.Context,
	s OracleProbeSources,
	sessionID string,
) OracleResult {
	return SnapshotOracleProbes(ctx, s).VerdictFinished(ctx, sessionID)
}

// NewInProcessFinishedSessionLivenessProbe answers one FINISHED task's session
// liveness word from the in-process oracle without the per-id confirmation GET.
// Use it only for sessions belonging to `completed` or `aborted` tasks; every
// open row keeps NewInProcessSessionLivenessProbe.
func NewInProcessFinishedSessionLivenessProbe(s OracleProbeSources) SessionLivenessProbe {
	return func(ctx context.Context, sessionID string) (string, error) {
		return livenessWordOf(InProcessOracleVerdictFinished(ctx, s, sessionID)), nil
	}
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
