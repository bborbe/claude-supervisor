// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"bytes"
	"context"
	"encoding/json"
	"log"
	"net/http"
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
	// changed" into a record within the contract's two-second bound.
	DefaultTabPollInterval = 500 * time.Millisecond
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
)

// TabRecordBinder mints and binds a record token for a session this daemon did
// not spawn.
type TabRecordBinder func(ctx context.Context, sessionID string) (string, error)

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
	registry  SessionRegistry
	headless  HeadlessSessionLookup
	writer    SessionRecordWriter
	binder    TabRecordBinder
	heartbeat string
	attention string

	pollInterval   time.Duration
	adoptInterval  time.Duration
	repostInterval time.Duration

	mutex    sync.Mutex
	sessions map[string]*tabTracked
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
	}
	signature := w.signature(sessionID)
	w.mutex.Lock()
	changed := tracked.signature != signature
	w.mutex.Unlock()
	if changed {
		w.refresh(ctx, sessionID)
	}
}

// poll re-posts every adopted tab whose hook files changed.
func (w *TabRecordWriter) poll(ctx context.Context) {
	for _, sessionID := range w.trackedIDs() {
		signature := w.signature(sessionID)
		w.mutex.Lock()
		tracked := w.sessions[sessionID]
		changed := tracked != nil && tracked.signature != signature
		w.mutex.Unlock()
		if changed {
			w.refresh(ctx, sessionID)
		}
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
		w.refresh(ctx, sessionID)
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

// refresh reads the hook files, derives the record and posts it.
func (w *TabRecordWriter) refresh(ctx context.Context, sessionID string) {
	w.mutex.Lock()
	tracked := w.sessions[sessionID]
	w.mutex.Unlock()
	if tracked == nil || tracked.token == "" {
		return
	}
	heartbeat, hasHeartbeat := ReadTabHeartbeat(w.heartbeat, sessionID)
	open, _ := ReadTabOpenItem(w.attention, sessionID)
	closeLine, _ := ReadTabLastClose(w.attention, sessionID)
	signature := w.signature(sessionID)

	w.mutex.Lock()
	wasTracked := tracked.heartbeatSeen
	if hasHeartbeat {
		tracked.heartbeatSeen = true
	}
	tracked.signature = signature
	token := tracked.token
	w.mutex.Unlock()

	record := BuildTabObservedRecord(sessionID, TabRecordInputs{
		Heartbeat:  heartbeat,
		Open:       open,
		Close:      closeLine,
		WasTracked: wasTracked,
	})
	if err := w.writer.Post(ctx, token, record); err != nil {
		log.Printf("WARNING: tab session %s record post failed: %v", sessionID, err)
	}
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
