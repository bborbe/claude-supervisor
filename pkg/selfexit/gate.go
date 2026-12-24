// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package selfexit

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/bborbe/errors"
)

const (
	defaultStoreURL     = "http://localhost:18080"
	defaultStoreTimeout = 5 * time.Second
	cardDetailRunes     = 120
)

// gateState reports whether the attention store provably holds no open question of
// this session. An unreadable store is not a clear gate.
//
// Two kinds of open card do not count. A card the session's own turn end created
// is a report, not a question, and only the session's end clears it, so refusing on
// it could never be satisfied. An AskUserQuestion the store holds an answer for is
// over once the session's log shows a later turn end.
func (d Deps) gateState(ctx context.Context, sid string) (bool, string) {
	items, err := d.storeItems(ctx)
	if err != nil {
		return false, fmt.Sprintf("attention store unreadable (%v) — a failed read is not a clear gate", err)
	}
	log := d.readMintLog(sid)
	open, closers, answered := 0, 0, 0
	for _, item := range items {
		if item["producer_id"] != any(sid) || item["state"] != any("open") {
			continue
		}
		open++
		// Only a string can be a hook `item_id`; anything else never joins.
		key, _ := item["dedup_key"].(string)
		switch {
		case key != "" && log.closers[key]:
			closers++
		case key != "" && log.endedAsks[key] && truthy(item["answered_at"]):
			answered++
		default:
			return false, fmt.Sprintf("open attention card %v%s", item["item_id"], cardDetail(item))
		}
	}
	if open == 0 {
		return true, "no open card"
	}
	note := fmt.Sprintf("%d closer report(s) ignored", closers)
	if answered > 0 {
		note += fmt.Sprintf(", %d answered question(s) ignored", answered)
	}
	return true, "no open card (" + note + ")"
}

func (d Deps) storeItems(ctx context.Context) ([]map[string]any, error) {
	timeout := defaultStoreTimeout
	if seconds, err := strconv.ParseFloat(d.Getenv("ATTENTION_STORE_TIMEOUT"), 64); err == nil && seconds > 0 {
		timeout = time.Duration(seconds * float64(time.Second))
	}
	runCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	url := strings.TrimRight(firstNonEmpty(d.Getenv("ATTENTION_STORE_URL"), defaultStoreURL), "/") + "/api/1.0/attention"
	req, err := http.NewRequestWithContext(runCtx, http.MethodGet, url, nil)
	if err != nil {
		return nil, errors.Wrap(ctx, err, "build request failed")
	}
	resp, err := http.DefaultClient.Do(req) // #nosec G704 -- the operator's own store address
	if err != nil {
		return nil, errors.Wrap(ctx, err, "request failed")
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode/100 != 2 {
		return nil, errors.Errorf(ctx, "HTTP %d", resp.StatusCode)
	}
	var rows []any
	if err := json.NewDecoder(resp.Body).Decode(&rows); err != nil {
		return nil, errors.Wrap(ctx, err, "parse response failed")
	}
	if rows == nil {
		return nil, errors.New(ctx, "the response is not a list")
	}
	items := make([]map[string]any, 0, len(rows))
	for _, row := range rows {
		if item, ok := row.(map[string]any); ok {
			items = append(items, item)
		}
	}
	return items, nil
}

// mintLog is what the attention hook's per-session log proves about the cards it
// created. The store drops that provenance; it keeps only the hook's `item_id`, as
// the card's `dedup_key`.
type mintLog struct {
	closers   map[string]bool // every record under the id is a turn-end report
	endedAsks map[string]bool // the id is an AskUserQuestion whose turn has ended
}

var sessionIDPattern = regexp.MustCompile(`^[A-Za-z0-9-]+$`)

// readMintLog folds the log in file order, which is append order. An unreadable log
// proves nothing, so every card then counts.
func (d Deps) readMintLog(sid string) mintLog {
	log := mintLog{closers: map[string]bool{}, endedAsks: map[string]bool{}}
	pending, other := map[string]bool{}, map[string]bool{}
	for _, rec := range d.openRecords(sid) {
		id, _ := rec["item_id"].(string)
		turnEnd := rec["event"] == any("Stop")
		// One real question under an id outranks any number of reports under it.
		seen, known := log.closers[id]
		log.closers[id] = (seen || !known) && turnEnd && rec["kind"] == any("question")

		mainThread := !truthy(rec["agent_id"])
		if turnEnd && mainThread {
			maps.Copy(log.endedAsks, pending)
			clear(pending)
		}
		if mainThread && isAsk(rec) {
			pending[id] = true
			delete(log.endedAsks, id)
		} else {
			other[id] = true
		}
	}
	for id := range other {
		delete(log.endedAsks, id)
	}
	return log
}

// openRecords returns the log's card-opening records that carry a usable id. A line
// that does not parse is skipped: a hook killed mid-write leaves one.
func (d Deps) openRecords(sid string) []map[string]any {
	if !sessionIDPattern.MatchString(sid) {
		return nil
	}
	// The hook does not follow CLAUDE_CONFIG_DIR, so neither does this.
	dir := firstNonEmpty(d.Getenv("ATTENTION_STATE_DIR"), filepath.Join(d.Home, ".claude", "state", "attention"))
	raw, err := os.ReadFile(filepath.Join(dir, sid+".events.jsonl")) // #nosec G304 -- charset-checked id
	if err != nil {
		return nil
	}
	var records []map[string]any
	for line := range bytes.SplitSeq(raw, []byte("\n")) {
		var rec map[string]any
		if json.Unmarshal(line, &rec) != nil || rec["type"] != any("open") {
			continue
		}
		if id, _ := rec["item_id"].(string); id != "" {
			records = append(records, rec)
		}
	}
	return records
}

func isAsk(rec map[string]any) bool {
	return rec["kind"] == any("question") && rec["tool_name"] == any("AskUserQuestion") &&
		(rec["event"] == any("PreToolUse") || rec["event"] == any("PermissionRequest"))
}

func truthy(value any) bool {
	return value != nil && value != any("") && value != any(false)
}

// cardDetail says what a refusing card is, so the refusal reads without a store
// query.
func cardDetail(item map[string]any) string {
	var parts []string
	if kind, _ := item["kind"].(string); kind != "" {
		parts = append(parts, kind)
	}
	payload, _ := item["payload"].(string)
	if text := []rune(strings.Join(strings.Fields(payload), " ")); len(text) > cardDetailRunes {
		parts = append(parts, string(text[:cardDetailRunes])+"…")
	} else if len(text) > 0 {
		parts = append(parts, string(text))
	}
	if len(parts) == 0 {
		return ""
	}
	return " — " + strings.Join(parts, " · ")
}
