// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package roundreadings

import (
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

// The three answers `ExternalWait` can give.
const (
	// WaitExternal means a machine ends this worker's wait — the session declared
	// a `⏰ Ends:` slot.
	WaitExternal = "external"
	// WaitNone means the worker is not waiting on a machine.
	WaitNone = "none"
	// WaitUnread means no session log at all could be examined. An absent log is
	// not a declaration of *nothing*, and reading it as `none` is the silent
	// direction.
	WaitUnread = "unread"
)

// endsSlot matches the closer's `⏰ Ends:` slot. The value must be non-empty: the
// template emits the slot with a blank value when nothing is declared.
var endsSlot = regexp.MustCompile(`(?m)⏰ Ends:\s*(\S.*)$`)

// EndsSlot returns the newest `Stop` record's `⏰ Ends:` value for one session.
//
// ⚠️ The log is append-only, so the tie-break is the rule: a session that waited
// on a machine once keeps that record forever, and a read that took *any*
// `⏰ Ends:` record rather than the newest would file the row `external`
// permanently.
func EndsSlot(sessionID, attentionDir string) (string, bool) {
	path := filepath.Join(attentionDir, sessionID+".events.jsonl")
	body, err := os.ReadFile(path)
	if err != nil {
		return "", false
	}

	var newest map[string]interface{}
	var newestTS float64
	for _, line := range strings.Split(string(body), "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		var decoded interface{}
		if err := json.Unmarshal([]byte(line), &decoded); err != nil {
			continue
		}
		record, ok := decoded.(map[string]interface{})
		if !ok || asString(record["event"]) != "Stop" {
			continue
		}
		ts, ok := asNumber(record["ts"])
		if !ok {
			continue
		}
		if newest == nil || ts > newestTS {
			newest, newestTS = record, ts
		}
	}
	if newest == nil {
		return "", false
	}

	detail := detailText(newest["detail"])
	match := endsSlot.FindStringSubmatch(detail)
	if match == nil {
		return "", false
	}
	return strings.TrimSpace(match[1]), true
}

// ExternalWait answers whether a machine ends this worker's wait.
//
// `unread` when no id at all could be examined — the honest answer for a row
// whose session log is absent rather than empty.
func ExternalWait(sessionIDs []string, attentionDir string) string {
	if len(sessionIDs) == 0 {
		return WaitNone
	}
	readable := 0
	for _, sessionID := range sessionIDs {
		path := filepath.Join(attentionDir, sessionID+".events.jsonl")
		if _, err := os.Stat(path); err != nil {
			continue
		}
		readable++
		if _, found := EndsSlot(sessionID, attentionDir); found {
			return WaitExternal
		}
	}
	if readable == 0 {
		return WaitUnread
	}
	return WaitNone
}

// asNumber reads a JSON number, rejecting strings and absent values — a `ts` that
// is not a number cannot order two records.
func asNumber(value interface{}) (float64, bool) {
	switch typed := value.(type) {
	case float64:
		return typed, true
	case int:
		return float64(typed), true
	case int64:
		return float64(typed), true
	default:
		return 0, false
	}
}

// detailText renders a record's `detail`, joining a list form with spaces.
func detailText(value interface{}) string {
	switch typed := value.(type) {
	case string:
		return typed
	case []interface{}:
		parts := make([]string, 0, len(typed))
		for _, part := range typed {
			parts = append(parts, asString(part))
		}
		return strings.Join(parts, " ")
	case nil:
		return ""
	default:
		return asString(typed)
	}
}
