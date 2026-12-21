// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package whoneedsmyhelp

import (
	"bufio"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/bborbe/claude-supervisor/pkg/sessionidentity"
)

// storeFallbackNote is the header line saying the store did not answer.
const storeFallbackNote = "store unreachable — reading event log"

// registryEntry is the slice of a registry record the sweep reads.
type registryEntry struct {
	Status string
	Alive  *bool
}

// loadResult is what load("needs") and needs_source leave behind.
type loadResult struct {
	Records     []Record
	StoreOK     bool
	SourceNote  string
	StoreCarded map[string]struct{}
}

// readRegistry reads the session registry once and returns both views the
// sweep needs: names by session id, and status/alive records.
//
// The alive mapping matches the Python's read_registry: a record with no usable
// pid reads False there, while pkg/sessionidentity keeps nil for "cannot tell".
func (e *engine) readRegistry(
	ctx context.Context,
) (map[string]string, map[string]registryEntry, bool) {
	registry := sessionidentity.NewRegistry(e.cfg.SessionsDir)
	entries, ok := registry.ReadContext(ctx)
	if !ok {
		return nil, nil, false
	}
	names := make(map[string]string, len(entries))
	records := make(map[string]registryEntry, len(entries))
	for sid, entry := range entries {
		names[sid] = entry.Name
		alive := entry.Alive
		if alive == nil && entry.PID == 0 {
			dead := false
			alive = &dead
		}
		records[sid] = registryEntry{Status: entry.Status, Alive: alive}
	}
	return names, records, true
}

// loadNeeds mirrors the Python's load("needs") over needs_source plus the
// legacy `.needs.json` snapshots.
func (e *engine) loadNeeds(ctx context.Context) loadResult {
	primary, storeOK, sourceNote, carded := e.needsSource(ctx)
	out := make([]Record, 0, len(primary))
	covered := make(map[string]struct{}, len(primary))
	for _, rec := range primary {
		if e.cfg.SessionID != "" && rec.SessionID == e.cfg.SessionID {
			continue
		}
		covered[rec.SessionID] = struct{}{}
		out = append(out, rec)
	}
	for _, path := range globPaths(e.cfg.StateDir, ".needs.json") {
		rec, ok := readRecordFile(path)
		if !ok {
			continue
		}
		if e.cfg.SessionID != "" && rec.SessionID == e.cfg.SessionID {
			continue
		}
		if _, seen := covered[rec.SessionID]; seen {
			continue
		}
		out = append(out, rec)
	}
	return loadResult{Records: out, StoreOK: storeOK, SourceNote: sourceNote, StoreCarded: carded}
}

// needsSource reads the store first, falling back to the event log.
func (e *engine) needsSource(
	ctx context.Context,
) ([]Record, bool, string, map[string]struct{}) {
	items, ok := e.storeItems(ctx)
	if !ok {
		events := e.loadEvents()
		for i := range events {
			events[i].Replayed = true
		}
		return events, false, storeFallbackNote, nil
	}
	storeEvents := e.loadEvents()
	events := newOrderedRecords(storeEvents)
	out := make([]Record, 0, len(items))
	carded := make(map[string]struct{}, len(items))
	for _, item := range items {
		rec, keep := e.normalizeStoreItem(item, events)
		if !keep {
			continue
		}
		carded[rec.SessionID] = struct{}{}
		if !operatorTargeted(rec) {
			continue
		}
		rec.StoreVouched = true
		out = append(out, rec)
	}
	seen := make(map[string]struct{}, len(out))
	for _, rec := range out {
		seen[rec.ItemID] = struct{}{}
	}
	for _, ev := range events.values() {
		if ev.Kind != "idle" {
			continue
		}
		if _, ok := seen[ev.ItemID]; ok {
			continue
		}
		out = append(out, ev)
	}
	return out, true, "", carded
}

// storeItems reads the attention store; a failure is the fallback signal.
func (e *engine) storeItems(ctx context.Context) ([]StoreItem, bool) {
	if e.cfg.StoreURL == "" {
		return nil, false
	}
	request, err := http.NewRequestWithContext(
		ctx, http.MethodGet, e.cfg.StoreURL+"/api/1.0/attention", nil)
	if err != nil {
		return nil, false
	}
	request.Header.Set("Accept", "application/json")
	timeout := e.cfg.StoreTimeout
	if timeout <= 0 {
		timeout = 3 * time.Second
	}
	client := &http.Client{Timeout: timeout}
	response, err := client.Do(request)
	if err != nil {
		return nil, false
	}
	defer func() { _ = response.Body.Close() }()
	if response.StatusCode != http.StatusOK {
		return nil, false
	}
	body, err := io.ReadAll(response.Body)
	if err != nil {
		return nil, false
	}
	if len(body) == 0 {
		body = []byte("[]")
	}
	var items []StoreItem
	if err := json.Unmarshal(body, &items); err != nil {
		return nil, false
	}
	return items, true
}

// normalizeStoreItem turns one store item into the record shape.
func (e *engine) normalizeStoreItem(
	item StoreItem,
	events *orderedRecords,
) (Record, bool) {
	kind, ok := kindFromMechanism[item.AnswerMechanism]
	if !ok {
		return Record{}, false
	}
	ev, _ := events.get(item.DedupKey)
	itemID := item.DedupKey
	if itemID == "" {
		itemID = item.ItemID
	}
	rec := Record{
		ItemID:      itemID,
		StoreItemID: item.ItemID,
		SessionID:   item.ProducerID,
		Kind:        kind,
		Detail:      item.Payload,
		State:       "answered",
		TS:          e.parseTS(item.CreatedAt),
	}
	if item.State == "open" {
		rec.State = "open"
	}
	if target := item.targetValue(); target != nil {
		rec.Target = target
	}
	if ev.PanePresent {
		rec.Pane = ev.Pane
		rec.PanePresent = true
	}
	rec.Cwd = ev.Cwd
	rec.Transcript = ev.Transcript
	rec.Event = ev.Event
	enriched := e.enrichment(rec.SessionID)
	if name, ok := enriched["session_name"].(string); ok && name != "" {
		rec.SessionName = name
	}
	return rec, true
}

// kindFromMechanism maps the store's answer mechanism to this reader's kind.
var kindFromMechanism = map[string]string{
	"permission": "permission",
	"message":    "question",
}

// operatorTargeted reports whether a store row belongs on the operator board.
func operatorTargeted(rec Record) bool {
	if rec.Target == nil {
		return true
	}
	return *rec.Target == "" || *rec.Target == "operator"
}

// parseTS mirrors the Python's _parse_ts: an RFC3339 timestamp as epoch
// seconds, or now when absent or unparseable.
func (e *engine) parseTS(raw json.RawMessage) float64 {
	now := float64(e.cfg.now().UnixNano()) / 1e9
	if len(raw) == 0 || string(raw) == "null" {
		return now
	}
	var text string
	if err := json.Unmarshal(raw, &text); err != nil {
		return now
	}
	normalized := strings.ReplaceAll(text, "Z", "+00:00")
	layouts := []string{
		time.RFC3339Nano,
		"2006-01-02T15:04:05.999999999-07:00",
		"2006-01-02 15:04:05.999999999-07:00",
		"2006-01-02 15:04:05.999999999",
		"2006-01-02T15:04:05.999999999",
		"2006-01-02",
	}
	for _, layout := range layouts {
		if parsed, err := time.ParseInLocation(layout, normalized, time.Local); err == nil {
			return float64(parsed.UnixNano()) / 1e9
		}
	}
	return now
}

// enrichment returns the watcher's enrichment record for a session, or an
// empty map. Cached per session.
func (e *engine) enrichment(sessionID string) map[string]any {
	if cached, ok := e.enrichmentCache[sessionID]; ok {
		return cached
	}
	rec := map[string]any{}
	path := filepath.Join(e.cfg.WatcherDir, "enriched", sessionID+".json")
	raw, err := os.ReadFile(path)
	if err != nil && os.IsNotExist(err) && e.cfg.LegacyWatcherDir != "" {
		raw, err = os.ReadFile(filepath.Join(e.cfg.LegacyWatcherDir, "enriched", sessionID+".json"))
	}
	if err == nil {
		var decoded map[string]any
		if err := json.Unmarshal(raw, &decoded); err == nil && decoded != nil {
			rec = decoded
		}
	}
	e.enrichmentCache[sessionID] = rec
	return rec
}

// loadEvents folds every `<sid>.events.jsonl` into its currently-open items.
func (e *engine) loadEvents() []Record {
	out := make([]Record, 0)
	for _, path := range globPaths(e.cfg.StateDir, ".events.jsonl") {
		out = append(out, loadOneEventLog(path)...)
	}
	return out
}

// loadOneEventLog folds one event log into its open records.
func loadOneEventLog(path string) []Record {
	file, err := os.Open(path)
	if err != nil {
		return nil
	}
	defer func() { _ = file.Close() }()
	opened := newOrderedRecords(nil)
	closed := map[string]struct{}{}
	scanner := bufio.NewScanner(file)
	scanner.Buffer(make([]byte, 0, 64*1024), 16*1024*1024)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}
		var header struct {
			Type string `json:"type"`
		}
		if err := json.Unmarshal([]byte(line), &header); err != nil {
			continue
		}
		var rec Record
		if err := json.Unmarshal([]byte(line), &rec); err != nil {
			continue
		}
		if rec.ItemID == "" {
			continue
		}
		if header.Type == "open" {
			opened.set(rec.ItemID, rec)
		} else {
			closed[rec.ItemID] = struct{}{}
		}
	}
	out := make([]Record, 0)
	for _, iid := range opened.order {
		rec := opened.m[iid]
		if _, ok := closed[iid]; ok {
			rec.State = "answered"
		} else {
			rec.State = "open"
		}
		out = append(out, rec)
	}
	return out
}

// orderedRecords is a Python-insertion-ordered map keyed by item id.
type orderedRecords struct {
	order []string
	m     map[string]Record
}

// newOrderedRecords builds an ordered map from records, last value winning.
func newOrderedRecords(records []Record) *orderedRecords {
	out := &orderedRecords{m: make(map[string]Record, len(records))}
	for _, rec := range records {
		out.set(rec.ItemID, rec)
	}
	return out
}

// set inserts or replaces a record, keeping first-insertion order.
func (o *orderedRecords) set(key string, rec Record) {
	if _, ok := o.m[key]; !ok {
		o.order = append(o.order, key)
	}
	o.m[key] = rec
}

// get returns the record for key and whether it exists.
func (o *orderedRecords) get(key string) (Record, bool) {
	rec, ok := o.m[key]
	return rec, ok
}

// values returns the records in first-insertion order.
func (o *orderedRecords) values() []Record {
	out := make([]Record, 0, len(o.order))
	for _, key := range o.order {
		out = append(out, o.m[key])
	}
	return out
}

// readRecordFile reads one JSON record file, or reports it unreadable.
func readRecordFile(path string) (Record, bool) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return Record{}, false
	}
	var rec Record
	if err := json.Unmarshal(raw, &rec); err != nil {
		return Record{}, false
	}
	return rec, true
}

// globPaths lists non-dot entries under dir ending with suffix, sorted.
func globPaths(dir, suffix string) []string {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	out := make([]string, 0)
	for _, entry := range entries {
		name := entry.Name()
		if strings.HasPrefix(name, ".") || !strings.HasSuffix(name, suffix) {
			continue
		}
		out = append(out, filepath.Join(dir, name))
	}
	sort.Strings(out)
	return out
}

// globEntries lists every non-dot entry under root, sorted.
func globEntries(root string) []string {
	entries, err := os.ReadDir(root)
	if err != nil {
		return nil
	}
	out := make([]string, 0, len(entries))
	for _, entry := range entries {
		if strings.HasPrefix(entry.Name(), ".") {
			continue
		}
		out = append(out, filepath.Join(root, entry.Name()))
	}
	sort.Strings(out)
	return out
}
