// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"bytes"
	"context"
	"encoding/json"
	stderrors "errors"
	"io"
	"log"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/bborbe/errors"
)

// HeartbeatPath is attention-controller's session-heartbeat route.
const HeartbeatPath = "/api/1.0/session-heartbeat"

// DefaultHeartbeatInterval is how often the poster stamps every live session.
//
// Thirty seconds against the store's sixty-second window is one whole missed
// tick of slack: a single failed round must not make a live session read as
// gone.
const DefaultHeartbeatInterval = 30 * time.Second

// heartbeatTimeout bounds one heartbeat POST. It matches the store's other
// clients so a slow store fails the same way on every path.
const heartbeatTimeout = 15 * time.Second

// HeartbeatRow is one row of the session-heartbeat store.
//
// `source` is `mcp-timer` because that is the only value the store treats as
// proof of a self-posting producer; `task` and `vault` are deliberately absent
// and both empty, which is legal — a session with no task anchor is a real
// state, while declaring one without the other is refused.
type HeartbeatRow struct {
	SessionID string `json:"session_id"`
	Location  string `json:"location"`
	State     string `json:"state"`
	Source    string `json:"source"`
	// Live is the STORE's verdict — `now - at` inside the staleness window — and
	// is only meaningful on a read. It is omitempty so a POST carries the same
	// body it always did: the store computes freshness itself and a
	// caller-supplied verdict is exactly what it refuses to take.
	Live bool `json:"live,omitempty"`
}

// HeartbeatClient writes heartbeat rows.
type HeartbeatClient interface {
	Post(ctx context.Context, row HeartbeatRow) error
}

// HeartbeatReader reads heartbeat rows.
type HeartbeatReader interface {
	// Rows returns every row the store serves, or nil when the read could not
	// run.
	//
	// nil is "could not read it" and is never folded into an empty slice: an
	// empty list is a positive claim that nothing is live anywhere, while a
	// transport failure or a non-200 is the probe failing to run. Collapsing the
	// two turns a store outage into a confident "nothing is live" — the direction
	// that silently hides live workers.
	Rows(ctx context.Context) ([]HeartbeatRow, error)
}

// HeartbeatRowReader reads ONE heartbeat row by session id — the per-id route
// `liveness-oracle.py --check` confirms a list miss against before licensing
// ABSENT.
//
// A 404 is `found=false` with a nil error: the store answered and holds no row
// for this id. Any other non-200 or transport failure is an error, so a read
// that did not run is never folded into "no row" — that direction is the one
// that licenses a resume onto a live session.
type HeartbeatRowReader interface {
	Row(ctx context.Context, sessionID string) (HeartbeatRow, bool, error)
}

// HeartbeatStore is the read-and-write surface. Consumers take whichever half
// they need: the poster only writes, liveness only reads.
type HeartbeatStore interface {
	HeartbeatClient
	HeartbeatReader
}

// NewHeartbeatClient creates a HeartbeatStore backed by attention-controller.
func NewHeartbeatClient(baseURL string, httpClient *http.Client) HeartbeatStore {
	if httpClient == nil {
		httpClient = &http.Client{Timeout: heartbeatTimeout}
	}
	return &heartbeatClient{baseURL: strings.TrimRight(baseURL, "/"), httpClient: httpClient}
}

type heartbeatClient struct {
	baseURL    string
	httpClient *http.Client
}

// Post writes one row and logs the attribution line.
func (c *heartbeatClient) Post(ctx context.Context, row HeartbeatRow) error {
	if c.baseURL == "" {
		return errors.Errorf(ctx, "no attention-controller endpoint configured")
	}
	encoded, err := json.Marshal(row)
	if err != nil {
		return errors.Wrapf(ctx, err, "marshal heartbeat failed")
	}
	// The attribution line. A row alone proves nothing: the store writes one
	// whoever POSTs it, so a hand-run curl reproduces it identically — this line
	// is what ties the row to THIS process.
	log.Printf("claude-wrapper: POST %s session_id=%s", HeartbeatPath, row.SessionID)
	request, err := http.NewRequestWithContext(
		ctx, http.MethodPost, c.baseURL+HeartbeatPath, bytes.NewReader(encoded),
	)
	if err != nil {
		return errors.Wrapf(ctx, err, "build heartbeat request failed")
	}
	request.Header.Set("Content-Type", "application/json")
	resp, err := c.httpClient.Do(request)
	if err != nil {
		return errors.Wrapf(ctx, err, "post heartbeat failed")
	}
	defer func() { _ = resp.Body.Close() }()
	_, _ = io.Copy(io.Discard, resp.Body)
	if resp.StatusCode >= http.StatusMultipleChoices {
		return errors.Errorf(ctx, "heartbeat post answered %d", resp.StatusCode)
	}
	return nil
}

// Rows reads the whole heartbeat store.
func (c *heartbeatClient) Rows(ctx context.Context) ([]HeartbeatRow, error) {
	var rows []HeartbeatRow
	if err := readJSONArray(ctx, c.httpClient, c.baseURL, HeartbeatPath, &rows); err != nil {
		return nil, err
	}
	return rows, nil
}

// Row reads one heartbeat row by session id. found is false when the store
// answers 404 (it holds no row for this id); any other non-200 is an error, so
// a failed read never reads as "no row".
func (c *heartbeatClient) Row(ctx context.Context, sessionID string) (HeartbeatRow, bool, error) {
	if c.baseURL == "" {
		return HeartbeatRow{}, false, errors.Errorf(ctx, "no attention-controller endpoint configured")
	}
	path := HeartbeatPath + "/" + url.PathEscape(sessionID)
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, c.baseURL+path, nil)
	if err != nil {
		return HeartbeatRow{}, false, errors.Wrapf(ctx, err, "build %s request failed", path)
	}
	request.Header.Set("Accept", "application/json")
	resp, err := c.httpClient.Do(request)
	if err != nil {
		return HeartbeatRow{}, false, errors.Wrapf(ctx, err, "read %s failed", path)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode == http.StatusNotFound {
		return HeartbeatRow{}, false, nil
	}
	if resp.StatusCode != http.StatusOK {
		return HeartbeatRow{}, false, errors.Errorf(ctx, "%s read answered %d", path, resp.StatusCode)
	}
	var row HeartbeatRow
	if err := json.NewDecoder(resp.Body).Decode(&row); err != nil {
		return HeartbeatRow{}, false, errors.Wrapf(ctx, err, "decode %s failed", path)
	}
	return row, true, nil
}

// HeartbeatPoster stamps every live session on a timer.
//
// It exists because liveness today depends on the session's OWN supervisor
// posting: a session started without one — `--strict-mcp-config`, no supervisor
// entry — has no row at all, so it reads as not-live to every reader that
// consults the store. A central poster makes liveness independent of which
// server spawned what.
type HeartbeatPoster interface {
	// Run stamps every live session, then repeats until ctx is cancelled.
	Run(ctx context.Context) error
}

// NewHeartbeatPoster creates a HeartbeatPoster.
//
// interval is a parameter rather than a constant so a test can drive the loop
// without waiting thirty seconds; production passes DefaultHeartbeatInterval.
// No clock is injected here, and that is deliberate rather than an omission: the
// store stamps `at` from its OWN clock and ignores a caller-supplied one, so a
// session cannot declare itself immortal. This process therefore has no time to
// report, and adding a clock it never reads would be a dependency pretending to
// be a measurement.
func NewHeartbeatPoster(
	registry SessionRegistry,
	client HeartbeatClient,
	ledger LedgerReader,
	interval time.Duration,
	opts ...HeartbeatPosterOption,
) HeartbeatPoster {
	if interval <= 0 {
		interval = DefaultHeartbeatInterval
	}
	p := &heartbeatPoster{registry: registry, client: client, ledger: ledger, interval: interval}
	for _, opt := range opts {
		opt(p)
	}
	return p
}

// HeadlessSessionLookup reports whether a session id belongs to a headless child
// this wrapper holds.
type HeadlessSessionLookup interface {
	// Headless reports whether the id is a headless child this process holds. An
	// unknown id is false — the poster then behaves exactly as it did before this
	// lookup existed.
	Headless(ctx context.Context, sessionID string) bool
}

// HeartbeatPosterOption adjusts the poster at construction.
type HeartbeatPosterOption func(*heartbeatPoster)

// WithHeadlessLookup stops the poster stamping a headless child's heartbeat.
//
// ⚠️ **The record replaces it, and the two must not both speak.** The poster's row
// carries a constant `idle` for every live pid, which is true of nothing but a
// finished turn; a headless child's real state is derived from its own event
// stream and written to the session record instead. Leaving the constant row in
// place would let a reader see `idle` from the heartbeat and `busy` from the
// record for one session, and the whole point of the record is that there is one
// answer.
//
// A pid the wrapper does not hold as a headless child — a tab — is left exactly
// as found.
func WithHeadlessLookup(lookup HeadlessSessionLookup) HeartbeatPosterOption {
	return func(p *heartbeatPoster) {
		p.headless = lookup
	}
}

// WithTabRecords stops the poster stamping an interactive tab the tab record
// writer owns.
//
// ⚠️ **The tab arm of the session record owns a tab's activity now.** A tab's
// own hooks write its activity, question and close, and the daemon's tab record
// writer posts them; the poster's constant `idle` would be a second, wrong
// answer for the same session — exactly the two-answers defect the record
// removes.
//
// ⚠️ **The poster skips a tab only once the writer's bind has SUCCEEDED.** It
// asks the owner per entry rather than skipping every `entrypoint: cli` tab: a
// tab whose bind failed — during an attention-controller outage, or a permanent
// 401 when the daemon holds no spawner token — is posted by neither path, so
// skipping it on the entrypoint alone would make it invisible. A nil owner skips
// nothing, which is the safe direction: a tab with no writer keeps its heartbeat
// row as its only published state.
//
// ⚠️ **A backgrounded session (registry kind `bg`) is never skipped, even when
// the tab record writer owns it.** A bg session registers under the same `cli`
// entrypoint and keeps its hook files, so the tab writer posts its record — but
// its only liveness channel is this heartbeat row: the liveness oracle reads the
// session-heartbeat store, and the holder scan cannot see the bg-spare process
// because its argv carries no session id. Skipping it left the bg topic manager
// reading `UNKNOWN (cause: not-registered)` and every takeover leg holding its
// goals (measured 2026-12-25).
func WithTabRecords(owner TabRecordOwner) HeartbeatPosterOption {
	return func(p *heartbeatPoster) {
		p.tabRecords = owner
	}
}

// WithHeartbeatRecords makes the poster also write the session record for every
// heartbeat-only session it stamps — a live registry entry that is neither a
// headless child this daemon holds nor an interactive tab the tab writer adopts
// (the registry entrypoint is not `cli`).
//
// ⚠️ **The poster is the only component that sees this class.** The headless
// record writer posts only for a child in this daemon's session map, and the tab
// writer adopts only `entrypoint: cli` entries; a session started outside
// claude-wrapper (a vault-cli work-on headless run, a direct `claude` probe, a
// merge-conflict resolver) is in the registry but in neither writer's set. The
// poster already stamps its heartbeat row, so it is also what can write its
// record: the row supplies the activity, the registry entry supplies the session
// type, and the spawn ledger supplies the role when it has a row for the
// session.
//
// The writer posts with a token the binder mints for the session — the same
// spawner-credential bind the tab writer uses for a tab the daemon did not
// spawn, because the store accepts an observed write only from the session's
// own writer.
func WithHeartbeatRecords(
	writer SessionRecordWriter,
	binder TabRecordBinder,
	ledger LedgerLookup,
) HeartbeatPosterOption {
	return func(p *heartbeatPoster) {
		p.recordWriter = writer
		p.recordBinder = binder
		p.ledgerLookup = ledger
	}
}

// heartbeatRecordState is the per-session state the poster keeps for a
// heartbeat-only session's record: the token it bound and the ledger role it
// resolved.
type heartbeatRecordState struct {
	token        string
	role         string
	roleResolved bool
}

// heartbeatRoleLookupTimeout bounds one ledger lookup for a heartbeat-only
// session's role, so a stalled ledger store costs one heartbeat round rather
// than blocking it.
const heartbeatRoleLookupTimeout = 5 * time.Second

type heartbeatPoster struct {
	registry SessionRegistry
	client   HeartbeatClient
	// ledger says which sessions have ENDED. It is the only channel that can tell a
	// worker whose turn finished from one whose turn is still running, because the
	// registry answers about a pid and a headless worker's child outlives its turn.
	ledger LedgerReader
	// headless identifies the children whose state the session record owns, so the
	// poster stops stamping them. Nil keeps the old behaviour for every entry.
	headless HeadlessSessionLookup
	// tabRecords is the tab record writer's ownership predicate. The poster skips
	// a tab only when the writer owns it — see WithTabRecords. Nil keeps the old
	// behaviour: every tab is stamped.
	tabRecords TabRecordOwner
	// recordWriter, recordBinder and ledgerLookup are the heartbeat-only record
	// path — see WithHeartbeatRecords. All three nil keeps the poster heartbeat-only.
	recordWriter SessionRecordWriter
	recordBinder TabRecordBinder
	ledgerLookup LedgerLookup
	// recordStates is the per-session token and resolved role of each
	// heartbeat-only session the poster has written a record for. Only the
	// poster's single Run goroutine touches it.
	recordStates map[string]*heartbeatRecordState
	interval     time.Duration
}

// terminalLedgerStatuses is the ledger's terminal vocabulary — the statuses that
// prove a session has ended.
//
// ⚠️ **ONE-DIRECTIONAL, and inverting it is worse than the bug it fixes.** A status
// in this set means "ended"; a status absent from it, a row that does not exist, and
// a ledger that cannot be read all mean "unknown", never "ended". Skipping on an
// unknown would stop stamping every session the ledger has not closed — most of the
// fleet, since nothing closes a record whose server went away — and a heartbeat
// reader acting on that would resume a live conversation.
var terminalLedgerStatuses = map[string]bool{
	"done":  true,
	"error": true,
}

// Run posts once immediately and then on every tick, until ctx is cancelled.
//
// The first round is immediate rather than one interval later: a session that
// starts and reads live within 60 s must not wait a full 30 s for its first
// stamp on top of the store's own lag.
func (p *heartbeatPoster) Run(ctx context.Context) error {
	p.round(ctx)
	ticker := time.NewTicker(p.interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-ticker.C:
			p.round(ctx)
		}
	}
}

// round stamps every live session once.
func (p *heartbeatPoster) round(ctx context.Context) {
	if p.registry == nil || p.client == nil {
		return
	}
	entries, err := p.registry.Live(ctx)
	if err != nil {
		// An unreadable registry is logged and skipped, never fatal: the daemon
		// serves more than this loop, and a transient read failure must not take
		// it down.
		log.Printf("WARNING: heartbeat round skipped — the session registry could not be read: %v", err)
		return
	}
	// The sessions the ledger records as ENDED. Read once for the whole round rather
	// than once per entry: the store serves this from a snapshot, and one list read
	// beats one request per live session.
	ended := p.endedSessions(ctx)
	recorded := make(map[string]bool)
	for _, entry := range entries {
		// One POST per live session against a 15 s client timeout, so a stalled
		// store turns this loop into a long wait. Stop at the first cancellation
		// instead of grinding through every remaining entry.
		select {
		case <-ctx.Done():
			p.pruneHeartbeatRecords(recorded)
			return
		default:
		}
		// A HEADLESS session the ledger records as ended gets no heartbeat, so its
		// liveness falls back to whatever its owner left behind — which is nothing,
		// because the supervisor clears the stamp when the turn ends. Without this the
		// poster re-creates that cleared stamp within one tick, and a finished worker
		// reads LIVE for as long as its child process holds stdin.
		//
		// ⚠️ An INTERACTIVE session is never in this set, even with a terminal row —
		// its turn ending does not end the session. See `endedSessions`.
		if ended[entry.SessionID] {
			continue
		}
		// A headless child's state is written to the session record from its own
		// event stream, so the poster must not also stamp it with a constant
		// `idle`: two answers for one session is the defect the record removes.
		if p.headless != nil && p.headless.Headless(ctx, entry.SessionID) {
			continue
		}
		// An interactive tab's activity is written to the session record from its
		// own hook files, so the poster must not also stamp it with a constant
		// `idle` — two answers for one session is the defect the record removes.
		//
		// ⚠️ The test is the tab writer's OWN ownership, not the registry's
		// `entrypoint`. The entrypoint says the session is a tab, but the tab
		// writer only owns it once its token bind SUCCEEDED; skipping on the
		// entrypoint alone would make a tab whose bind failed — an
		// attention-controller outage, or a permanent 401 with no spawner token —
		// invisible to both paths. Until the bind succeeds the poster keeps
		// stamping, so the tab always has one published state. An entry with an
		// empty entrypoint (older than the field) is still stamped, which is the
		// pre-existing behaviour for it.
		//
		// ⚠️ A backgrounded session (registry kind `bg`) is NOT skipped: the tab
		// record writer owns it (its hook files give it a record), but this
		// heartbeat row is its only liveness channel — the liveness oracle reads the
		// session-heartbeat store, and the holder scan cannot see the bg-spare
		// process because its argv carries no session id. Skipping it made
		// `liveness-oracle --check` answer UNKNOWN (cause: not-registered) and every
		// takeover leg hold its goals (measured 2026-12-25).
		if p.tabRecords != nil && entry.Entrypoint == "cli" &&
			entry.Kind != "bg" &&
			p.tabRecords.Owns(entry.SessionID) {
			continue
		}
		// A non-`cli` entry the tab writer will never adopt and the headless
		// writer does not hold is a heartbeat-only session — the poster owns its
		// record (see WithHeartbeatRecords).
		heartbeatOnly := p.recordWriter != nil && entry.Entrypoint != "cli"
		if heartbeatOnly {
			recorded[entry.SessionID] = true
		}
		row := HeartbeatRow{
			SessionID: entry.SessionID,
			Location:  "local",
			State:     "idle",
			Source:    "mcp-timer",
		}
		if err := p.client.Post(ctx, row); err != nil {
			log.Printf("WARNING: heartbeat for session %s failed: %v", entry.SessionID, err)
			continue
		}
		if heartbeatOnly {
			p.postHeartbeatRecord(ctx, entry, row)
		}
	}
	p.pruneHeartbeatRecords(recorded)
}

// postHeartbeatRecord writes the session record for one heartbeat-only session.
//
// The record carries what the heartbeat path can supply: the activity the
// heartbeat row carries, the session type the registry entrypoint names, and the
// role the spawn ledger holds for the session when it has a row. Owner is left
// absent — the heartbeat path has no source for it.
func (p *heartbeatPoster) postHeartbeatRecord(
	ctx context.Context,
	entry RegistryEntry,
	row HeartbeatRow,
) {
	if p.recordStates == nil {
		p.recordStates = make(map[string]*heartbeatRecordState)
	}
	state, ok := p.recordStates[entry.SessionID]
	if !ok {
		state = &heartbeatRecordState{}
		p.recordStates[entry.SessionID] = state
	}
	if state.token == "" {
		if p.recordBinder == nil {
			return
		}
		token, err := p.recordBinder(ctx, entry.SessionID)
		if err != nil {
			// A failed bind means the store will refuse the write with 403, so
			// posting would only fill the log. The next round retries.
			log.Printf(
				"WARNING: heartbeat-only session %s record token not bound: %v",
				entry.SessionID, err,
			)
			return
		}
		state.token = token
	}
	if !state.roleResolved && p.ledgerLookup != nil {
		lookupCtx, cancel := context.WithTimeout(ctx, heartbeatRoleLookupTimeout)
		ledgerRow, err := p.ledgerLookup.Lookup(lookupCtx, entry.SessionID)
		cancel()
		if err != nil {
			log.Printf(
				"WARNING: heartbeat-only session %s ledger role lookup failed: %v",
				entry.SessionID, err,
			)
		} else {
			state.roleResolved = true
			if ledgerRow != nil {
				state.role = ledgerRow.Role
			}
		}
	}
	record := ObservedRecord{
		SessionID:   entry.SessionID,
		Role:        ObservedRoleFor(state.role),
		SessionType: ObservedSessionTypeForEntrypoint(entry.Entrypoint),
		Activity:    ObservedActivityForHeartbeatState(row.State),
	}
	if err := p.recordWriter.Post(ctx, state.token, record); err != nil {
		if stderrors.Is(err, ErrNotSessionWriter) {
			p.rebindHeartbeatRecord(ctx, entry.SessionID, state, record)
			return
		}
		log.Printf(
			"WARNING: heartbeat-only session %s record post failed: %v",
			entry.SessionID, err,
		)
	}
}

// rebindHeartbeatRecord replaces a token the store refused (403) with a fresh
// one and re-posts, the same heal the tab writer applies to its own token.
func (p *heartbeatPoster) rebindHeartbeatRecord(
	ctx context.Context,
	sessionID string,
	state *heartbeatRecordState,
	record ObservedRecord,
) {
	log.Printf(
		"WARNING: heartbeat-only session %s record post refused (403) — re-binding token",
		sessionID,
	)
	if p.recordBinder == nil {
		return
	}
	token, err := p.recordBinder(ctx, sessionID)
	if err != nil {
		log.Printf(
			"WARNING: heartbeat-only session %s record token re-bind failed: %v",
			sessionID, err,
		)
		return
	}
	state.token = token
	if err := p.recordWriter.Post(ctx, token, record); err != nil {
		log.Printf(
			"WARNING: heartbeat-only session %s record post failed after re-bind: %v",
			sessionID, err,
		)
	}
}

// pruneHeartbeatRecords drops the cached token and role of every session the
// poster no longer owns a record for, so a session that exited (or one a
// dedicated writer took over) does not keep a stale token in memory.
func (p *heartbeatPoster) pruneHeartbeatRecords(active map[string]bool) {
	for sessionID := range p.recordStates {
		if !active[sessionID] {
			delete(p.recordStates, sessionID)
		}
	}
}

// ObservedSessionTypeForEntrypoint maps a session-registry entrypoint onto the
// record's session type.
//
// The registry's own word is `cli` for an interactive tab and `sdk-cli` for a
// headless session. An entry older than the field carries an empty entrypoint,
// which falls back to `tab` the way ObservedSessionTypeFor falls back on the
// spawn mode.
func ObservedSessionTypeForEntrypoint(entrypoint string) string {
	if entrypoint == "sdk-cli" {
		return "headless"
	}
	return "tab"
}

// ObservedActivityForHeartbeatState maps a heartbeat row's state onto the
// record's activity word.
//
// `waiting-on-operator` is `busy` on the record, because the contract defines
// `busy` as a turn in progress including a session blocked on an open question.
func ObservedActivityForHeartbeatState(state string) ObservedActivity {
	switch state {
	case "starting":
		return ObservedActivityStarting
	case "busy", "waiting-on-operator":
		return ObservedActivityBusy
	case "idle":
		return ObservedActivityIdle
	case "exited":
		return ObservedActivityExited
	default:
		return ""
	}
}

// endedSessions is the set of session ids the spawn ledger records as ENDED.
//
// ⚠️ **A failure here suppresses NOTHING, and that direction is deliberate.** The
// returned set is empty whenever the ledger is absent or unreadable, so the round
// posts for every live session exactly as it did before this filter existed. The
// alternative — treating an unreadable store as "everything ended" — would stop
// stamping the whole fleet on an I/O error, and a reader acting on that would
// resume live conversations. The failure is logged once per round rather than
// swallowed, because the degraded answer is otherwise indistinguishable from the
// correct one.
//
// ⚠️ **The LAST row for a session id wins.** A resumed session keeps its id, so a
// stale terminal row followed by a new `running` row must read as live; a non-terminal
// row therefore CLEARS the id rather than being ignored.
//
// ⚠️ **Only a HEADLESS terminal row counts as ended, and that narrowness is the
// whole point.** An interactive session's turn end is written terminal too
// (`NewTerminalLedgerPatch`), and nothing re-opens the row until the next turn
// starts (`NewTurnStartedLedgerPatch`) — so a tab session sitting idle at the
// prompt would carry a terminal row for as long as its operator is away. Skipping
// it would drop a live session out of the fleet's liveness population until its
// next turn, which is the undercount this filter must not cause. A headless
// worker is different: its turn end is the end of its turn AND its supervisor
// cleared the stamp, so stamping it again would report a finished worker as live.
//
// An empty `mode` cannot prove `headless`, so it does not skip either. The
// asymmetry resolves toward stamping: not stamping a live session is the defect
// this filter exists to avoid, and only a proven headless row is worth the
// opposite risk. Measured 2026-11-22: of 6,759 ledger rows, 2,415 had a terminal
// last row — 2,414 `headless`, exactly 1 `interactive`, none empty.
func (p *heartbeatPoster) endedSessions(ctx context.Context) map[string]bool {
	ended := map[string]bool{}
	if p.ledger == nil {
		return ended
	}
	rows, err := ledgerEndedRows(ctx, p.ledger)
	if err != nil {
		// ⚠️ NOT "round skipped". The round continues and posts for every live
		// session; only the ledger step was abandoned. Saying "skipped" here would
		// read as "nothing was stamped this round" — the opposite of what happens —
		// and the existing registry message already owns that wording for the case
		// where the round really does stop.
		log.Printf("WARNING: heartbeat ledger could not be read — posting every live session: %v", err)
		return ended
	}
	for _, row := range rows {
		if !terminalLedgerStatuses[row.Status] {
			// Not terminal: unknown, not ended. Clears any earlier terminal row for the
			// same id — see the last-row-wins note above.
			delete(ended, row.SessionID)
			continue
		}
		if row.Mode != SpawnModeHeadless {
			// A terminal row on anything but a headless worker is a finished TURN, not
			// a finished session. See the note above; this also clears an earlier
			// headless terminal row for the same id, which is correct for a resumed
			// session that now runs interactively.
			delete(ended, row.SessionID)
			continue
		}
		ended[row.SessionID] = true
	}
	return ended
}

// ledgerEndedRows reads every ledger row's session id, status and mode, taking
// the narrow streaming read when the reader serves it so the 30 s heartbeat
// round does not decode the whole LedgerRow (result is ~90 % of the wire body).
func ledgerEndedRows(ctx context.Context, ledger LedgerReader) ([]LedgerAdoptRow, error) {
	if reader, ok := ledger.(LedgerAdoptReader); ok {
		return reader.AdoptRows(ctx)
	}
	rows, err := ledger.Rows(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]LedgerAdoptRow, len(rows))
	for index := range rows {
		out[index] = LedgerAdoptRow{
			SessionID: rows[index].SessionID,
			Status:    rows[index].Status,
			Mode:      rows[index].Mode,
		}
	}
	return out, nil
}
