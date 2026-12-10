// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package roundreadings

import (
	"fmt"
	"sort"
	"strings"
)

// The feed's state values. `partial` is never `read`: a `clear` from a read that
// saw a gate it could not attribute would let that gate's worker read clear.
const (
	FeedStateRead    = "read"
	FeedStatePartial = "partial"
	// FeedStateUnread is the worst of the three: the read itself failed, so
	// nothing is known. It is also a row verdict, not only a feed one.
	FeedStateUnread = "unread"
)

// needsYouKinds are the item kinds that constitute a gate. Everything else on the
// feed is a notice, not something a row is waiting on.
var needsYouKinds = map[string]bool{"permission": true, "question": true}

// Feed is the who-needs-me payload reduced to what the readings consume.
type Feed struct {
	// Panes are the gate keys: digit panes and `hst:<store item id>` keys, sorted
	// so the value is deterministic.
	Panes []string
	// Owners maps a headless key to the session the render carried on its
	// `owner:` line.
	Owners map[string]string
	// OrphanOwners are owners whose row yielded no key at all.
	OrphanOwners []string
	// State is FeedStateRead or FeedStatePartial.
	State string
	// Error names why the state is partial, or "" when it is read.
	Error string
}

// FeedFromPayload reduces the service's JSON to panes, owners, orphan owners,
// state and error.
//
// A row that yields NEITHER a key nor an owner is a gate nobody can attribute.
// That sets `partial` — never `read` — but it is still not a whole-family blank:
// the rows that ARE gated keep their verdict, and only the rows that could own
// the unattributed gate read `unread`.
//
// A fallback read cannot certify any row `clear` either: who-needs-me answers
// from the event log when the attention store is unreachable, and a read that
// never saw the store has not established that the gate is gone.
func FeedFromPayload(payload map[string]interface{}) Feed {
	feed := Feed{
		Panes:        []string{},
		Owners:       map[string]string{},
		OrphanOwners: []string{},
		State:        FeedStateRead,
	}
	seen := map[string]bool{}
	unkeyed := 0

	for _, row := range asRows(payload["items"]) {
		unkeyed += applyRow(&feed, seen, row)
	}

	if unkeyed > 0 {
		feed.State = FeedStatePartial
		feed.Error = fmt.Sprintf("%d feed row(s) name neither a key nor an owner — "+
			"their gates cannot be attributed to a tracked row", unkeyed)
	}
	if payloadIsFallback(payload) {
		feed.State = FeedStatePartial
		if feed.Error == "" {
			feed.Error = "who-needs-me answered from the event log because the attention " +
				"store was unreachable — a fallback read cannot certify a row clear"
		}
	}

	sort.Strings(feed.Panes)
	return feed
}

// applyRow folds one feed row into `feed`, returning 1 when the row named
// neither a key nor an owner — the unattributable count the caller turns into
// `partial`. A row that is not an open gate returns 0 and changes nothing.
func applyRow(feed *Feed, seen map[string]bool, row map[string]interface{}) int {
	if !needsYouKinds[asString(row["kind"])] || asString(row["state"]) != "open" {
		return 0
	}
	owner := asString(row["session_id"])
	if pane := strings.TrimSpace(asString(row["pane"])); pane != "" {
		addKey(feed, seen, pane)
		return 0
	}
	itemID := asString(row["item_id"])
	if itemID == "" {
		if owner == "" {
			return 1
		}
		feed.OrphanOwners = append(feed.OrphanOwners, owner)
		return 0
	}
	key := HeadlessPrefix + itemID
	addKey(feed, seen, key)
	if owner != "" {
		feed.Owners[key] = owner
	}
	return 0
}

// addKey records a gate key once, preserving first-appearance order.
func addKey(feed *Feed, seen map[string]bool, key string) {
	if seen[key] {
		return
	}
	seen[key] = true
	feed.Panes = append(feed.Panes, key)
}

// payloadIsFallback is true when the service answered from the event log rather
// than from the store. An absent `source` is a fallback too: a payload that does
// not say it read the store has not established that it did.
func payloadIsFallback(payload map[string]interface{}) bool {
	if asString(payload["source"]) != "store" {
		return true
	}
	sources, ok := payload["sources"].(map[string]interface{})
	if !ok {
		return true
	}
	return asString(sources["store"]) != "ok"
}

// asRows returns the payload's `items` as objects, dropping anything that is not
// one — the feed is JSON from another process and one bad row must not take the
// whole reading down.
func asRows(value interface{}) []map[string]interface{} {
	rows, ok := value.([]interface{})
	if !ok {
		return nil
	}
	out := make([]map[string]interface{}, 0, len(rows))
	for _, row := range rows {
		fields, ok := row.(map[string]interface{})
		if !ok {
			continue
		}
		out = append(out, fields)
	}
	return out
}

// asString reads a JSON value as a string, mapping absent and null to "".
func asString(value interface{}) string {
	switch typed := value.(type) {
	case string:
		return typed
	case nil:
		return ""
	default:
		return fmt.Sprint(typed)
	}
}
