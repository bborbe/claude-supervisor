// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package managerfleet

import (
	"fmt"
	"regexp"
	"strings"

	stderrors "errors"
)

// errStoreUnreadable marks a store answer this code cannot act on — a wrong
// shape, a truncated listing, a missing delivery report. Callers fail closed on
// it, so it must never be returned for "the store said no".
var errStoreUnreadable = stderrors.New("attention store unreadable")

// noDeliveryReportError is the answered-without-delivery refusal. It carries the
// item id because the Python names it — `StoreUnreadable(f"no readable delivery
// report for {item_id}")` — and the 22-case replay compares that message.
//
// A typed error rather than fmt.Errorf: this path carries no ctx for
// errors.Wrapf, and Unwrap keeps the sentinel recognisable by errors.Is.
type noDeliveryReportError struct {
	ItemID string
}

// Error implements the error interface.
func (e noDeliveryReportError) Error() string {
	return errStoreUnreadable.Error() + ": no readable delivery report for " + e.ItemID
}

// Unwrap exposes the sentinel so errors.Is(err, errStoreUnreadable) still holds.
func (e noDeliveryReportError) Unwrap() error { return errStoreUnreadable }

// headlessEntrypoint is the only pane-less entrypoint measured in the fleet.
// Any other value — and an absent one — falls through to the pane join, which is
// fail-safe.
const headlessEntrypoint = "sdk-cli"

// openListLimit bounds the open-card listing. A full page may have cut off a
// session's own mirror card, so hitting it is an error, not a clean read.
const openListLimit = 1000

// storeIDPattern finds a card id. The boundary check is applied by hand because
// Go's RE2 has NO lookaround, so the Python's `(?<![0-9a-f])…(?![0-9a-f])` cannot
// be transcribed — a bare `[0-9a-f]{32}` would also match inside a longer hex run.
var storeIDPattern = regexp.MustCompile(`[0-9a-f]{32}`)

// StoreGetter reads one attention-store path. A nil value with a nil error means
// the store answered "absent"; a non-nil error means the read failed.
type StoreGetter func(path string) (any, error)

// StoreIDs is `STORE_ID_RE.findall()`: every bare 32-hex card id in the closer.
//
// The boundary is what makes this a card id rather than a fragment of a longer
// hex string: a 40-char commit sha contains a 32-char run that is not an id, and
// looking it up would report a live channel that does not exist.
func StoreIDs(closer string) []string {
	lower := strings.ToLower(closer)
	var ids []string
	for _, loc := range storeIDPattern.FindAllStringIndex(lower, -1) {
		start, end := loc[0], loc[1]
		if start > 0 && isHexDigit(lower[start-1]) {
			continue
		}
		if end < len(lower) && isHexDigit(lower[end]) {
			continue
		}
		ids = append(ids, lower[start:end])
	}
	return ids
}

func isHexDigit(b byte) bool {
	return (b >= '0' && b <= '9') || (b >= 'a' && b <= 'f')
}

// GateIsAnswerable is `gate_is_answerable()`: whether any channel can still
// release `closer`'s gate for a session on `entrypoint`.
//
// A session with a pane is always answerable — the operator can type into it; that
// is the behaviour before this check and it is deliberately unchanged. A headless
// session has only the store.
//
// ⚠️ Every store failure returns TRUE, which keeps the caller at `gate-held`. That
// is deliberate and broad: transport, protocol, or a shape this code does not
// expect all fail closed to "the gate is still held". A narrow list of tolerated
// errors is exactly how an unanticipated class would slip through as a release.
func GateIsAnswerable(entrypoint, sessionID, closer string, get StoreGetter) bool {
	if entrypoint != headlessEntrypoint {
		return true
	}
	if ok, err := hasOpenOwnCard(sessionID, get); err != nil || ok {
		return true
	}
	for _, id := range StoreIDs(closer) {
		if ok, err := cardIsLiveChannel(id, get); err != nil || ok {
			return true
		}
	}
	return false
}

// hasOpenOwnCard is `has_open_own_card()`: whether the store holds an open card
// this session produced.
//
// The Stop hook mirrors every waiting closer into a card produced by the session
// itself, and that card's id is never in the closer text — so a headless closer
// naming no id can still be answerable through its own mirror. The listing is
// open-only and ignores a producer filter, so the match is here.
func hasOpenOwnCard(sessionID string, get StoreGetter) (bool, error) {
	if sessionID == "" {
		return false, nil
	}
	listing, err := get(fmt.Sprintf("/api/1.0/attention?limit=%d", openListLimit))
	if err != nil {
		return false, err
	}
	items, ok := listing.([]any)
	if !ok {
		// A wrapped shape is accepted only when it carries a real list.
		if obj, isObj := listing.(map[string]any); isObj {
			items, ok = obj["items"].([]any)
		}
		if !ok {
			// A 404 or an unexpected shape is not "no open cards" — fail closed.
			return false, errStoreUnreadable
		}
	}
	if len(items) >= openListLimit {
		// A full page may have cut off this session's own mirror card.
		return false, errStoreUnreadable
	}
	for _, raw := range items {
		item, isObj := raw.(map[string]any)
		if !isObj {
			return false, errStoreUnreadable
		}
		if item["producer_id"] != sessionID {
			continue
		}
		state, _ := item["state"].(string)
		if state == "" {
			state = "open"
		}
		if state == "open" {
			return true, nil
		}
	}
	return false, nil
}

// cardIsLiveChannel is `card_is_live_channel()`: whether an answer can still
// reach the asker through this card.
//
// Open → the board can still answer it. Answered → only when the store records the
// answer as `delivered`: an answered record with no observed delivery is the trap
// where the store reads answered and the worker never hears it. Closed without an
// answer → a clear, not an answer. Absent → nothing left to answer.
func cardIsLiveChannel(itemID string, get StoreGetter) (bool, error) {
	raw, err := get("/api/1.0/attention/" + itemID)
	if err != nil {
		return false, err
	}
	if raw == nil {
		return false, nil
	}
	item, ok := raw.(map[string]any)
	if !ok {
		return false, errStoreUnreadable
	}
	if state, _ := item["state"].(string); state == "open" {
		return reachesHeadless(item), nil
	}
	if answeredAt, _ := item["answered_at"].(string); answeredAt == "" {
		return false, nil
	}
	// ⚠️ A missing or malformed delivery report must not read as "never
	// delivered" — that would release a gate on an unreadable store.
	reportRaw, err := get("/api/1.0/attention/" + itemID + "/attempt")
	if err != nil {
		return false, err
	}
	report, ok := reportRaw.(map[string]any)
	if !ok {
		return false, noDeliveryReportError{ItemID: itemID}
	}
	if _, has := report["status"]; !has {
		return false, noDeliveryReportError{ItemID: itemID}
	}
	status, _ := report["status"].(string)
	return status == "delivered", nil
}

// reachesHeadless is `reaches_headless()`: whether an answer to this open card can
// be delivered to a pane-less session.
//
// A `message`-class answer is delivered by SendMessage, which refuses a headless
// worker — measured 2026-11-05, the board answered its mirror card and the store
// recorded the attempt as failed. So an open `message` card is no channel for it.
// Any other or absent mechanism is kept as a channel: failing closed keeps
// `gate-held`.
func reachesHeadless(item map[string]any) bool {
	mechanism, _ := item["answer_mechanism"].(string)
	return mechanism != "message"
}
