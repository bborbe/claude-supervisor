// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package openitems

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"time"
)

// nowString is the ledger timestamp shape: UTC, second precision, `Z` suffix.
func nowString() string {
	return time.Now().UTC().Format("2006-01-02T15:04:05Z")
}

// itemsOf returns the ledger's item objects, normalising the parsed slice to []*ordered.
func itemsOf(doc *ordered) []*ordered {
	items := []*ordered{}
	raw, ok := doc.Get("items").([]any)
	if !ok {
		if typed, ok := doc.Get("items").([]*ordered); ok {
			return typed
		}
		return items
	}
	for _, entry := range raw {
		if item, ok := entry.(*ordered); ok {
			items = append(items, item)
		}
	}
	return items
}

// loadLedger reads a session's ledger, healing legacy entries and persisting the heal.
func loadLedger(ctx context.Context, sid string, now func() string) (*ordered, error) {
	path := PathFor(sid)
	if _, err := os.Stat(path); err != nil {
		if os.IsNotExist(err) {
			doc := newOrdered()
			doc.Set("session_id", sid)
			doc.Set("updated_at", nil)
			doc.Set("items", []*ordered{})
			return doc, nil
		}
		return nil, err
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	doc, err := parseOrderedJSON(ctx, raw)
	if err != nil {
		return nil, err
	}
	doc.Set("session_id", sid)
	doc.SetDefault("items", []any{})
	items := itemsOf(doc)
	doc.Set("items", items)
	healed := false
	for _, item := range items {
		if migrateOrdered(item) {
			healed = true
		}
	}
	if healed {
		if _, statErr := os.Stat(path); statErr == nil {
			if err := saveLedger(doc, now); err != nil {
				return nil, err
			}
		}
	}
	return doc, nil
}

// saveLedger writes a ledger atomically, preserving Python's dict order and formatting.
func saveLedger(doc *ordered, now func() string) error {
	doc.Set("updated_at", now())
	doc.SetDefault("origin_session_id", doc.Get("session_id"))
	sid, _ := doc.Get("session_id").(string)
	path := PathFor(sid)
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	content := marshalPy(doc, 0) + "\n"
	tmp, err := os.CreateTemp(filepath.Dir(path), ".tmp-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	if err := tmp.Chmod(0o600); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpName)
		return err
	}
	if _, err := tmp.WriteString(content); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpName)
		return err
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpName)
		return err
	}
	if err := os.Rename(tmpName, path); err != nil {
		_ = os.Remove(tmpName)
		return err
	}
	return nil
}

// migrateDefaultsOrder is the order Python's `migrate` adds missing keys with setdefault.
var migrateDefaultsOrder = []string{
	"note", "noted_at", "held_in_pane",
	"origin_pane", "origin_session", "withdrawn_at",
	"card_item_id", "card_options", "card_recommend",
}

// migrateOrdered heals an entry written before `answered` was removed as a state,
// preserving Python's insertion order.
func migrateOrdered(item *ordered) bool {
	before := item.Map()
	for _, key := range migrateDefaultsOrder {
		item.SetDefault(key, nil)
	}
	kind, _ := item.Get("kind").(string)
	if kind != "asked-of-you" {
		if item.Get("answer") != nil || item.Get("answered_at") != nil {
			note := item.Get("note")
			if !pythonTruthy(note) {
				note = item.Get("answer")
			}
			item.Set("note", note)
			notedAt := item.Get("noted_at")
			if !pythonTruthy(notedAt) {
				notedAt = item.Get("answered_at")
			}
			item.Set("noted_at", notedAt)
			item.Set("answer", nil)
			item.Set("answered_at", nil)
		}
		if state, _ := item.Get("state").(string); state == "answered" {
			item.Set("state", "open")
		}
		return !reflect.DeepEqual(before, item.Map())
	}
	if state, _ := item.Get("state").(string); state == "answered" {
		item.Set("state", "closed")
		if !pythonTruthy(item.Get("closed_at")) {
			item.Set("closed_at", item.Get("answered_at"))
		}
		if !pythonTruthy(item.Get("closed_evidence")) {
			item.Set("closed_evidence",
				"operator answered in session: "+pythonStr(item.Get("answer")))
		}
	}
	return !reflect.DeepEqual(before, item.Map())
}

// strOf is a string field or "".
func strOf(value any) string {
	text, _ := value.(string)
	return text
}

// listStrings is a list-of-strings field (`card_options`) or nil.
func listStrings(value any) []string {
	switch typed := value.(type) {
	case []string:
		return typed
	case []any:
		out := make([]string, 0, len(typed))
		for _, entry := range typed {
			out = append(out, pythonStr(entry))
		}
		return out
	}
	return nil
}

// firstChars is Python's `s[:n]` for a string.
func firstChars(value string, n int) string {
	if len(value) <= n {
		return value
	}
	return value[:n]
}

// findItem matches an entry by exact id or unambiguous-enough prefix.
//
// ⚠️ An empty id is refused here, not per verb: `item["id"].startswith("")` is true for
// every entry, so an unset shell variable would silently pick the ledger's first one.
func findItem(doc *ordered, itemID string) (*ordered, string) {
	if strings.TrimSpace(itemID) == "" {
		return nil, "error: --id is empty — refusing to guess which entry you meant.\n" +
			"  A prefix match on an empty string matches every entry, and the first one is\n" +
			"  not a choice anybody made. Pass a real id (run `list` to see them)."
	}
	for _, item := range itemsOf(doc) {
		id := strOf(item.Get("id"))
		if id == itemID || strings.HasPrefix(id, itemID) {
			return item, ""
		}
	}
	sid := strOf(doc.Get("session_id"))
	return nil, fmt.Sprintf("error: no entry %s in session %s", pythonRepr(itemID), sid)
}
