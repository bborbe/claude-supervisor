// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"context"
	"strings"
	"time"
)

// The keepalive deciders read their pages from the typed vault-api row. These
// test helpers turn a fixture page (the markdown the tests write to disk) into
// the row vault-api would serve, so the deciders are exercised without a
// server. Production code never parses a page: vault-api owns that.

// fixtureKeepaliveRow parses a fixture page into the typed row fields the
// keepalive deciders read, and returns the page body.
func fixtureKeepaliveRow(text string) (VaultAPIRow, string) {
	block := ""
	body := text
	if strings.HasPrefix(text, "---\n") {
		if end := strings.Index(text[4:], "\n---"); end >= 0 {
			block = text[4 : 4+end]
			body = strings.TrimPrefix(text[4+end+4:], "\n")
		}
	}
	row := VaultAPIRow{}
	lines := strings.Split(block, "\n")
	for i := 0; i < len(lines); i++ {
		line := lines[i]
		if strings.HasPrefix(line, " ") || strings.HasPrefix(line, "\t") {
			continue
		}
		key, value, ok := strings.Cut(line, ":")
		if !ok {
			continue
		}
		key = strings.TrimSpace(key)
		value = strings.Trim(strings.TrimSpace(value), `"'`)
		switch key {
		case "status":
			row.Status = value
		case "phase":
			row.Phase = value
			row.PhaseRaw = value
			row.PhaseSet = true
		case "defer_date":
			// Mirror vault-api's TaskItem projection: the written scalar lands in
			// DeferDateRaw, an unparseable non-empty value sets DeferDateInvalid, and
			// the parsed field is the RFC3339 rendering (empty when unparseable).
			row.DeferDateRaw = value
			if value != "" && value != "null" && value != "~" {
				if parsed, ok, err := ParseDeferDate(context.Background(), value); err == nil && ok {
					row.DeferDate = parsed.Format(time.RFC3339)
				} else {
					row.DeferDateInvalid = true
				}
			}
		case "claude_session_id":
			if value != "" && value != "null" && value != "~" && value != "[]" {
				row.SessionID = value
			}
		case "flag":
			row.Flag = strings.EqualFold(value, "true") || strings.EqualFold(value, "yes") ||
				strings.EqualFold(value, "on") || value == "1"
		case "flag_set_by":
			row.FlagSetBy = value
		case "flag_set_at":
			if parsed, err := time.Parse(time.RFC3339Nano, value); err == nil {
				row.FlagSetAt = &parsed
			}
		case "stopped":
			row.Stopped = strings.EqualFold(value, "true") || strings.EqualFold(value, "yes") ||
				strings.EqualFold(value, "on")
		case "stop_date":
			if parsed, err := time.Parse(time.RFC3339Nano, value); err == nil {
				row.StopDate = &parsed
			}
		case "repo":
			row.Repo = value
		case "goals", "blocked_by", "topics":
			items := fixtureListValue(lines, i, value)
			switch key {
			case "goals":
				row.Goals = items
			case "blocked_by":
				row.BlockedBy = items
			case "topics":
				row.Topics = items
			}
		}
	}
	return row, body
}

// fixtureListValue reads a scalar's list value: an inline `[a, b]` list or the
// indented `- item` block that follows the key line.
func fixtureListValue(lines []string, at int, inline string) []string {
	if inline != "" {
		trimmed := strings.Trim(inline, "[]")
		if trimmed == "" {
			return nil
		}
		var out []string
		for _, part := range strings.Split(trimmed, ",") {
			if item := strings.Trim(strings.TrimSpace(part), `"'`); item != "" {
				out = append(out, item)
			}
		}
		return out
	}
	var out []string
	for _, next := range lines[at+1:] {
		if !strings.HasPrefix(next, " ") && !strings.HasPrefix(next, "\t") {
			break
		}
		item := strings.TrimSpace(next)
		if !strings.HasPrefix(item, "- ") {
			continue
		}
		value := strings.Trim(strings.TrimSpace(strings.TrimPrefix(item, "- ")), `"'`)
		if value != "" {
			out = append(out, value)
		}
	}
	return out
}

// fixtureWorkerPageProbe answers the worker keep-alive decider with the page
// fixtureKeepaliveRow builds from text.
func fixtureWorkerPageProbe(text string) WorkerKeepalivePageProbe {
	return func(context.Context) (WorkerKeepalivePage, bool, error) {
		row, body := fixtureKeepaliveRow(text)
		return WorkerKeepalivePage{Row: row, Body: body}, true, nil
	}
}

// fixtureTopicRowProbe answers the topic keep-alive decider with the row
// fixtureKeepaliveRow builds from text.
func fixtureTopicRowProbe(text string) TopicKeepaliveRowProbe {
	return func(context.Context) (VaultAPIRow, bool, string, error) {
		row, _ := fixtureKeepaliveRow(text)
		return row, true, "", nil
	}
}
