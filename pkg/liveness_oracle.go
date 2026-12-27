// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"sort"
	"strconv"
	"strings"
	"time"
)

// Ported from `scripts/liveness-oracle.py`: the oracle's two transcript windows.
//
// ⚠️ They are shared by BOTH ABSENT licences on purpose. One window and one
// resolver is what keeps `--check`'s two paths from drifting apart, and a
// second copy of either number is the defect that drift arrives as.
const (
	// TranscriptIdleThreshold is how long a transcript must be quiet before its
	// silence counts as evidence that a session is gone.
	TranscriptIdleThreshold = 15 * time.Minute
	// TranscriptRecentThreshold is how recently a transcript write disproves a
	// registry entry that computes death. A record that outlived its session
	// reads as death once the OS recycles its pid, while the session keeps
	// writing — this window is the only thing that tells the two apart.
	TranscriptRecentThreshold = 120 * time.Second
)

// UUID separators and maximum id length, from `_UUID_SEPARATORS` / `_ID_MAX`.
const (
	uuidSeparatorOne = 8
	uuidSeparatorTwo = 13
	uuidSeparatorThr = 18
	uuidSeparatorFou = 23
	maxSessionIDLen  = 36
)

// IsSessionID reports whether value could name a session — a prefix of one, or
// a full UUID.
//
// ⚠️ It validates the argument's SHAPE, never its existence. A well-formed id
// that matches nothing still reaches the verdict path, where it is the genuine
// ABSENT; the two must not be collapsed, because ABSENT is the one verdict that
// authorises a resume and may only be reached by an argument that could have
// named a session in the first place.
//
// ⚠️ Loose about length on purpose: the oracle matches by prefix, and its own
// AMBIGUOUS message hands the caller a 12-char prefix as the recovery input. A
// rule demanding a fixed length would refuse the instrument's own instruction.
// Strict about hyphens, which is what separates a prefix from prose: they are
// admitted only at the UUID separator offsets.
//
// The caller must NOT strip before calling this — a whitespace-only argument is
// malformed here, and it is a different fact from a zero-length one.
func IsSessionID(value string) bool {
	if value == "" || len(value) > maxSessionIDLen {
		return false
	}
	for index, char := range strings.ToLower(value) {
		if char == '-' {
			if index != uuidSeparatorOne && index != uuidSeparatorTwo &&
				index != uuidSeparatorThr && index != uuidSeparatorFou {
				return false
			}
			continue
		}
		if (char < '0' || char > '9') && (char < 'a' || char > 'z') {
			return false
		}
	}
	return true
}

// OracleRow is one row the session-heartbeat endpoint serves.
//
// Live is a pointer because the oracle distinguishes THREE cases: true, false,
// and "the row carries no usable flag". The third is UNKNOWN, never ABSENT — a
// store this reader does not understand must not become permission to resume
// onto a live conversation.
type OracleRow struct {
	SessionID string
	Live      *bool
	Source    string
}

// Empty reports whether the row carries no usable record at all — an expired
// row served with every field null, which is the same fact as a 404.
func (r OracleRow) Empty() bool {
	return r.Live == nil && r.Source == ""
}

// Cluster reports whether the row came from the cluster mirror.
func (r OracleRow) Cluster() bool {
	return r.Source == "cluster"
}

// Remote reports whether the row names a session registered elsewhere, so the
// unregistered marker must not fire for it.
func (r OracleRow) Remote() bool {
	return strings.HasPrefix(strings.ToLower(r.Source), "a2a") || r.Cluster()
}

// OracleRecord is one row of the session-record store's read view.
//
// Live is the store's own freshness verdict (observed_at inside its 60 s
// window), and Activity is its PROJECTED activity word: a stale record reads
// `unknown` rather than its last written word. Unlike OracleRow.Live, Live is a
// plain bool — the store always answers the field, and a missing record is a
// miss in the list, never a row with an absent flag.
type OracleRecord struct {
	// SessionID is the record's session id.
	SessionID string
	// Live is the store's freshness verdict (observed_at inside its 60 s window).
	Live bool
	// Activity is the record's projected activity word.
	Activity string
}

// OracleRegistry is the identity registry, already read.
//
// Readable distinguishes an unreadable registry (nil on disk) from an empty one.
// The two are not the same answer: "I could not measure the precondition" is
// never "the precondition holds", and collapsing them is the direction that
// resumes onto a live conversation.
type OracleRegistry struct {
	Readable bool
	Entries  map[string]OracleEntry
}

// OracleEntry is one registry record's liveness field.
//
// Alive is the registry's own three-state: true (pid occupied and the record's
// procStart matches the live holder), false (the pid is gone or held by another
// process), nil (occupied but identity cannot be proved). Only false is death.
type OracleEntry struct {
	Alive *bool
	// PID is the record's pid, printed in the "reports pid N alive" message.
	PID *int
}

// OracleHolderState is the outcome of the process-table scan for a live
// `--resume <sid>` holder.
//
// It runs FIRST in both ABSENT licences, before the registry read: a proven live
// holder outranks a missing, dead, or unreadable record, because `alive`
// describes the RECORD's pid and cannot disprove a running process.
type OracleHolderState string

const (
	// OracleHolderNone means a completed scan found no holder.
	OracleHolderNone OracleHolderState = ""
	// OracleHolderHeld means exactly one matching id is held by a live process.
	OracleHolderHeld OracleHolderState = "held"
	// OracleHolderAmbiguous means several live processes hold matching ids.
	OracleHolderAmbiguous OracleHolderState = "ambiguous"
	// OracleHolderUnreadable means the process table could not be read.
	OracleHolderUnreadable OracleHolderState = "unreadable"
)

// OracleInput is everything the decision needs, already gathered.
//
// The gathering — HTTP, registry files, `ps`, transcripts — is deliberately
// outside this type. The decision is pure so it can be tested exhaustively
// against the Python oracle's recorded answers without a live fleet.
type OracleInput struct {
	// SessionID is the argument as the caller passed it, NOT pre-stripped.
	SessionID string

	// Rows is the endpoint's list route. Readable is false when the endpoint
	// could not be read at all — a different fact from an empty list.
	Rows     []OracleRow
	Readable bool

	// RowFound / RowMissing describe the per-id route, consulted only to
	// confirm a would-be ABSENT. Both false means that route was not read.
	Row        OracleRow
	RowFound   bool
	RowMissing bool
	// RowUnconfirmed is true when the per-id route was deliberately NOT consulted
	// because the session belongs to a FINISHED task (`completed` / `aborted`),
	// which is never resumed. A readable list with no matching row is then taken
	// as the store holding no row — the same absentLicensed path a 404 takes — so
	// the verdict matches what the per-id 404 would have produced, with no per-id
	// request. It must never be set for an open row: ABSENT authorises a resume,
	// and only a finished row may skip the confirmation.
	RowUnconfirmed bool

	Registry OracleRegistry
	Holder   OracleHolderState
	// RegistryDir is the directory the registry read used; "" means the default.
	RegistryDir string
	// HolderDetail is the process-table scan's own detail text, e.g.
	// "live process 44169 holds <id>", from HolderFromTable / HolderIndex.Lookup.
	HolderDetail string

	// ClusterReachable is the local reachability marker: true (fresh), false
	// (stale or absent), nil (could not be resolved).
	ClusterReachable *bool

	// StoreLiveIDs is the local headless heartbeat store's live ids.
	// StoreReadable distinguishes an unreadable store from an empty one.
	StoreLiveIDs  []string
	StoreReadable bool

	// TranscriptIdle is how long since the session's transcript was written.
	// nil means no transcript resolved — no evidence either way.
	TranscriptIdle *time.Duration

	// Records is the session-record store's list route — the read view of every
	// record, live and stale alike. RecordsReadable is false when the store
	// could not be read at all, which is never "no record".
	Records         []OracleRecord
	RecordsReadable bool
}

// OracleResult is one verdict plus the source it turned on and why.
type OracleResult struct {
	State   LivenessState
	Source  LivenessSource
	Message string
}

// OracleVerdict decides one session's liveness.
//
// The rule the whole type exists for: ABSENT authorises a resume, so every
// ambiguity has to fall to a non-licensing state. Nothing here returns
// LivenessNotLive unless a measurement actually ran and the argument could have
// named a session.
func OracleVerdict(in OracleInput) OracleResult {
	if strings.TrimSpace(in.SessionID) == "" {
		return OracleResult{
			State:   LivenessUnknown,
			Source:  LivenessSourceEndpoint,
			Message: "no session id given",
		}
	}
	if !IsSessionID(in.SessionID) {
		return OracleResult{
			State:   LivenessMalformed,
			Source:  LivenessSourceEndpoint,
			Message: in.SessionID + " is not a session id",
		}
	}
	sid := strings.ToLower(strings.TrimSpace(in.SessionID))

	if verdict, ok := sessionRecordVerdict(in, sid); ok {
		return verdict
	}

	if !in.Readable {
		return localVerdict(in, sid, "the session-heartbeat endpoint could not be read")
	}

	if exact, ok := exactRow(in.Rows, sid); ok {
		return verdictForRow(in, sid, exact)
	}
	matches := prefixRows(in.Rows, sid)
	if len(matches) > 1 {
		return OracleResult{
			State:   LivenessAmbiguous,
			Source:  LivenessSourceEndpoint,
			Message: ambiguousMessage(len(matches), sid, rowIDs(matches)),
		}
	}
	if len(matches) == 1 {
		return verdictForRow(in, sid, matches[0])
	}

	// The list was readable and matched nothing. Confirm against the per-id
	// route before licensing ABSENT — the one verdict a caller acts on by
	// starting a second writer. RowUnconfirmed is the finished-row case: the
	// per-id route was deliberately skipped, so the readable list's miss is the
	// store holding no row and the same absentLicensed path decides whether
	// ABSENT is licensed.
	switch {
	case in.RowFound:
		return verdictForRow(in, sid, in.Row)
	case in.RowMissing, in.RowUnconfirmed:
		return absentLicensed(in, sid, "holds no row for it", "not-registered", true, OracleRow{})
	default:
		return OracleResult{
			State:   LivenessUnknown,
			Source:  LivenessSourceEndpoint,
			Message: "the endpoint listed no row for " + sid + " and the per-id route did not answer",
		}
	}
}

// sessionRecordVerdict answers LIVE from the session-record store when it holds
// a fresh record for this session whose activity is not `exited`.
//
// ⚠️ The record is a POSITIVE source only. A stale record, an `exited` record
// and an unreadable store all fall through to the heartbeat paths unchanged:
// the record must never be the reason a session is declared ABSENT, because
// ABSENT is the one verdict that authorises a resume.
func sessionRecordVerdict(in OracleInput, sid string) (OracleResult, bool) {
	if !in.RecordsReadable {
		return OracleResult{}, false
	}
	matches := matchOracleRecords(in.Records, sid)
	if len(matches) == 0 {
		return OracleResult{}, false
	}
	if len(matches) > 1 {
		return OracleResult{
			State:   LivenessAmbiguous,
			Source:  LivenessSourceSessionRecord,
			Message: ambiguousMessage(len(matches), sid, recordIDs(matches)),
		}, true
	}
	record := matches[0]
	if !record.Live || record.Activity == string(ObservedActivityExited) {
		return OracleResult{}, false
	}
	return OracleResult{
		State:   LivenessLive,
		Source:  LivenessSourceSessionRecord,
		Message: record.SessionID + " (session record live, activity " + record.Activity + ")",
	}, true
}

// matchOracleRecords resolves sid to records: an exact case-folded match wins,
// otherwise every record sid is a prefix of — the same precedence exactRow and
// prefixRows apply to heartbeat rows.
func matchOracleRecords(records []OracleRecord, sid string) []OracleRecord {
	var exact []OracleRecord
	var prefixed []OracleRecord
	for _, record := range records {
		if record.SessionID == "" {
			continue
		}
		lower := strings.ToLower(record.SessionID)
		if lower == sid {
			exact = append(exact, record)
			continue
		}
		if strings.HasPrefix(lower, sid) {
			prefixed = append(prefixed, record)
		}
	}
	if len(exact) > 0 {
		return exact
	}
	return prefixed
}

// recordIDs projects records to their ids.
func recordIDs(records []OracleRecord) []string {
	ids := make([]string, 0, len(records))
	for _, record := range records {
		ids = append(ids, record.SessionID)
	}
	return ids
}

// verdictForRow decides one session from its heartbeat row.
//
// ⚠️ A not-live CLUSTER row is UNKNOWN while the local reachability marker is
// stale or unresolvable. On the wire a row's state is the session's ACTIVITY and
// says nothing about reachability, so the fact that the cluster could not be read
// survives only in the local marker. A worker whose stamp went stale because the
// mirror lost the cluster may be ALIVE behind a network fault, and folding that
// into ABSENT would authorise a resume onto it.
func verdictForRow(in OracleInput, sid string, row OracleRow) OracleResult {
	full := row.SessionID
	if full == "" {
		full = sid
	}
	if row.Live != nil && *row.Live {
		// A live heartbeat with NO registry entry is the unaddressable shape:
		// every registry-keyed verb refuses it while this reader answers live.
		// Mark it so a caller sees the split instead of joining the sources.
		// Cluster and a2a sessions are excluded — they have no local entry by
		// construction, so the marker would fire on the whole remote fleet.
		if !row.Remote() && in.Registry.Readable && !registryHasEntry(in.Registry, full) {
			return OracleResult{
				State:   LivenessLive,
				Source:  LivenessSourceEndpoint,
				Message: full + " (UNREGISTERED — live heartbeat, no identity-registry entry)",
			}
		}
		return OracleResult{State: LivenessLive, Source: LivenessSourceEndpoint, Message: full}
	}
	if row.Live != nil && !*row.Live {
		if row.Cluster() && (in.ClusterReachable == nil || !*in.ClusterReachable) {
			why := "the local reachability marker is stale"
			if in.ClusterReachable == nil {
				why = "the local reachability marker could not be resolved (`live-workers.py` is " +
					"unavailable or unreadable)"
			}
			return OracleResult{
				State:  LivenessUnknown,
				Source: LivenessSourceCluster,
				Message: full + " is a cluster session and " + why +
					" — the cluster could not be read, so this row's staleness proves nothing",
			}
		}
		return absentLicensed(in, full, "serves a stale `live: false` row for it", "expired", false, row)
	}
	if row.Empty() {
		return absentLicensed(in, full, "holds no row for it", "not-registered", true, row)
	}
	return OracleResult{
		State:   LivenessUnknown,
		Source:  LivenessSourceEndpoint,
		Message: full + " has a heartbeat row with no usable `live` flag — cannot decide liveness",
	}
}

// absentLicensed decides whether ABSENT may be published for an id the endpoint
// holds no LIVE row for. It returns ABSENT, or the non-licensing state that
// replaced it.
//
// ⚠️ The registry precondition is per id, and it is the point of the function:
// ABSENT is safe only while the endpoint holds a row for every live session. A
// session the identity registry still holds as non-dead, for which the endpoint
// holds no row, is exactly the rollout gap that published ABSENT for a
// demonstrably live session.
//
// ⚠️ The predicate is `alive is not false`, the SAME one the coverage
// measurement uses. Only false is death; nil is "cannot tell", and reading it as
// death resumes onto a live conversation.
func absentLicensed(
	in OracleInput,
	sid string,
	endpointState string,
	cause string,
	noHeartbeatRow bool,
	row OracleRow,
) OracleResult {
	if holder := holderVerdict(in.Holder, in.HolderDetail, sid); holder != nil {
		return *holder
	}
	if !in.Registry.Readable {
		return OracleResult{
			State:  LivenessUnknown,
			Source: LivenessSourceRegistry,
			Message: "the identity registry could not be read (" + registryDirLabel(in.RegistryDir) +
				"), so the endpoint's coverage of live sessions could not be measured and ABSENT " +
				"cannot be licensed for " + sid,
		}
	}

	matched := matchRegistryIDs(in.Registry, sid)
	if len(matched) == 0 {
		if row.Live != nil && !*row.Live {
			// The exited shape: the registry entry was deleted on exit and the
			// endpoint still holds a record it calls not live. Nothing here is
			// "spawned moments ago", and the holder scan above already ruled
			// out a live process.
			return OracleResult{
				State:   LivenessNotLive,
				Source:  LivenessSourceRegistry,
				Message: "no identity-registry record and no live process holds " + sid,
			}
		}
		if noHeartbeatRow && in.TranscriptIdle != nil && *in.TranscriptIdle > TranscriptIdleThreshold {
			// The expired-row shape: no registry entry and the endpoint's row
			// has expired, so neither source separates "exited long ago" from
			// "spawned moments ago". The transcript does.
			return OracleResult{
				State:  LivenessNotLive,
				Source: LivenessSourceTranscript,
				Message: "no identity-registry record, no heartbeat row, and no live process " +
					"holds " + sid + " (transcript idle for " +
					strconv.Itoa(int(*in.TranscriptIdle/time.Minute)) + " minutes)",
			}
		}
		// The startup shape: a session spawned moments ago is absent from the
		// registry until it is written, so this is a measurement the probe
		// cannot make, not a session it can call dead.
		return OracleResult{
			State:  LivenessUnknown,
			Source: LivenessSourceRegistry,
			Message: "the identity registry holds no entry for " + sid + ", so the endpoint's " +
				"coverage of live sessions could not be measured for it and ABSENT cannot be " +
				"licensed (a session spawned moments ago is absent from the registry until it " +
				"is written)",
		}
	}

	for _, key := range matched {
		if !registryDead(in.Registry, key) {
			return OracleResult{
				State:  LivenessUnknown,
				Source: LivenessSourceRegistry,
				Message: key + " is held by the identity registry as non-dead while the " +
					"session-heartbeat endpoint " + endpointState + " — the endpoint's coverage " +
					"of live sessions is incomplete, so ABSENT cannot be licensed (cause: " +
					cause + ")",
			}
		}
	}

	// Every matched entry computes death — but that is a statement about the
	// RECORD's pid, which is exactly what a record that outlived its session
	// looks like after the number is recycled onto another process. A transcript
	// written moments ago disproves it. A transcript that resolves to nothing is
	// no evidence either way, so the genuinely-dead id still reads ABSENT.
	if in.TranscriptIdle != nil && *in.TranscriptIdle <= TranscriptRecentThreshold {
		return OracleResult{
			State:  LivenessUnknown,
			Source: LivenessSourceTranscript,
			Message: matched[0] + " is held by the identity registry as dead (alive: False) " +
				"while its transcript was written " +
				strconv.Itoa(int(*in.TranscriptIdle/time.Second)) + "s ago — a live session " +
				"whose record's pid was recycled reads this way, so ABSENT cannot be licensed " +
				"(cause: " + cause + ")",
		}
	}
	return OracleResult{
		State:   LivenessNotLive,
		Source:  LivenessSourceRegistry,
		Message: "the identity registry holds " + matched[0] + " as dead and no live process holds it",
	}
}

// localVerdict answers from the on-disk channels when the endpoint cannot be
// read.
//
// ⚠️ It may never license ABSENT from a missing registry entry. The registry
// deletes an entry on exit, so "no entry" covers a session that died, one
// spawned moments ago, and — with the endpoint down — every cluster and a2a
// session, which has no local entry by construction. Nothing separates them
// without the endpoint, and ABSENT authorises a resume.
func localVerdict(in OracleInput, sid string, why string) OracleResult {
	if holder := holderVerdict(in.Holder, in.HolderDetail, sid); holder != nil {
		return *holder
	}
	if !in.Registry.Readable {
		return OracleResult{
			State:  LivenessUnknown,
			Source: LivenessSourceRegistry,
			Message: why + " — and the identity registry could not be read either (" +
				registryDirLabel(in.RegistryDir) + "), so liveness cannot be measured for " + sid,
		}
	}

	matched := matchRegistryIDs(in.Registry, sid)
	hits := matchIDs(in.StoreLiveIDs, sid)
	all := unionOracleIDs(matched, hits)
	if len(all) > 1 {
		return OracleResult{
			State:   LivenessAmbiguous,
			Source:  LivenessSourceRegistry,
			Message: ambiguousMessage(len(all), sid, all),
		}
	}
	if len(hits) > 0 {
		// A live headless stamp is a POSITIVE answer and outranks a dead
		// registry row for the same id: the stamp is refreshed while the turn
		// runs, the registry row can lag.
		return OracleResult{
			State:   LivenessLive,
			Source:  LivenessSourceStore,
			Message: why + " (live headless stamp)",
		}
	}
	if len(matched) == 0 {
		return OracleResult{
			State:  LivenessUnknown,
			Source: LivenessSourceRegistry,
			Message: why + " — and no identity registry entry and no live headless stamp exist " +
				"for " + sid + "; a session spawned moments ago and a cluster session look " +
				"identical here, so ABSENT cannot be licensed",
		}
	}

	entry, ok := in.Registry.Entries[matched[0]]
	if ok && entry.Alive != nil && *entry.Alive {
		return OracleResult{
			State:   LivenessLive,
			Source:  LivenessSourceRegistry,
			Message: why + " (identity registry reports pid " + formatPID(entry.PID) + " alive)",
		}
	}
	if !ok || entry.Alive == nil {
		return OracleResult{
			State:  LivenessUnknown,
			Source: LivenessSourceRegistry,
			Message: why + " — " + matched[0] + " holds a pid the identity registry cannot " +
				"prove, so liveness cannot be decided from disk",
		}
	}
	// The registry holds the entry and computes death — but that only licenses
	// ABSENT when the OTHER channel could be read. An unreadable store is not an
	// empty one, and collapsing them would let a dead registry row answer ABSENT
	// while a live headless stamp sat unread.
	if !in.StoreReadable {
		return OracleResult{
			State:  LivenessUnknown,
			Source: LivenessSourceStore,
			Message: why + " — " + matched[0] + " computes dead, but the headless heartbeat " +
				"store could not be read, so ABSENT cannot be licensed",
		}
	}
	if in.TranscriptIdle != nil && *in.TranscriptIdle <= TranscriptRecentThreshold {
		return OracleResult{
			State:  LivenessUnknown,
			Source: LivenessSourceTranscript,
			Message: why + " — " + matched[0] + " computes dead, but its transcript was " +
				"written " + strconv.Itoa(int(*in.TranscriptIdle/time.Second)) + "s ago; a " +
				"live session whose record's pid was recycled reads this way, so ABSENT " +
				"cannot be licensed",
		}
	}
	return OracleResult{
		State:  LivenessNotLive,
		Source: LivenessSourceRegistry,
		Message: why + " (identity registry reports the pid gone for " + matched[0] +
			", and no live process holds it)",
	}
}

// holderVerdict maps the process-table scan onto a verdict, or nil when a
// completed scan found no holder and the caller may continue. The detail is the
// scan's own text ("live process 44169 holds <id>"), matching the Python's
// `_holder_verdict`.
func holderVerdict(state OracleHolderState, detail string, sid string) *OracleResult {
	switch state {
	case OracleHolderHeld:
		return &OracleResult{
			State:   LivenessLive,
			Source:  LivenessSourceRegistry,
			Message: sid + " — " + detail + ", so the record's death is not believed",
		}
	case OracleHolderAmbiguous:
		return &OracleResult{
			State:   LivenessAmbiguous,
			Source:  LivenessSourceRegistry,
			Message: sid + " — " + detail + ", so ABSENT cannot be licensed",
		}
	case OracleHolderUnreadable:
		return &OracleResult{
			State:   LivenessUnknown,
			Source:  LivenessSourceRegistry,
			Message: sid + " — " + detail + ", so ABSENT cannot be licensed",
		}
	default:
		return nil
	}
}

// registryDirLabel renders the registry directory the way the Python's
// `registry_dir or "default path"` does.
func registryDirLabel(dir string) string {
	if dir == "" {
		return "default path"
	}
	return dir
}

// formatPID renders the record's pid the way Python's `%s` of a JSON value does.
func formatPID(pid *int) string {
	if pid == nil {
		return "None"
	}
	return strconv.Itoa(*pid)
}

// exactRow returns the row whose id equals sid, case-folded.
func exactRow(rows []OracleRow, sid string) (OracleRow, bool) {
	for _, row := range rows {
		if row.SessionID != "" && strings.ToLower(row.SessionID) == sid {
			return row, true
		}
	}
	return OracleRow{}, false
}

// prefixRows returns every row whose id starts with sid, case-folded.
func prefixRows(rows []OracleRow, sid string) []OracleRow {
	var matches []OracleRow
	for _, row := range rows {
		if row.SessionID != "" && strings.HasPrefix(strings.ToLower(row.SessionID), sid) {
			matches = append(matches, row)
		}
	}
	return matches
}

// rowIDs projects rows to their ids.
func rowIDs(rows []OracleRow) []string {
	ids := make([]string, 0, len(rows))
	for _, row := range rows {
		ids = append(ids, row.SessionID)
	}
	return ids
}

// registryHasEntry reports whether the registry holds a record for sid.
func registryHasEntry(registry OracleRegistry, sid string) bool {
	for key := range registry.Entries {
		if strings.EqualFold(key, sid) {
			return true
		}
	}
	return false
}

// matchRegistryIDs resolves sid to registry keys: an exact case-folded match
// wins, otherwise every key it is a prefix of.
func matchRegistryIDs(registry OracleRegistry, sid string) []string {
	keys := make([]string, 0, len(registry.Entries))
	for key := range registry.Entries {
		keys = append(keys, key)
	}
	return matchIDs(keys, sid)
}

// matchIDs returns ids equal to sid (case-folded) when any exist, otherwise
// every id sid is a prefix of.
func matchIDs(ids []string, sid string) []string {
	var exact []string
	var prefixed []string
	for _, id := range ids {
		if id == "" {
			continue
		}
		lower := strings.ToLower(id)
		if lower == sid {
			exact = append(exact, id)
			continue
		}
		if strings.HasPrefix(lower, sid) {
			prefixed = append(prefixed, id)
		}
	}
	if len(exact) > 0 {
		return exact
	}
	return prefixed
}

// registryDead reports whether a registry entry computes death. Only an
// explicit false is death; a nil (cannot prove) is not.
func registryDead(registry OracleRegistry, key string) bool {
	entry, ok := registry.Entries[key]
	if !ok || entry.Alive == nil {
		return false
	}
	return !*entry.Alive
}

// unionOracleIDs returns the de-duplicated union of two id sets.
//
// ⚠️ The de-duplication is CASE-SENSITIVE, matching the Python's
// `sorted(set(matched) | set(hits))`. Folding case here would let a registry key
// `ABC…` and a store id `abc…` collapse to one match and skip the AMBIGUOUS
// answer the oracle gives them — a divergence in the direction that resolves a
// collision instead of refusing it.
func unionOracleIDs(a, b []string) []string {
	seen := make(map[string]struct{}, len(a)+len(b))
	var out []string
	for _, group := range [][]string{a, b} {
		for _, id := range group {
			if id == "" {
				continue
			}
			if _, ok := seen[id]; ok {
				continue
			}
			seen[id] = struct{}{}
			out = append(out, id)
		}
	}
	return out
}

// ambiguousMessage names the collision and hands back the 12-char recovery
// prefixes, which is what a caller needs to pass a longer id.
func ambiguousMessage(count int, sid string, ids []string) string {
	sorted := append([]string{}, ids...)
	sort.Strings(sorted)
	shortened := make([]string, 0, len(sorted))
	for _, id := range sorted {
		if len(id) > 12 {
			id = id[:12]
		}
		shortened = append(shortened, id)
	}
	return strconv.Itoa(count) + " session ids match " + sid + " — pass a longer id: " +
		strings.Join(shortened, ", ")
}
