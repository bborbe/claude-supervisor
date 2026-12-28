// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package sweepgate

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/bborbe/claude-supervisor/pkg/wnmsurface"
)

const (
	// heartbeatTTLSeconds mirrors the supervisor server's HEARTBEAT_TTL_MS.
	heartbeatTTLSeconds = 60
	// storeTimeout bounds the attention-store HTTP read. It is short: the store
	// is the primary source but an unreachable one must fall through quickly.
	storeTimeout = 3 * time.Second
)

// kindFromMechanism maps a store mechanism to the feed's `kind`.
var kindFromMechanism = map[string]string{
	"permission": "permission",
	"message":    "question",
}

// taskLinkRe matches the anchored-task link a closer renders.
var taskLinkRe = regexp.MustCompile(`📌 Task: \[[^\]]*\]\(obsidian://open\?vault=[^&]+&file=([^)]+)\)`)

// taskStatusFromCloser is the reference's `task_status_from_closer`: the `status:`
// of the vault task the record's closer names.
//
// "" when there is no anchor or the page is not on disk, which keeps the record an
// open gate rather than suppressing it. The reference reads the live transcript and
// scans every vault; this reads the cached Detail and the configured vault, the two
// inputs this package holds.
func taskStatusFromCloser(ctx context.Context, cfg Config) func(FeedRecord) string {
	// ⚠️ The status comes from the index, not from a page read. The rows are
	// listed ONCE per card build and cached here: this closure is called once per
	// feed record, and a per-record read would put the filesystem back on the hot
	// path the whole conversion removed.
	var (
		once     sync.Once
		statuses map[string]string
	)
	load := func() {
		statuses = map[string]string{}
		if cfg.Tasks == nil || cfg.Vault == "" {
			return
		}
		rows, err := cfg.Tasks.ListTasks(ctx, cfg.Vault)
		if err != nil {
			return
		}
		for _, task := range rows {
			statuses[task.Name] = task.Status
		}
	}
	return func(rec FeedRecord) string {
		if cfg.Vault == "" {
			return ""
		}
		m := taskLinkRe.FindStringSubmatch(rec.Detail)
		if m == nil {
			return ""
		}
		rel, err := url.PathUnescape(m[1])
		if err != nil {
			return ""
		}
		once.Do(load)
		return statuses[path.Base(rel)]
	}
}

// RegistryRecord is one session registry entry.
type RegistryRecord struct {
	PID    int
	Status string
	Name   string
	Alive  bool
	// Cwd is the directory the session runs in, "" when the record carries none.
	Cwd string
}

// ReadRegistry reads `<dir>/*.json` into a session-id keyed map.
//
// A malformed record reads as no record, never as a fatal error: an unreadable
// record must never stop a tick.
func ReadRegistry(ctx context.Context, dir string) (map[string]RegistryRecord, error) {
	out := map[string]RegistryRecord{}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return out, nil
	}
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".json") {
			continue
		}
		raw, err := os.ReadFile(filepath.Join(dir, entry.Name()))
		if err != nil {
			continue
		}
		var record struct {
			SessionID string `json:"sessionId"`
			PID       int    `json:"pid"`
			Status    string `json:"status"`
			Name      string `json:"name"`
			Cwd       string `json:"cwd"`
		}
		if err := json.Unmarshal(raw, &record); err != nil {
			continue
		}
		if record.SessionID == "" {
			continue
		}
		out[record.SessionID] = RegistryRecord{
			PID:    record.PID,
			Status: record.Status,
			Name:   record.Name,
			Alive:  record.PID > 0 && processAlive(record.PID),
			Cwd:    record.Cwd,
		}
	}
	return out, nil
}

// HeartbeatLive reports whether a session's heartbeat stamp is fresh.
//
// The verdict is the stamp's AGE against the TTL, never the file's existence: a
// killed server never clears its stamps, so existence would report a dead worker
// live. A missing file is (false, true); any other stat error is (false, false),
// which means "could not read", never "not live".
func HeartbeatLive(ctx context.Context, dir, sessionID string, now time.Time) (bool, bool) {
	return readHeartbeatFact(dir, sessionID).live(now)
}

// FeedRecord is one attention-feed record, from any of the three sources.
//
// A record read from the event-log fold carries Detail only when a consumer
// renders it — a raised gate, an idle record, or a Stop record (see
// compactRecord). Every other record's Detail is empty; read the fields a
// consumer actually uses (ItemID, SessionID, Kind, Event, State).
type FeedRecord struct {
	SessionID string  `json:"session_id"`
	ItemID    string  `json:"item_id"`
	Kind      string  `json:"kind"`
	State     string  `json:"state"`
	Event     string  `json:"event"`
	Detail    string  `json:"detail"`
	Mechanism string  `json:"mechanism"`
	Replayed  bool    `json:"replayed"`
	TS        float64 `json:"ts"`
	// Pane is the pane the item was raised from, "" when the event carried none.
	// It is carried so a jump link can prefer the pane the sweep itself resolved
	// over a title match — the order the reference's `pane_for` uses.
	Pane string `json:"pane"`
}

// storeItem is one item the attention store returns.
type storeItem struct {
	ItemID          string  `json:"item_id"`
	DedupKey        string  `json:"dedup_key"`
	ProducerID      string  `json:"producer_id"`
	AnswerMechanism string  `json:"answer_mechanism"`
	Payload         string  `json:"payload"`
	State           string  `json:"state"`
	CreatedAt       float64 `json:"created_at"`
}

// eventLine is one `<sid>.events.jsonl` line.
type eventLine struct {
	Type      string  `json:"type"`
	ItemID    string  `json:"item_id"`
	SessionID string  `json:"session_id"`
	Kind      string  `json:"kind"`
	Event     string  `json:"event"`
	Detail    string  `json:"detail"`
	TS        float64 `json:"ts"`
	Pane      PaneRef `json:"pane"`
}

// PaneRef is an attention record's `pane` field.
//
// The event log writes it as a string (`"pane": "11"`), an older producer wrote a
// number, and both mean the same pane id — so both parse to the string a pane map
// is keyed by, exactly as the Python's `str(rec["pane"])` does.
type PaneRef string

// UnmarshalJSON accepts a JSON string or number.
func (p *PaneRef) UnmarshalJSON(raw []byte) error {
	text := strings.TrimSpace(string(raw))
	if text == "null" || text == "" {
		*p = ""
		return nil
	}
	if strings.HasPrefix(text, `"`) {
		var value string
		if err := json.Unmarshal(raw, &value); err != nil {
			return err
		}
		*p = PaneRef(value)
		return nil
	}
	var value json.Number
	if err := json.Unmarshal(raw, &value); err != nil {
		return err
	}
	*p = PaneRef(value.String())
	return nil
}

// ReadFeed reads the feed from the reference's three sources, in its order.
//
// The attention store is primary and WINS when it answers; `<sid>.events.jsonl` is
// the fallback, every record stamped Replayed; `<sid>.needs.json` is merged LAST
// and only for sessions the primary did not cover. An unreachable store is not an
// error: it falls through to the event log.
func ReadFeed(ctx context.Context, cfg Config, now time.Time) (map[string]FeedRecord, error) {
	feed, _, err := ReadFeedRecords(ctx, cfg, now)
	return feed, err
}

// ReadFeedRecords is ReadFeed plus every record it considered, before the
// one-per-session collapse.
//
// The reference derives its open-pane set from that full list, not from the
// collapsed feed, so a caller building a GateContext needs the same population —
// otherwise a pane whose gate record lost the collapse is invisible to
// names_peer_gate.
func ReadFeedRecords(
	ctx context.Context,
	cfg Config,
	now time.Time,
) (map[string]FeedRecord, []FeedRecord, error) {
	out, all, _, err := readFeedRecordsWithEvents(ctx, cfg, now)
	return out, all, err
}

// readFeedRecordsWithEvents is ReadFeedRecords plus the event-log fold it
// already read, so a caller that needs the Stop records (NewestStopRecords)
// reuses that fold instead of folding the directory a second time.
func readFeedRecordsWithEvents(
	ctx context.Context,
	cfg Config,
	now time.Time,
) (map[string]FeedRecord, []FeedRecord, []FeedRecord, error) {
	events := cfg.eventLogItems()
	index := cfg.eventIndexFor(events)
	out := map[string]FeedRecord{}
	covered := map[string]bool{}

	items, ok := storeItemsFor(ctx, cfg)
	kept := make([]FeedRecord, 0, len(items))
	if ok {
		for _, item := range items {
			rec, keep := normalizeStoreItem(item, index)
			if !keep {
				continue
			}
			kept = append(kept, rec)
			keepRecord(ctx, out, rec)
			covered[rec.SessionID] = true
		}
		for _, rec := range events {
			if rec.Kind == "idle" {
				keepRecord(ctx, out, rec)
			}
		}
	} else {
		for _, rec := range events {
			rec.Replayed = true
			keepRecord(ctx, out, rec)
			covered[rec.SessionID] = true
		}
	}
	// The legacy needs are merged BEFORE the slice is made, so the slice is
	// sized for the records it ends up holding: appending them after a slice
	// sized exactly to len(events) reallocated the whole 24 MB slice (measured
	// 30.45 MB of a 150 s profile, 2026-12-21).
	legacy := mergeLegacyNeeds(ctx, cfg, out, covered)
	all := make([]FeedRecord, 0, len(events)+len(legacy))
	if ok {
		all = append(all, kept...)
		for _, rec := range events {
			if rec.Kind == "idle" {
				all = append(all, rec)
			}
		}
	} else {
		for _, rec := range events {
			rec.Replayed = true
			all = append(all, rec)
		}
	}
	all = append(all, legacy...)
	return out, all, events, nil
}

// storeItems reads the attention store. Only a 200 is a read; every failure is
// "unreachable", which the caller turns into the event-log fallback.
func storeItems(ctx context.Context, storeURL string) ([]storeItem, bool) {
	if storeURL == "" {
		return nil, false
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodGet,
		strings.TrimRight(storeURL, "/")+"/api/1.0/attention", nil)
	if err != nil {
		return nil, false
	}
	request.Header.Set("Accept", "application/json")
	client := &http.Client{Timeout: storeTimeout}
	resp, err := client.Do(request)
	if err != nil {
		return nil, false
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return nil, false
	}
	var items []storeItem
	if err := json.NewDecoder(resp.Body).Decode(&items); err != nil {
		return nil, false
	}
	return items, true
}

// normalizeStoreItem turns one store item into the record shape is_open_gate
// reads. It returns false for an item whose mechanism has no kind.
func normalizeStoreItem(item storeItem, events *eventIndex) (FeedRecord, bool) {
	kind, ok := kindFromMechanism[item.AnswerMechanism]
	if !ok {
		return FeedRecord{}, false
	}
	itemID := item.DedupKey
	if itemID == "" {
		itemID = item.ItemID
	}
	rec := FeedRecord{
		ItemID:    itemID,
		SessionID: item.ProducerID,
		Kind:      kind,
		Detail:    item.Payload,
		State:     "answered",
		Mechanism: item.AnswerMechanism,
		TS:        item.CreatedAt,
	}
	if item.State == "open" {
		rec.State = "open"
	}
	if event, ok := events.lookup(itemID); ok {
		rec.Event = event.Event
		// The store has no room for a pane, so it comes from the joined event
		// exactly as the Python's normalize_store_item takes it.
		rec.Pane = event.Pane
	}
	return rec, true
}

// logItems folds every `<sid>.events.jsonl` into its currently-open items.
//
// An item is open when its item_id has an `open` line and no matching `close`.
// A malformed line is skipped, and only bytes up to the last newline are consumed.
func logItems(feedDir string) []FeedRecord {
	entries, err := os.ReadDir(feedDir)
	if err != nil {
		return []FeedRecord{}
	}
	out := make([]FeedRecord, 0)
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".events.jsonl") {
			continue
		}
		out = append(out, foldEventLog(filepath.Join(feedDir, entry.Name()))...)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ItemID < out[j].ItemID })
	return out
}

// foldEventLog folds one append-only event log into its open items.
func foldEventLog(path string) []FeedRecord {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil
	}
	cut := bytes.LastIndexByte(raw, '\n')
	if cut < 0 {
		return []FeedRecord{}
	}
	opened := map[string]FeedRecord{}
	closed := map[string]bool{}
	foldLines(raw[:cut+1], opened, closed)
	return foldRecords(opened, closed)
}

// mergeLegacyNeeds folds `<sid>.needs.json` records the primary source did not
// cover into out, and returns them so the caller's full-record list stays complete.
func mergeLegacyNeeds(
	ctx context.Context,
	cfg Config,
	out map[string]FeedRecord,
	covered map[string]bool,
) []FeedRecord {
	records := legacyNeedsFor(cfg)
	merged := make([]FeedRecord, 0, len(records))
	for _, rec := range records {
		if covered[rec.SessionID] {
			continue
		}
		keepRecord(ctx, out, rec)
		merged = append(merged, rec)
	}
	return merged
}

// keepRecord keeps one record per session, preferring a raised gate.
func keepRecord(ctx context.Context, out map[string]FeedRecord, rec FeedRecord) {
	if rec.SessionID == "" {
		return
	}
	prev, ok := out[rec.SessionID]
	if !ok || (!IsOpenGate(ctx, prev, GateContext{}) && IsOpenGate(ctx, rec, GateContext{})) {
		out[rec.SessionID] = rec
	}
}

// GateContext carries the context the context-dependent gate classes need.
//
// The zero value degrades to the text-only rule, which is what a caller with no
// task store and no pane set can honestly answer.
type GateContext struct {
	// Panes names the panes that are themselves open gates in this run. A closer
	// that restates one of them is a relay, not a second decision.
	Panes map[string]struct{}
	// TaskStatus returns the vault `status:` of the task a record is anchored to,
	// or "" when unknown. A nil func means the caller has no task store.
	TaskStatus func(FeedRecord) string
	// IncludePanels counts a rendered Stop panel as a gate. Callers pass true to
	// enumerate the panel group through this same predicate, so the two surfaces
	// cannot disagree about which rows are panels.
	IncludePanels bool
}

// IsOpenGate reports whether a record is a raised gate the operator has not
// answered. `state: open` alone is not a park: the dominant idle record is not a
// gate.
//
// The rule is `wnmsurface.IsOpenGate`; this converts the sweep record and its
// context to the wnmsurface shapes and delegates. A case that disagrees with the
// Python golden is this port's bug, never the golden's.
func IsOpenGate(ctx context.Context, rec FeedRecord, gc GateContext) bool {
	// The two checks wnmsurface.IsOpenGate makes before it reads Detail. Keeping
	// them here skips wnmRecord's wnmDetail conversion for the bulk of the feed
	// (idle and answered records), whose Detail no branch ever reads.
	if !isGateCandidate(rec) {
		return false
	}
	var taskStatus func(wnmsurface.Record) string
	if gc.TaskStatus != nil {
		status := gc.TaskStatus
		taskStatus = func(wnmsurface.Record) string { return status(rec) }
	}
	return wnmsurface.IsOpenGate(
		ctx,
		wnmsurface.Config{},
		wnmRecord(rec),
		gc.Panes,
		taskStatus,
		gc.IncludePanels,
	)
}

// isGateCandidate reports whether a record can be an open gate at all.
//
// It mirrors the first check of wnmsurface.IsOpenGate — answered, or a kind
// other than permission/question — so IsOpenGate can return before building the
// wnmsurface record, whose wnmDetail conversion is the expensive part.
func isGateCandidate(rec FeedRecord) bool {
	if rec.State == "answered" {
		return false
	}
	return rec.Kind == "permission" || rec.Kind == "question"
}

// wnmRecord converts a feed record to the wnmsurface record shape.
func wnmRecord(rec FeedRecord) wnmsurface.Record {
	return wnmsurface.Record{
		SessionID: rec.SessionID,
		Pane:      rec.Pane,
		Kind:      rec.Kind,
		State:     rec.State,
		Detail:    wnmDetail(rec.Detail),
		Event:     rec.Event,
		ItemID:    rec.ItemID,
		Replayed:  rec.Replayed,
		TS:        rec.TS,
	}
}

// wnmDetail converts a feed record's Detail to the wnmsurface record's Detail.
//
// wnmsurface reads one Detail for every predicate, while the reference reads the
// transcript's closer line for the reapable branch and the record's detail for the
// parked-verb and peer-pane branches. A detail that renders a closer line is
// therefore prefixed with that line so the reapable branch matches the closer verb
// from the front; the original detail follows, so the peer-pane branch still sees
// every pane it named. The ` · 2.` separator closes the pick-menu match at the
// closer line so the appended detail cannot leak into the captured first option,
// and a detail or closer that is itself a parked verb is left untouched so the
// parked-verb branch keeps reading the detail's own prefix.
func wnmDetail(detail string) string {
	closer := wnmsurface.CloserLine(detail)
	if closer == "" || wnmsurface.IsParkedVerb(detail) || wnmsurface.IsParkedVerb(closer) {
		return detail
	}
	return closer + " · 2.\n" + detail
}

// closerLine mirrors the reference's `_closer_line` over a record's Detail.
//
// A `👤 You:` line always wins, and the verb is everything after its first colon.
// When the detail carries no such line the whole detail is used, which is the same
// fallback `current_closer` takes when no transcript is readable.
func closerLine(detail string) string {
	if line := wnmsurface.CloserLine(detail); line != "" {
		return line
	}
	return normalizeDetail(detail)
}

// openPanes names the panes that are themselves open gates in this run.
//
// Computed from the text-only rule, the same first pass the Python makes: the
// pane set is what the second pass suppresses against, so it cannot itself depend
// on the suppression.
func openPanes(ctx context.Context, records []FeedRecord, gc GateContext) map[string]struct{} {
	gc.IncludePanels = false
	out := make(map[string]struct{})
	for _, rec := range records {
		if rec.Pane == "" {
			continue
		}
		if IsOpenGate(ctx, rec, gc) {
			out[rec.Pane] = struct{}{}
		}
	}
	return out
}

// normalizeDetail resolves the `&nbsp;` family and collapses whitespace.
func normalizeDetail(detail string) string {
	return wnmsurface.NormalizeCloser(detail)
}

// endsSlotRe matches the closer's `⏰ Ends:` slot with a NON-EMPTY value. The
// template emits the slot with a blank value when nothing is declared, and a
// blank slot is not a declaration (the reader's `wait.go` `endsSlot` is the
// same pattern).
var endsSlotRe = regexp.MustCompile(`(?m)⏰ Ends:[ \t]*(\S[^\r\n]*)$`)

// IsExternalWait reports a stopped worker that declared a machine-watched wait.
//
// It must be handed the session's NEWEST Stop record, never an arbitrary record
// from the collapsed feed: the attention log is append-only, so a session that
// waited on a machine once keeps that record forever and a read that took any
// older `⏰ Ends:` record would file the row external permanently (the reader's
// `wait.go` `EndsSlot` tie-break). The caller picks the newest Stop per session
// — see NewestStopRecords and ApplyExternalWaits.
func IsExternalWait(rec FeedRecord) bool {
	if rec.Event != "Stop" {
		return false
	}
	return endsSlotRe.MatchString(rec.Detail)
}

// HeartbeatFunc supplies one session's heartbeat verdict. A nil func means the
// caller has no heartbeat store to read.
type HeartbeatFunc func(sessionID string) (live bool, readable bool)

// LivenessOf returns live / parked / none for one session id.
//
// The registry answers for interactive sessions; the heartbeat answers for the
// headless workers the registry cannot see.
func LivenessOf(
	ctx context.Context,
	sid string,
	registry map[string]RegistryRecord,
	feed map[string]FeedRecord,
	heartbeat HeartbeatFunc,
) string {
	if sid == "" {
		return LivenessNone
	}
	if rec, ok := registry[sid]; ok && rec.Alive {
		// Only an OPEN GATE is `parked`. The registry's `waiting` status is the
		// transient turn-ended state, not a raised gate: the runbook's
		// waiting-on-human says to read the attention feed and confirm the gate,
		// and a row whose turn ended with a machine-watched wait declaration is
		// waiting-external, not waiting-on-human (the sweep reader's parked
		// verdict is `is_open_gate`). Folding `waiting` into parked made the gate
		// call a live worker waiting-on-human (and beat an approval-inbox row)
		// where the reader called it waiting-external / waiting-approval.
		if IsOpenGate(ctx, feed[sid], GateContext{}) {
			return LivenessParked
		}
		return LivenessLive
	}
	live := false
	if heartbeat != nil {
		live, _ = heartbeat(sid)
	}
	if !live {
		return LivenessNone
	}
	if IsOpenGate(ctx, feed[sid], GateContext{}) {
		return LivenessParked
	}
	return LivenessLive
}

// LivenessOfSet returns the row's verdict over its whole id set.
//
// Precedence is live > parked > none, so a dead `claude_session_id` cannot mask a
// live `metrics_sessions` id.
func LivenessOfSet(
	ctx context.Context,
	ids []string,
	registry map[string]RegistryRecord,
	feed map[string]FeedRecord,
	heartbeat HeartbeatFunc,
) string {
	sawParked := false
	for _, sid := range ids {
		switch LivenessOf(ctx, sid, registry, feed, heartbeat) {
		case LivenessLive:
			return LivenessLive
		case LivenessParked:
			sawParked = true
		}
	}
	if sawParked {
		return LivenessParked
	}
	return LivenessNone
}

// EnrichLiveness sets Task.Liveness from the whole id set.
func EnrichLiveness(
	ctx context.Context,
	cfg Config,
	tasks []Task,
	registry map[string]RegistryRecord,
	feed map[string]FeedRecord,
	heartbeat HeartbeatFunc,
) {
	if heartbeat == nil {
		now := cfg.Now.Now().Time()
		heartbeat = func(sid string) (bool, bool) {
			if cfg.inFlight != nil {
				return cfg.inFlight.heartbeat(cfg, sid).live(now)
			}
			return HeartbeatLive(ctx, cfg.HeartbeatDir, sid, now)
		}
	}
	for i := range tasks {
		ids := tasks[i].SessionIDs
		if len(ids) == 0 && tasks[i].Session != "" {
			ids = []string{tasks[i].Session}
		}
		tasks[i].Liveness = LivenessOfSet(ctx, ids, registry, feed, heartbeat)
	}
}
