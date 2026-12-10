// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

// Package roundreadings carries the event-log and attention-store readers the
// round's readings are built from.
//
// These four functions are the only part of `scripts/gate-owner-filter.py` that
// `scripts/round-readings.py` loaded as a module. They move here with that
// file's deletion, so the readings path stops depending on a 2,439-line script
// whose other 95% is unported dead weight.
package roundreadings

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// DefaultStateDir is where the Stop hook appends each session's events log.
// `SUPERVISOR_STATE_DIR` overrides it, matching the Python's own seam.
const DefaultStateDir = "~/.claude/state/attention"

// HeadlessPrefix marks a pane key that is really a store item id. A row carrying
// it has no pane, so its record is synthesised from the store instead.
const HeadlessPrefix = "hst:"

// StorePath is the attention store's open-items endpoint.
const StorePath = "/api/1.0/attention"

// StoreTimeout bounds one store read. The readings path must never hang a round.
const StoreTimeout = 3 * time.Second

// Item is one event-log record, or one store-derived record. It stays a map
// because the Python passed records through with every field intact — the
// fingerprint reads `detail`/`questions`/`kind`, and a struct would silently
// drop whichever field a later caller starts reading.
type Item map[string]interface{}

// StateDir resolves the events-log directory: the argument, then the
// environment, then the default.
func StateDir(override string) string {
	if override != "" {
		return override
	}
	if fromEnv := os.Getenv("SUPERVISOR_STATE_DIR"); fromEnv != "" {
		return fromEnv
	}
	if home, err := os.UserHomeDir(); err == nil {
		return filepath.Join(home, ".claude", "state", "attention")
	}
	return DefaultStateDir
}

// LogItems folds every `*.events.jsonl` in the directory into items, newest
// write per item, open or closed.
//
// ⚠️ CLOSED items are returned too, and that is load-bearing: this reader is the
// pane→session hop only. Whether a gate is still open was already decided
// upstream, and re-deriving it here re-asks a fact against a log that may have
// moved on — the failure measured 2026-09-25 was a gate whose 29 items had all
// closed by the time this read ran, so the hop returned nothing and the filter
// failed open on a pane owned by another manager.
//
// File order and per-file insertion order are preserved, so the returned slice
// is deterministic. A Go map would not be, and the parity fixture compares the
// sequence.
func LogItems(stateDir string) []Item {
	paths, err := filepath.Glob(filepath.Join(StateDir(stateDir), "*.events.jsonl"))
	if err != nil {
		return nil
	}
	sort.Strings(paths)

	items := make([]Item, 0, len(paths))
	for _, path := range paths {
		items = append(items, foldLogFile(path)...)
	}
	return items
}

// foldLogFile folds one events log: `open` lines carry the item, a later line
// carrying only its `item_id` closes it. Order of first appearance is preserved,
// so the returned slice is deterministic — a Go map would not be, and the parity
// fixture compares the sequence.
func foldLogFile(path string) []Item {
	body, readErr := os.ReadFile(path)
	if readErr != nil {
		return nil
	}

	order := make([]string, 0, 8)
	records := make(map[string]Item, 8)
	closed := make(map[string]bool, 8)

	for _, line := range strings.Split(string(body), "\n") {
		record, itemID, ok := parseLogLine(line)
		if !ok {
			continue
		}
		if record["type"] == "open" {
			if _, seen := records[itemID]; !seen {
				order = append(order, itemID)
			}
			records[itemID] = record
			continue
		}
		closed[itemID] = true
	}

	items := make([]Item, 0, len(order))
	for _, itemID := range order {
		item := make(Item, len(records[itemID])+1)
		for key, value := range records[itemID] {
			item[key] = value
		}
		if closed[itemID] {
			item["state"] = "answered"
		} else {
			item["state"] = "open"
		}
		items = append(items, item)
	}
	return items
}

// parseLogLine returns one usable record and its item id, or ok=false for a line
// that must be skipped.
//
// A line that is valid JSON but not an object (`null`, a bare number, an array)
// parses and then has no fields; a line with no `item_id` cannot be folded at
// all. The log is append-only and shared, so either would otherwise take the
// whole pane→session hop down for every gate.
func parseLogLine(line string) (Item, string, bool) {
	line = strings.TrimSpace(line)
	if line == "" {
		return nil, "", false
	}
	var decoded interface{}
	if err := json.Unmarshal([]byte(line), &decoded); err != nil {
		return nil, "", false
	}
	fields, ok := decoded.(map[string]interface{})
	if !ok {
		return nil, "", false
	}
	itemID, ok := fields["item_id"].(string)
	if !ok || itemID == "" {
		return nil, "", false
	}
	return Item(fields), itemID, true
}

// NewestItemForPane returns the newest event-log record for `pane`.
//
// Split out of SessionForPane so the fingerprint reads the SAME record the
// session hop resolves — taking the session from one record and the gate's text
// from another would let a pane's identity and its text disagree.
func NewestItemForPane(pane string, items []Item) (Item, bool) {
	hits := make([]Item, 0, len(items))
	for _, item := range items {
		if fmt.Sprint(item["pane"]) == pane {
			hits = append(hits, item)
		}
	}
	if len(hits) == 0 {
		return nil, false
	}
	// A stable sort on the recorded ts, so two records sharing a ts keep their
	// insertion order — Python's list.sort is stable and the fixture pins the
	// sequence. A record with no ts sorts as 0.
	sort.SliceStable(hits, func(left, right int) bool {
		return itemTS(hits[left]) < itemTS(hits[right])
	})
	return hits[len(hits)-1], true
}

// itemTS reads `ts` as a number, defaulting to 0 for an absent or non-numeric one.
func itemTS(item Item) float64 {
	switch value := item["ts"].(type) {
	case float64:
		return value
	case int:
		return float64(value)
	case int64:
		return float64(value)
	default:
		return 0
	}
}

// SessionForPane returns the session that raised the gate on `pane`.
//
// Pane ids are reused, so the newest item for the pane wins, regardless of
// whether that item is still open. Absent stays absent: a pane with no item at
// all reports false, which the caller treats as unowned — a real answer rather
// than a failure. A blank session id is absent too, never "".
func SessionForPane(pane string, items []Item) (string, bool) {
	record, ok := NewestItemForPane(pane, items)
	if !ok {
		return "", false
	}
	sessionID, _ := record["session_id"].(string)
	if sessionID == "" {
		return "", false
	}
	return sessionID, true
}

// HeadlessItemsChecked returns `hst:<id>` records from the attention store, with
// a store failure named.
//
// The unchecked variant cannot tell an unreachable store from a read that
// matched nothing — fine on an emit path that fails OPEN by design, fatal on the
// readings path, which must never render a failed read as a verdict about a row.
// `errorMessage` is "" on a read that ran, and names the probe otherwise.
func HeadlessItemsChecked(
	ctx context.Context,
	keys []string,
	endpoint string,
	httpClient *http.Client,
) ([]Item, string) {
	wanted := make([]string, 0, len(keys))
	for _, key := range keys {
		if strings.HasPrefix(fmt.Sprint(key), HeadlessPrefix) {
			wanted = append(wanted, fmt.Sprint(key))
		}
	}
	if len(wanted) == 0 {
		return []Item{}, ""
	}

	base := endpoint
	if base == "" {
		base = os.Getenv("ATTENTION_STORE_URL")
	}
	if base == "" {
		base = "http://localhost:18080"
	}
	base = strings.TrimRight(base, "/")

	if httpClient == nil {
		httpClient = &http.Client{Timeout: StoreTimeout}
	}
	//nolint:gosec // G704: the base is the operator-configured attention URL (or the documented local default) plus a constant path; no request value reaches it.
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, base+StorePath, nil)
	if err != nil {
		return []Item{}, "attention store read failed: " + err.Error()
	}
	//nolint:gosec // G704: the request was built above from the operator-configured base and a constant path.
	response, err := httpClient.Do(request)
	if err != nil {
		return []Item{}, "attention store read failed: " + err.Error()
	}
	defer func() { _ = response.Body.Close() }()

	var decoded interface{}
	if err := json.NewDecoder(response.Body).Decode(&decoded); err != nil {
		return []Item{}, "attention store read failed: " + err.Error()
	}
	rows, ok := decoded.([]interface{})
	if !ok {
		return []Item{}, "attention store returned a non-list body"
	}

	ids := make(map[string]bool, len(wanted))
	for _, key := range wanted {
		ids[strings.TrimPrefix(key, HeadlessPrefix)] = true
	}

	out := make([]Item, 0, len(rows))
	now := float64(time.Now().Unix())
	for _, row := range rows {
		record, ok := row.(map[string]interface{})
		if !ok {
			continue
		}
		itemID, _ := record["item_id"].(string)
		if !ids[itemID] {
			continue
		}
		producerID, _ := record["producer_id"].(string)
		payload, _ := record["payload"].(string)
		out = append(out, Item{
			"pane":       HeadlessPrefix + itemID,
			"session_id": producerID,
			"detail":     payload,
			"ts":         now,
		})
	}
	return out, ""
}
