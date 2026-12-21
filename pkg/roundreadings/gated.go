// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package roundreadings

import (
	"context"
	"strings"
)

// The three answers a row's gate reading can give.
const (
	// VerdictGated means the row owns a gate.
	VerdictGated = "gated"
	// VerdictClear means a read that actually ran saw no gate for the row.
	VerdictClear = "clear"
	// VerdictUnread means the question could not be answered.
	VerdictUnread = "unread"
)

// FeedVerdict answers gated / clear / unread, and `clear` only from a read that
// actually ran.
//
// `gated` wins over every state: a row positively identified in the feed is gated
// whatever happened to the rest of the read. `partial` is a read that ran but
// could not attribute every gate it saw, so a row that is not positively gated
// cannot be certified clear — it may own the unattributed gate. That is what
// makes the failure per-row: the gated rows keep their verdict and only the rest
// fall to `unread`.
func FeedVerdict(sessionIDs []string, gated map[string]bool, state string) string {
	for _, sessionID := range sessionIDs {
		if gated[sessionID] {
			return VerdictGated
		}
	}
	if state == FeedStateRead {
		return VerdictClear
	}
	return VerdictUnread
}

// GatedSessionsFromPanes returns the gated session ids, the resulting state, and
// an error naming a failure THIS join hit.
//
// Digit panes join through the events log. `hst:<id>` keys join through the owner
// the row itself declares; only a feed carrying no owner line (an older build)
// falls back to the attention store, and that fallback is the checked read, so a
// store failure is NAMED rather than rendered as a per-row verdict.
//
// A failed log read is `unread` for the whole family — no digit pane can be
// resolved — and it is named. An `hst:` key that resolves to no session leaves the
// read `partial`: the keys that did resolve keep their rows gated.
//
// ⚠️ The returned error names only a failure this join hit. The feed read's own
// error rides on `Feed.Error` and is reported by the caller, so echoing it here
// would name the same failing probe twice.
func GatedSessionsFromPanes(
	ctx context.Context,
	feed Feed,
	attentionDir string,
	storeEndpoint string,
) (map[string]bool, string, string) {
	return GatedSessionsFromPanesWithCache(ctx, feed, attentionDir, storeEndpoint, "")
}

// GatedSessionsFromPanesWithCache is GatedSessionsFromPanes with the events-log
// pane join memoised at paneCachePath: an unchanged log is not re-read, and only
// the changed ones are folded. "" keeps the full LogItems fold (the parity path
// tests and callers without a cache path use).
func GatedSessionsFromPanesWithCache(
	ctx context.Context,
	feed Feed,
	attentionDir string,
	storeEndpoint string,
	paneCachePath string,
) (map[string]bool, string, string) {
	out := make(map[string]bool, len(feed.OrphanOwners)+len(feed.Panes))
	for _, sessionID := range feed.OrphanOwners {
		out[sessionID] = true
	}
	state := feed.State
	if state == "" {
		state = FeedStateRead
	}
	if len(feed.Panes) == 0 {
		return out, state, ""
	}

	digit, headless := splitPanes(feed.Panes)
	addDigitSessions(ctx, digit, attentionDir, out, paneCachePath)
	unresolved := addOwnedHeadless(headless, feed.Owners, out)
	if len(unresolved) == 0 {
		return out, state, ""
	}
	return resolveUnresolved(ctx, unresolved, storeEndpoint, state, out)
}

// splitPanes separates digit panes from `hst:` keys.
func splitPanes(panes []string) (digit, headless []string) {
	digit = make([]string, 0, len(panes))
	headless = make([]string, 0, len(panes))
	for _, pane := range panes {
		if strings.HasPrefix(pane, HeadlessPrefix) {
			headless = append(headless, pane)
			continue
		}
		digit = append(digit, pane)
	}
	return digit, headless
}

// addDigitSessions resolves digit panes through the events log. A pane that
// resolves to no session adds nothing and does not degrade the read.
func addDigitSessions(
	ctx context.Context,
	digit []string,
	attentionDir string,
	out map[string]bool,
	paneCachePath string,
) {
	if len(digit) == 0 {
		return
	}
	if paneCachePath == "" {
		items := LogItems(attentionDir)
		for _, pane := range digit {
			if sessionID, ok := SessionForPane(pane, items); ok {
				out[sessionID] = true
			}
		}
		return
	}
	for sessionID := range resolvePaneSessions(ctx, attentionDir, paneCachePath, digit) {
		out[sessionID] = true
	}
}

// addOwnedHeadless takes each key's declared owner, returning the keys that
// declare none — only those need a store read.
func addOwnedHeadless(
	headless []string,
	owners map[string]string,
	out map[string]bool,
) []string {
	unresolved := make([]string, 0, len(headless))
	for _, key := range headless {
		if owner := owners[key]; owner != "" {
			out[owner] = true
			continue
		}
		unresolved = append(unresolved, key)
	}
	return unresolved
}

// resolveUnresolved reads the store for keys with no declared owner. A store
// failure is `partial` and NAMED; a key that resolves to nothing leaves the read
// `partial` while the keys that did resolve keep their rows gated.
func resolveUnresolved(
	ctx context.Context,
	unresolved []string,
	storeEndpoint string,
	state string,
	out map[string]bool,
) (map[string]bool, string, string) {
	records, storeError := HeadlessItemsChecked(ctx, unresolved, storeEndpoint, nil)
	if storeError != "" {
		return out, FeedStatePartial, storeError
	}
	found := make(map[string]string, len(records))
	for _, record := range records {
		found[asString(record["pane"])] = asString(record["session_id"])
	}
	message := ""
	for _, key := range unresolved {
		if sessionID := found[key]; sessionID != "" {
			out[sessionID] = true
			continue
		}
		state = FeedStatePartial
		if message == "" {
			message = key + " resolves to no session in the attention store"
		}
	}
	return out, state, message
}
