// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"bytes"
	"context"
	"encoding/json"
	stderrors "errors"
	"log"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"sync"
	"time"

	"github.com/bborbe/errors"
)

// The tab record writer's cadences.
const (
	// DefaultTabPollInterval is how often the hook files are stat-ed. A hook
	// writes its file inside the turn, so the poll is what turns "the file
	// changed" into a record within the contract's two-second bound: one
	// second of poll plus the refresh work stays inside it. Measured
	// 2026-12-21 on v0.577.0 (240 s profile): TabRecordWriter 0.54 s, of which
	// signature's three os.Stat per tracked tab every 500 ms is ~0.29 s.
	DefaultTabPollInterval = time.Second
	// DefaultTabAdoptInterval is how often the registry is read for a tab this
	// writer has not adopted yet — a hand-opened tab, or one that opened after
	// the daemon started.
	DefaultTabAdoptInterval = 2 * time.Second
	// DefaultTabRepostInterval is how often an unchanged record is re-posted.
	// It is what keeps a live IDLE tab inside the freshness window: a tab that
	// fires no hook has no event to write, so without the re-post its record
	// would age out and read `unknown` while the session is still open.
	DefaultTabRepostInterval = 30 * time.Second

	// childTokenPath is attention-controller's token-binding route.
	childTokenPath = "/api/1.0/attention-child-token" //nolint:gosec // a route path, not a credential

	// tabRoleLookupTimeout bounds one ledger lookup inside the writer's single
	// loop, so a stalled ledger store costs one refresh rather than the loop.
	tabRoleLookupTimeout = 5 * time.Second
	// tabOwnerLookupTimeout bounds one owner/manager lookup inside the writer's
	// single loop, for the same reason: a stalled vault-api read must cost one
	// refresh, not the loop.
	tabOwnerLookupTimeout = 5 * time.Second
	// tabRoleLookupMaxAttempts is how many 404 answers are retried before an
	// empty role is settled. A tab registers in the registry BEFORE its spawn
	// path posts the ledger row (`pkg/open_tab.go` `resolveSessionID` then
	// `postLedger`), so an adopt in that gap sees 404 for a row that is about to
	// exist; settling on the first 404 would freeze an empty role for the
	// session's whole life.
	tabRoleLookupMaxAttempts = 20
	// tabRoleDeferAttempts is how many 404 answers hold the first post while the
	// spawn's ledger row is in flight: one poll tick (~1 s), inside the record
	// contract's 2 s bound, so a hand-opened tab that never gets a ledger row
	// still posts promptly. The measured spawn race had the ledger row POSTed in
	// the same second as the writer's first lookup, so the next poll answers.
	tabRoleDeferAttempts = 1
	// tabRolePollRetries bounds how many times the 1 s poll re-runs the ledger
	// lookup after a failed one. Past it only the 30 s repost tick looks the
	// role up, so a slow or failing ledger store costs a bounded number of
	// serialized lookups instead of one every poll tick for the writer's life.
	tabRolePollRetries = 5

	// tabHookClaimTimeout bounds one live-hook claim lookup. The tab writer's
	// poll runs once a second, so a slow store must not stall the loop.
	tabHookClaimTimeout = 2 * time.Second
)

// TabHookClaimLookup reports whether a live permission-answer hook invocation
// holds the prompt card with this item id. The hook claims the card before it
// waits and releases the claim on every exit path, so a live claim is the
// signal that the prompt's channel is `hook-permission` rather than `pane`.
type TabHookClaimLookup func(ctx context.Context, itemID string) bool

// attentionHookClaimLookup reads the single-item route's live-claim fields.
// It answers true only for a permission card with a live invocation claim
// (`can_release` true and a non-empty `invocation_id`). Any error is false: a
// failed read must never advertise a channel the board cannot release.
type attentionHookClaimLookup struct {
	baseURL    string
	httpClient *http.Client
}

// NewAttentionHookClaimLookup creates a live-hook claim lookup backed by
// attention-controller's single-item route.
func NewAttentionHookClaimLookup(attentionURL string, httpClient *http.Client) TabHookClaimLookup {
	if httpClient == nil {
		httpClient = http.DefaultClient
	}
	lookup := &attentionHookClaimLookup{baseURL: attentionURL, httpClient: httpClient}
	return lookup.HookHolds
}

// HookHolds reads GET /api/1.0/attention/<itemID> and reports whether a live
// hook invocation holds the card.
func (l *attentionHookClaimLookup) HookHolds(ctx context.Context, itemID string) bool {
	if l == nil || l.baseURL == "" || itemID == "" {
		return false
	}
	lookupCtx, cancel := context.WithTimeout(ctx, tabHookClaimTimeout)
	defer cancel()
	request, err := http.NewRequestWithContext(
		lookupCtx, http.MethodGet,
		l.baseURL+"/api/1.0/attention/"+url.PathEscape(itemID), nil,
	)
	if err != nil {
		return false
	}
	request.Header.Set("Accept", "application/json")
	resp, err := l.httpClient.Do(request)
	if err != nil {
		return false
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return false
	}
	var body struct {
		CanRelease   bool   `json:"can_release"`
		InvocationID string `json:"invocation_id"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&body); err != nil {
		return false
	}
	return body.CanRelease && body.InvocationID != ""
}

// TabRecordBinder mints and binds a record token for a session this daemon did
// not spawn.
type TabRecordBinder func(ctx context.Context, sessionID string) (string, error)

// TabRecordOwner reports whether the writer owns a session's record — i.e. it has
// bound a record token and will post that session's record.
//
// ⚠️ **The heartbeat poster asks this before it skips a tab.** Skipping on the
// registry's `entrypoint` alone would make a tab whose bind failed — during an
// attention-controller outage, or a permanent 401 when the daemon holds no
// spawner token — invisible to BOTH paths: the tab writer posts nothing (no
// token) and the poster stamps nothing (skipped). Asking the writer keeps the
// poster stamping until the bind succeeds, so a tab is never silent.
type TabRecordOwner interface {
	// Owns reports whether the writer has bound a record token for the session,
	// so its record is that session's only published state.
	Owns(sessionID string) bool
}

// TabRecordWriter writes a tab session's observed record from its own hook
// files.
//
// ⚠️ **It is the tab arm of the one writer.** A headless child's record is
// posted from the child's event stream by `child.runRecordPoster`; a tab has no
// stream this process holds, so its record is derived from the tab's own hook
// files instead. Both post the same record to the same route, so there is one
// writer and one answer per session — the decision recorded in
// attention-controller's `docs/session-record.md`.
type TabRecordWriter struct {
	registry   SessionRegistry
	headless   HeadlessSessionLookup
	ledger     LedgerLookup
	hookClaims TabHookClaimLookup
	writer     SessionRecordWriter
	binder     TabRecordBinder
	store      SessionStore
	heartbeat  string
	attention  string
	// spawns is the spawn call's own record of a tab's role and owner, so the
	// first post carries both before the ledger row exists. Nil is the old path.
	spawns TabSpawnDirectory
	// owners resolves a tab's owner from its page stamps, fleet-manager
	// registration and spawn chain. Nil leaves ledger-resolved tabs on the
	// human/operator default.
	owners OwnerResolver

	pollInterval   time.Duration
	adoptInterval  time.Duration
	repostInterval time.Duration

	mutex    sync.Mutex
	sessions map[string]*tabTracked
	// promptKinds caches the transcript prompt classification per close line
	// (`<transcript>|<closeTS>`) so a refresh does not re-read the transcript
	// for the same close.
	promptKinds map[string]TabPromptKind
}

// tabTracked is one adopted tab's in-memory state.
type tabTracked struct {
	// token is the record token this writer posts with. Empty until the bind
	// succeeded.
	token string
	// heartbeatSeen reports whether the activity file has been observed. It is
	// what makes its later absence mean `exited`.
	heartbeatSeen bool
	// signature is the last file signature posted, so the poll re-posts only on
	// a real change.
	signature string
	// record is the last record built from the files under recordSignature. The
	// re-post sends it unchanged when the signature has not moved: the store
	// stamps observed_at on every accepted write, so the record's content is the
	// same and re-reading the hook files (the 256 KB events tail included) would
	// only rebuild it. recordSignature is set together with record, so the pair
	// is always consistent even while a refresh is mid-ledger-lookup.
	record          ObservedRecord
	recordSignature string
	// role is the spawn ledger's role word for this session, empty when the
	// ledger has no row (or the lookup has not run yet).
	role string
	// owner is the record owner resolved alongside the ledger role.
	owner string
	// roleResolved reports whether the ledger lookup has settled the role — a
	// row was read. A lookup error or a 404 leaves it false so the lookup keeps
	// retrying (poll ticks until tabRoleLookupMaxAttempts, then the 30 s repost
	// tick) rather than freezing an empty role for the session's whole life.
	roleResolved bool
	// roleSettled reports whether the record may post without the role: set once
	// the lookup failed or the deferral window is spent. The lookup still
	// retries while roleResolved is false.
	roleSettled bool
	// roleAttempts counts the 404 answers so far.
	roleAttempts int
	// hookItemID is the open permission card's item id whose live-hook claim
	// the writer is watching, empty when no permission prompt is open. The
	// claim status is not part of the hook-file signature, so the poll compares
	// hookHeld against a fresh lookup and refreshes when it moved.
	hookItemID string
	// hookHeld is the last observed live-hook claim answer for hookItemID.
	hookHeld bool
}

// NewTabRecordWriter creates the tab arm's writer.
//
// The intervals default to the constants above; WithTabRecordIntervals overrides
// them so a test can drive the loop without waiting.
func NewTabRecordWriter(
	registry SessionRegistry,
	headless HeadlessSessionLookup,
	writer SessionRecordWriter,
	binder TabRecordBinder,
	heartbeatDir, attentionDir string,
	opts ...TabRecordWriterOption,
) *TabRecordWriter {
	w := &TabRecordWriter{
		registry:       registry,
		headless:       headless,
		writer:         writer,
		binder:         binder,
		heartbeat:      heartbeatDir,
		attention:      attentionDir,
		pollInterval:   DefaultTabPollInterval,
		adoptInterval:  DefaultTabAdoptInterval,
		repostInterval: DefaultTabRepostInterval,
		sessions:       map[string]*tabTracked{},
	}
	for _, opt := range opts {
		opt(w)
	}
	return w
}

// TabRecordWriterOption adjusts the writer at construction.
type TabRecordWriterOption func(*TabRecordWriter)

// WithTabRecordLedger supplies the spawn-ledger lookup the writer reads a
// tab's role from. Without it the record carries no role — the pre-fix
// behaviour — so the wiring is explicit.
func WithTabRecordLedger(lookup LedgerLookup) TabRecordWriterOption {
	return func(w *TabRecordWriter) {
		w.ledger = lookup
	}
}

// WithTabRecordHookClaims supplies the live-hook claim lookup that turns a
// held permission prompt's channel from `pane` to `hook-permission`. Without
// it every tab question posts `pane` — the pre-fix behaviour.
func WithTabRecordHookClaims(lookup TabHookClaimLookup) TabRecordWriterOption {
	return func(w *TabRecordWriter) {
		w.hookClaims = lookup
	}
}

// WithTabSpawnDirectory supplies the spawn call's own record of a tab's role and
// owner, so the first post carries both even when the ledger row does not exist
// yet.
func WithTabSpawnDirectory(directory TabSpawnDirectory) TabRecordWriterOption {
	return func(w *TabRecordWriter) {
		w.spawns = directory
	}
}

// WithTabRecordOwnerResolver supplies the resolver that reads a tab's owner
// from its page stamps, fleet-manager registration and spawn chain.
func WithTabRecordOwnerResolver(resolver OwnerResolver) TabRecordWriterOption {
	return func(w *TabRecordWriter) {
		w.owners = resolver
	}
}

// WithTabRecordIntervals overrides the three cadences.
func WithTabRecordIntervals(poll, adopt, repost time.Duration) TabRecordWriterOption {
	return func(w *TabRecordWriter) {
		if poll > 0 {
			w.pollInterval = poll
		}
		if adopt > 0 {
			w.adoptInterval = adopt
		}
		if repost > 0 {
			w.repostInterval = repost
		}
	}
}

// WithTabRecordStore wires the session store the writer persists a tab's
// current record token into.
//
// ⚠️ Without it the token lives only in memory, so a successor's Adopt posts
// the exited record with the stale token persisted at spawn and the store
// refuses it with 403. Nil is a no-op, which keeps the writer's old behaviour.
func WithTabRecordStore(store SessionStore) TabRecordWriterOption {
	return func(w *TabRecordWriter) {
		w.store = store
	}
}

// persistToken writes the tab's current token and session type into its local
// session record, so a successor's Adopt posts the exited record with the token
// the controller actually bound.
//
// ⚠️ A tab the daemon never spawned has no local record; Update then fails
// with not-exist, which is expected rather than a failure. The in-memory token
// stays current for this process either way.
func (w *TabRecordWriter) persistToken(ctx context.Context, sessionID, token string) {
	if w.store == nil || token == "" {
		return
	}
	err := w.store.Update(ctx, sessionID, func(record *SessionRecord) {
		record.RecordToken = token
		record.SessionType = ObservedSessionTypeFor("tab")
	})
	if err != nil && !stderrors.Is(err, os.ErrNotExist) {
		log.Printf("WARNING: tab session %s record token not persisted: %v", sessionID, err)
	}
}

// Run adopts the live tabs, then polls until ctx is cancelled.
//
// ⚠️ The first adopt runs synchronously before Run returns, so the heartbeat
// poster — started beside this — never stamps a tab whose record this writer
// already owns. A tab that opens later is adopted within one adopt interval.
func (w *TabRecordWriter) Run(ctx context.Context) error {
	w.adopt(ctx)
	poll := time.NewTicker(w.pollInterval)
	defer poll.Stop()
	adopt := time.NewTicker(w.adoptInterval)
	defer adopt.Stop()
	repost := time.NewTicker(w.repostInterval)
	defer repost.Stop()
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-adopt.C:
			w.adopt(ctx)
		case <-poll.C:
			w.poll(ctx)
		case <-repost.C:
			w.repost(ctx)
		}
	}
}

// adopt takes ownership of every live tab the registry lists.
func (w *TabRecordWriter) adopt(ctx context.Context) {
	if w.registry == nil {
		return
	}
	entries, err := w.registry.Live(ctx)
	if err != nil {
		// An unreadable registry is logged and skipped, never fatal: the daemon
		// serves more than this loop.
		log.Printf("WARNING: tab record adoption skipped — the registry could not be read: %v", err)
		return
	}
	for _, entry := range entries {
		if !w.isTab(ctx, entry) {
			continue
		}
		w.ensure(ctx, entry.SessionID)
	}
}

// isTab reports whether the registry entry is an interactive tab this writer
// owns.
//
// ⚠️ The entrypoint is the discriminator, and it is the registry's own word:
// `cli` is an interactive tab, `sdk-cli` is a headless child. A headless child
// is excluded twice over — by the entrypoint, and by the wrapper's own
// `Headless` answer, which catches a headless spawn resumed under a `cli`
// launcher.
//
// ⚠️ A session moved to the background (registry kind `bg`) is still adopted
// here: it registers under the same `cli` entrypoint and keeps the tab hook
// files, so this writer posts its observed-state record. The heartbeat poster
// stamps it anyway (see `heartbeatPoster.round`), because the heartbeat row is
// its liveness channel. Do not exclude kind `bg` here: the heartbeat-only record
// path covers only non-`cli` entrypoints, so excluding it would leave the
// session with no record at all.
func (w *TabRecordWriter) isTab(ctx context.Context, entry RegistryEntry) bool {
	if entry.Entrypoint != "cli" || entry.SessionID == "" {
		return false
	}
	if w.headless != nil && w.headless.Headless(ctx, entry.SessionID) {
		return false
	}
	return true
}

// ensure adopts one tab and posts its record when the files have changed.
//
// ⚠️ It does NOT post on every adopt. Adoption runs every few seconds so a newly
// opened tab is picked up promptly, and posting unconditionally there would turn
// one tab into a write every adopt interval — the 30 s re-post is what keeps an
// unchanged tab fresh, not this.
func (w *TabRecordWriter) ensure(ctx context.Context, sessionID string) {
	w.mutex.Lock()
	tracked, ok := w.sessions[sessionID]
	if !ok {
		tracked = &tabTracked{}
		w.sessions[sessionID] = tracked
	}
	w.mutex.Unlock()
	if tracked.token == "" {
		if w.binder == nil {
			return
		}
		token, err := w.binder(ctx, sessionID)
		if err != nil {
			// A failed bind means the store will refuse the write with 403, so
			// posting would only fill the log. The next adopt retries.
			log.Printf("WARNING: tab session %s record token not bound: %v", sessionID, err)
			return
		}
		w.mutex.Lock()
		tracked.token = token
		w.mutex.Unlock()
		w.persistToken(ctx, sessionID, token)
	}
	signature := w.signature(sessionID)
	w.mutex.Lock()
	changed := tracked.signature != signature
	w.mutex.Unlock()
	if changed {
		w.refresh(ctx, sessionID)
	}
}

// poll re-posts every adopted tab whose hook files changed, retries the ledger
// lookup of a tab whose role is not yet resolved, and refreshes a tab whose
// open permission prompt's live-hook claim changed.
func (w *TabRecordWriter) poll(ctx context.Context) {
	for _, sessionID := range w.trackedIDs() {
		signature := w.signature(sessionID)
		w.mutex.Lock()
		tracked := w.sessions[sessionID]
		changed := tracked != nil && tracked.signature != signature
		unresolved := tracked != nil && tracked.token != "" && !tracked.roleResolved &&
			tracked.roleAttempts < tabRolePollRetries
		hookItemID, hookHeld := "", false
		if tracked != nil {
			hookItemID, hookHeld = tracked.hookItemID, tracked.hookHeld
		}
		w.mutex.Unlock()
		if changed {
			w.refresh(ctx, sessionID)
			continue
		}
		if hookItemID != "" && w.hookClaims != nil &&
			w.hookClaims(ctx, hookItemID) != hookHeld {
			w.refresh(ctx, sessionID)
			continue
		}
		if unresolved && w.ledger != nil {
			w.retryRole(ctx, sessionID)
		}
	}
}

// hookClaimFor reports the open permission card's item id and whether a live
// hook invocation holds it. Every non-permission question — and every tab with
// no lookup wired — answers an empty id and false, so the channel stays `pane`.
func (w *TabRecordWriter) hookClaimFor(
	ctx context.Context,
	state tabHookState,
	question *TabQuestionState,
) (string, bool) {
	if w.hookClaims == nil {
		return "", false
	}
	open := state.open
	if question != nil && question.Found {
		open = question.Open
	}
	if open == nil || open.Kind != "permission" || open.ItemID == "" {
		return "", false
	}
	return open.ItemID, w.hookClaims(ctx, open.ItemID)
}

// retryRole re-reads the spawn ledger for a tab whose role is not yet resolved.
//
// It is what makes the lookup retry run at the poll cadence (~1 s) instead of
// the 30 s repost tick, without re-posting the record on every tick: a record
// already posted with the unresolved role stays as it is until the lookup
// answers, and only then is it refreshed with the resolved role. Every failed
// lookup — 404 or error — counts against the poll retry budget, so a failing
// store costs at most tabRolePollRetries serialized lookups before the 30 s
// repost tick takes over.
func (w *TabRecordWriter) retryRole(ctx context.Context, sessionID string) {
	w.mutex.Lock()
	tracked := w.sessions[sessionID]
	w.mutex.Unlock()
	if tracked == nil || tracked.token == "" || tracked.roleResolved ||
		tracked.roleAttempts >= tabRolePollRetries {
		return
	}
	lookupCtx, cancel := context.WithTimeout(ctx, tabRoleLookupTimeout)
	row, err := w.ledger.Lookup(lookupCtx, sessionID)
	cancel()
	if err != nil {
		log.Printf("WARNING: tab session %s ledger role lookup failed: %v", sessionID, err)
	}
	w.mutex.Lock()
	if err == nil && row != nil {
		tracked.roleResolved = true
		tracked.role = row.Role
		// Drop any owner already resolved for another role (the hand-opened
		// `operator` default): the refresh below resolves the owner for the
		// ledger's role, so a spawned manager/worker tab is not recorded as
		// operator-owned for its whole life.
		tracked.owner = ""
	} else if tracked.roleAttempts < tabRoleLookupMaxAttempts {
		// The poll retries stop at tabRolePollRetries; the 30 s repost tick
		// keeps retrying afterwards, so a late ledger row still resolves the
		// role instead of freezing it empty.
		tracked.roleAttempts++
	}
	resolved := err == nil && row != nil
	w.mutex.Unlock()
	if resolved {
		w.refresh(ctx, sessionID)
	}
}

// repost refreshes every live adopted tab, and drops the ones whose process is
// gone.
//
// ⚠️ A dead tab is DROPPED, not posted `exited`. The store stamps `observed_at`
// on every write, so a post at the moment of death would keep the record live
// for another full window; dropping it lets the record age out and read stale,
// which is the honest answer for a session killed without a SessionEnd. The
// SessionEnd path is different: the hook removes the activity file while the
// process is still alive, and that is what the poll turns into `exited`.
func (w *TabRecordWriter) repost(ctx context.Context) {
	if w.registry == nil {
		return
	}
	entries, err := w.registry.Live(ctx)
	if err != nil {
		log.Printf("WARNING: tab record repost skipped — the registry could not be read: %v", err)
		return
	}
	live := make(map[string]bool, len(entries))
	for _, entry := range entries {
		live[entry.SessionID] = true
	}
	for _, sessionID := range w.trackedIDs() {
		if !live[sessionID] {
			w.mutex.Lock()
			delete(w.sessions, sessionID)
			w.mutex.Unlock()
			continue
		}
		w.repostOne(ctx, sessionID)
	}
}

// repostOne re-posts one live tab's record.
//
// When the hook files have not changed since the last refresh (the signature
// still matches the record built under it) the cached record is re-posted: the
// store stamps observed_at on every accepted write, so re-reading the three hook
// files — including the 256 KB events tail — would only rebuild the identical
// record. The identity is still re-resolved on that path: a manager promotion or
// a late owner resolution is not a hook-file change. A moved signature, a
// missing record, an unresolved ledger role or an unresolved owner still goes
// through refresh.
func (w *TabRecordWriter) repostOne(ctx context.Context, sessionID string) {
	signature := w.signature(sessionID)
	w.mutex.Lock()
	tracked := w.sessions[sessionID]
	hookItemID, hookHeld := "", false
	if tracked != nil {
		hookItemID, hookHeld = tracked.hookItemID, tracked.hookHeld
	}
	cached := tracked != nil &&
		tracked.token != "" &&
		tracked.recordSignature == signature &&
		tracked.record.SessionID == sessionID &&
		(tracked.roleResolved || w.ledger == nil) &&
		(tracked.owner != "" || w.ledger == nil)
	var token string
	var record ObservedRecord
	var role, owner string
	var roleResolved bool
	if cached {
		token, record = tracked.token, tracked.record
		role, owner, roleResolved = tracked.role, tracked.owner, tracked.roleResolved
	}
	w.mutex.Unlock()
	if cached && hookItemID != "" && w.hookClaims != nil &&
		w.hookClaims(ctx, hookItemID) != hookHeld {
		cached = false
	}
	if !cached {
		w.refresh(ctx, sessionID)
		return
	}
	role, owner, pending := w.resolveTabIdentity(ctx, sessionID, tracked, role, owner, roleResolved)
	if !pending && (ObservedRoleFor(role) != record.Role || owner != record.Owner) {
		record.Role = ObservedRoleFor(role)
		record.Owner = owner
		w.mutex.Lock()
		tracked.record = record
		tracked.owner = owner
		w.mutex.Unlock()
	}
	if err := w.writer.Post(ctx, token, record); err != nil {
		if stderrors.Is(err, ErrNotSessionWriter) {
			w.rebind(ctx, sessionID, err, record)
			return
		}
		log.Printf("WARNING: tab session %s record repost failed: %v", sessionID, err)
	}
}

// trackedIDs returns the adopted session ids.
func (w *TabRecordWriter) trackedIDs() []string {
	w.mutex.Lock()
	defer w.mutex.Unlock()
	ids := make([]string, 0, len(w.sessions))
	for sessionID := range w.sessions {
		ids = append(ids, sessionID)
	}
	return ids
}

// Owns reports whether this writer has bound a record token for the session.
//
// A session is owned only once its bind SUCCEEDED: a failed bind leaves it
// unowned, so the heartbeat poster keeps stamping it rather than leaving it
// invisible to both paths. See TabRecordOwner.
func (w *TabRecordWriter) Owns(sessionID string) bool {
	w.mutex.Lock()
	defer w.mutex.Unlock()
	tracked, ok := w.sessions[sessionID]
	return ok && tracked.token != ""
}

// refresh reads the hook files, derives the record and posts it.
func (w *TabRecordWriter) refresh(ctx context.Context, sessionID string) {
	w.mutex.Lock()
	tracked := w.sessions[sessionID]
	w.mutex.Unlock()
	if tracked == nil || tracked.token == "" {
		return
	}
	state := w.readTabHookState(sessionID)
	question := ReadTabQuestionState(w.attention, sessionID, w.promptKindFunc(ctx, sessionID))
	hookItemID, hookHeld := w.hookClaimFor(ctx, state, &question)

	w.mutex.Lock()
	wasTracked := tracked.heartbeatSeen
	if state.hasHeartbeat {
		tracked.heartbeatSeen = true
	}
	tracked.hookItemID = hookItemID
	tracked.hookHeld = hookHeld
	// tracked.signature is recorded only with the record below, never before
	// the ledger lookup: while the role is pending the poll must still see the
	// tab as changed and retry the lookup on its next 1 s tick, not wait for
	// the 30 s repost tick (which would stretch the 404 retry window to ~10
	// minutes and suppress the record for up to 30 s).
	token := tracked.token
	role := tracked.role
	owner := tracked.owner
	roleResolved := tracked.roleResolved
	w.mutex.Unlock()

	var rolePending bool
	role, owner, rolePending = w.resolveTabIdentity(ctx, sessionID, tracked, role, owner, roleResolved)

	record := BuildTabObservedRecord(sessionID, TabRecordInputs{
		Heartbeat:  state.heartbeat,
		Open:       state.open,
		Close:      state.close,
		WasTracked: wasTracked,
		Role:       role,
		Owner:      owner,
		Question:   &question,
		HookHeld:   hookHeld,
	})
	if rolePending {
		// Defer the first post one poll tick (tabRoleDeferAttempts): neither the
		// signature nor the record signature is recorded, so the 1 s poll sees
		// the tab as changed and re-enters refresh. rolePending is only ever true
		// on the very first lookup, before any heartbeat has been seen, so the
		// record cannot be an exited one here and no exit record can be lost.
		return
	}
	w.mutex.Lock()
	tracked.record = record
	tracked.signature = state.signature
	tracked.recordSignature = state.signature
	w.mutex.Unlock()
	if err := w.writer.Post(ctx, token, record); err != nil {
		if stderrors.Is(err, ErrNotSessionWriter) {
			w.rebind(ctx, sessionID, err, record)
			return
		}
		log.Printf("WARNING: tab session %s record post failed: %v", sessionID, err)
	}
}

// resolveTabIdentity decides the role and owner a tab's record carries.
//
// A manager by a goal/topic page stamp or a fleet-manager registration wins:
// a running tab can become a manager after its start (the `aceb9457` case), and
// its record must say so. Next comes the spawn call's own record, so a tab this
// daemon spawned carries both fields in its first post even while its ledger row
// does not exist yet. Then the spawn ledger. A tab with no ledger row and no
// spawn record is a hand-opened tab — a session no manager spawned — and reads
// `worker` / `operator` from its first post.
//
// It also owns the ledger deferral: a 404 on the first lookup returns pending so
// refresh holds the first post for tabRoleDeferAttempts poll ticks while the
// spawn's ledger write is in flight; a 404 past that window is a hand-opened tab
// and the record posts `worker` / `operator`, while the lookup keeps retrying
// (poll ticks until tabRolePollRetries, then the 30 s repost tick) so a late
// ledger row still replaces the default with the ledger's role and owner. A
// failed lookup (a store outage) is not a 404: it posts with the unresolved
// role and retries, never mislabelling the tab as hand-opened.
func (w *TabRecordWriter) resolveTabIdentity(
	ctx context.Context,
	sessionID string,
	tracked *tabTracked,
	role, owner string,
	roleResolved bool,
) (string, string, bool) {
	managerLookupFailed := false
	if w.owners != nil {
		ownerCtx, cancel := context.WithTimeout(ctx, tabOwnerLookupTimeout)
		managerOwner, ok, err := w.owners.ManagerOwner(ownerCtx, sessionID)
		cancel()
		if err != nil {
			// A vault-api read error is "cannot tell", not "not a manager": retry
			// on the next refresh rather than letting the fallbacks below post a
			// manager tab as worker/operator during a vault outage.
			managerLookupFailed = true
			log.Printf("WARNING: tab session %s manager owner lookup failed: %v", sessionID, err)
		} else if ok {
			w.mutex.Lock()
			tracked.owner = managerOwner
			w.mutex.Unlock()
			return RoleManager, managerOwner, false
		}
	}
	if w.spawns != nil {
		if spawnRole, spawnOwner, ok := w.spawns.Lookup(sessionID); ok {
			if spawnOwner == "" && w.owners != nil {
				ownerCtx, cancel := context.WithTimeout(ctx, tabOwnerLookupTimeout)
				spawnOwner = w.owners.ResolveOwner(ownerCtx, sessionID)
				cancel()
			}
			w.mutex.Lock()
			tracked.owner = spawnOwner
			w.mutex.Unlock()
			return spawnRole, spawnOwner, false
		}
	}
	lookupFailed := false
	rolePending := false
	if !roleResolved && w.ledger != nil {
		lookupCtx, cancel := context.WithTimeout(ctx, tabRoleLookupTimeout)
		row, err := w.ledger.Lookup(lookupCtx, sessionID)
		cancel()
		if err != nil {
			// Logged and retried on the next refresh: a store outage must not
			// freeze the session's role for its whole life. While the lookup
			// fails the record omits role and owner rather than mislabelling a
			// spawned tab as a hand-opened one.
			lookupFailed = true
			log.Printf("WARNING: tab session %s ledger role lookup failed: %v", sessionID, err)
		}
		var resolvedOwner string
		if err == nil && row != nil {
			resolvedOwner = w.ownerForRole(ctx, sessionID, row.Role)
		}
		w.mutex.Lock()
		switch {
		case err != nil:
			// A failed lookup is not a 404: it does not hold the post, and the
			// record is posted with the unresolved role, as it was before the
			// deferral — an outage must not suppress the record. It counts
			// against the poll retry budget so a failing store costs a bounded
			// number of lookups.
			tracked.roleSettled = true
			if tracked.roleAttempts < tabRoleLookupMaxAttempts {
				tracked.roleAttempts++
			}
		case row != nil:
			tracked.roleResolved = true
			tracked.roleSettled = true
			tracked.role = row.Role
			tracked.owner = resolvedOwner
		default:
			// A 404 right after adoption is the spawn's ledger write still in
			// flight (the tab registers before its row is posted). In the
			// measured case (2026-12-24 08:45:24Z) the writer's first lookup
			// returned 404 and the spawn's ledger POST landed in the same second;
			// the next refresh that saw it came 6 s later, and the comparison
			// pass at 08:45:27Z counted ledger.role on the role-less record.
			// Holding the first post for tabRoleDeferAttempts poll ticks lets the
			// next tick find the row already POSTed; a 404 past that window is a
			// hand-opened tab (no ledger row) and posts the `worker` / `operator`
			// default below, while the lookup keeps retrying (poll ticks until
			// tabRolePollRetries, then the 30 s repost tick) so a late ledger row
			// still replaces the default with the ledger's role and owner.
			if tracked.roleAttempts < tabRoleLookupMaxAttempts {
				tracked.roleAttempts++
			}
			if tracked.roleAttempts > tabRoleDeferAttempts {
				tracked.roleSettled = true
			} else {
				rolePending = true
			}
			// Once the retry window is spent the lookup stops: the default is
			// final and the cached re-post path takes over.
			if tracked.roleAttempts >= tabRoleLookupMaxAttempts {
				tracked.roleResolved = true
			}
		}
		role = tracked.role
		owner = tracked.owner
		roleResolved = tracked.roleResolved
		w.mutex.Unlock()
	}
	if role == "" {
		if rolePending {
			return "", "", true
		}
		if managerLookupFailed || (w.ledger != nil && lookupFailed) {
			// The manager lookup failed (a vault-api outage) or the ledger lookup
			// failed: "cannot tell", not "not a manager" and not "no ledger row".
			// Omit both fields and retry rather than mislabelling a spawned or
			// manager tab as hand-opened; the spawn directory above already covers
			// tabs this daemon spawned.
			return "", "", false
		}
		// No ledger row past the deferral window (or no ledger wired): a
		// hand-opened tab — a session no manager spawned
		// (`docs/session-record.md` § The vocabulary). roleResolved stays false
		// so the lookup keeps retrying and a late ledger row still replaces this
		// default.
		w.mutex.Lock()
		tracked.owner = ObservedOwnerOperator
		w.mutex.Unlock()
		return RoleHuman, ObservedOwnerOperator, false
	}
	if owner == "" {
		owner = w.ownerForRole(ctx, sessionID, role)
		w.mutex.Lock()
		tracked.owner = owner
		w.mutex.Unlock()
	}
	return role, owner, false
}

// ownerForRole maps a ledger role to the record owner: a human tab is the
// operator's own workspace, any other role walks the owner chain.
func (w *TabRecordWriter) ownerForRole(
	ctx context.Context,
	sessionID, role string,
) string {
	if role == RoleHuman {
		return ObservedOwnerOperator
	}
	if w.owners != nil {
		ownerCtx, cancel := context.WithTimeout(ctx, tabOwnerLookupTimeout)
		defer cancel()
		return w.owners.ResolveOwner(ownerCtx, sessionID)
	}
	return ObservedOwnerFleet
}

// rebind replaces a token the store refused (403) with a fresh one and re-posts.
//
// ⚠️ A 403 means the binding this writer holds was replaced — another daemon or
// a re-registration minted a new token for the same session. Retrying the old
// token can never succeed, and waiting for a daemon restart left the session
// refused for its whole life (measured: `f196f0e1` 42 refusal lines over 32
// minutes, `5537e816` 164 over 4.5 hours, both healed only by a restart).
// Re-binding here heals it on the next post instead.
func (w *TabRecordWriter) rebind(
	ctx context.Context,
	sessionID string,
	refusal error,
	record ObservedRecord,
) {
	log.Printf(
		"WARNING: tab session %s record post refused (403): %v — re-binding token",
		sessionID, refusal,
	)
	if w.binder == nil {
		return
	}
	token, err := w.binder(ctx, sessionID)
	if err != nil {
		log.Printf("WARNING: tab session %s record token re-bind failed: %v", sessionID, err)
		return
	}
	w.mutex.Lock()
	if tracked := w.sessions[sessionID]; tracked != nil {
		tracked.token = token
	}
	w.mutex.Unlock()
	w.persistToken(ctx, sessionID, token)
	log.Printf("tab session %s record token re-bound after 403 refusal", sessionID)
	if err := w.writer.Post(ctx, token, record); err != nil {
		log.Printf("WARNING: tab session %s record post failed after re-bind: %v", sessionID, err)
	}
}

// tabRecordReadAttempts bounds the re-read when a hook file changes during the
// read. A file that keeps changing is left to the next poll: the stored signature
// then predates the read, so the poll sees the difference and re-posts.
const tabRecordReadAttempts = 3

// tabHookState is one read of a tab's hook files, with the signature that
// describes the state it was read from.
type tabHookState struct {
	heartbeat    *TabHeartbeat
	hasHeartbeat bool
	open         *TabOpenItem
	close        *TabCloseLine
	signature    string
}

// tabHookRead reads a tab's three hook files.
type tabHookRead func() (
	heartbeat *TabHeartbeat, hasHeartbeat bool, open *TabOpenItem, closeLine *TabCloseLine,
)

// readStableTabHookState reads the hook files under a signature that brackets the
// read.
//
// ⚠️ **The signature brackets the read, and that ordering is the fix.** It is
// taken before the files are read and again after; if a hook wrote a file during
// the read, the read is repeated, so the posted record and the stored signature
// describe the same state. Taking the signature only after the read folded a
// write that landed between the heartbeat read and the stat into the stored
// signature while leaving it out of the record, and the record then stayed stale
// until the 30 s re-post.
func readStableTabHookState(signature func() string, read tabHookRead) tabHookState {
	var state tabHookState
	for attempt := 0; attempt < tabRecordReadAttempts; attempt++ {
		before := signature()
		heartbeat, hasHeartbeat, open, closeLine := read()
		state = tabHookState{
			heartbeat:    heartbeat,
			hasHeartbeat: hasHeartbeat,
			open:         open,
			close:        closeLine,
			signature:    before,
		}
		if signature() == before {
			return state
		}
	}
	return state
}

// readTabHookState reads this tab's hook files under a stable signature.
func (w *TabRecordWriter) readTabHookState(sessionID string) tabHookState {
	return readStableTabHookState(
		func() string { return w.signature(sessionID) },
		func() (*TabHeartbeat, bool, *TabOpenItem, *TabCloseLine) {
			heartbeat, hasHeartbeat := ReadTabHeartbeat(w.heartbeat, sessionID)
			open, _ := ReadTabOpenItem(w.attention, sessionID)
			closeLine, _ := ReadTabLastClose(w.attention, sessionID)
			return heartbeat, hasHeartbeat, open, closeLine
		},
	)
}

// signature renders the three hook files' existence, size and mtime so a change
// is detected without parsing them.
func (w *TabRecordWriter) signature(sessionID string) string {
	paths := []string{
		filepath.Join(w.heartbeat, sessionID+tabHeartbeatSuffix),
		filepath.Join(w.attention, sessionID+tabOpenSuffix),
		filepath.Join(w.attention, sessionID+tabEventsSuffix),
	}
	var builder bytes.Buffer
	for _, path := range paths {
		info, err := os.Stat(path)
		if err != nil {
			builder.WriteString("absent;")
			continue
		}
		builder.WriteString(path)
		builder.WriteByte(':')
		builder.WriteString(strconv.FormatInt(info.Size(), 10))
		builder.WriteByte(':')
		builder.WriteString(strconv.FormatInt(info.ModTime().UnixNano(), 10))
		builder.WriteByte(';')
	}
	return builder.String()
}

// BindTabRecordToken mints a token for a tab the daemon did not spawn and binds
// it at the controller.
//
// ⚠️ It returns the status as an error on a non-200, unlike `registerChildToken`,
// which logs and returns nil: the tab writer needs to know the bind failed so it
// does not post into a guaranteed 403.
func BindTabRecordToken(ctx context.Context, attentionURL, sessionID string) (string, error) {
	token, err := mintChildToken()
	if err != nil {
		return "", errors.Wrapf(ctx, err, "mint tab record token failed")
	}
	if err := registerTabRecordToken(ctx, attentionURL, sessionID, token); err != nil {
		return "", err
	}
	return token, nil
}

// registerTabRecordToken binds a token to a session.
func registerTabRecordToken(ctx context.Context, attentionURL, sessionID, token string) error {
	if attentionURL == "" {
		return errors.New(ctx, "no attention-controller endpoint configured")
	}
	body, err := json.Marshal(map[string]string{"session_id": sessionID, "token": token})
	if err != nil {
		return errors.Wrapf(ctx, err, "marshal tab record token failed")
	}
	ctx, cancel := context.WithTimeout(ctx, childTokenRegistrationTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(
		ctx, http.MethodPost, attentionURL+childTokenPath, bytes.NewReader(body),
	)
	if err != nil {
		return errors.Wrapf(ctx, err, "build tab record token request failed")
	}
	req.Header.Set("Content-Type", "application/json")
	// ⚠️ Without this header the controller answers 401 and the binding never
	// happens, which then refuses every record write for the session with 403.
	if spawnerToken := os.Getenv(SpawnerTokenEnv); spawnerToken != "" {
		req.Header.Set(SpawnerTokenHeader, spawnerToken)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return errors.Wrapf(ctx, err, "bind tab record token failed")
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return errors.Errorf(
			ctx, "tab record token registration answered %d for session %s",
			resp.StatusCode, sessionID,
		)
	}
	return nil
}
