// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package notifygate

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/bborbe/errors"
)

// StorePath is where the attention store lists its open items.
const StorePath = "/api/1.0/attention"

// Gate is one entry of a manager sweep's `gates` list.
//
// ⚠️ `Session` is the session the gate is ABOUT — the blocked one, whose item carries the
// stamp. It is neither `Owner` (a pane id in live stamps) nor the escalating session (the
// manager itself, recorded on the stamp rather than used to find the item).
type Gate struct {
	Owner   string `json:"owner"`
	Text    string `json:"text"`
	Session string `json:"session"`
}

// Item is one open store item. The store owns its shape, so it stays untyped apart from the
// four fields this package reads.
type Item map[string]any

// String reads one string field, treating a missing or non-string value as empty.
func (i Item) String(key string) string {
	value, _ := i[key].(string)
	return value
}

// Stamp names the session already carrying an item.
type Stamp struct {
	SessionID string `json:"session_id"`
	ItemID    string `json:"item_id"`
}

// StoreItems lists every item the store currently holds.
//
// ⚠️ **An unreachable store is an ERROR, never an empty list.** Both mean "no item to stamp",
// but only one of them is a degraded run worth saying out loud — collapsing them would make a
// store outage read as a clean sweep, which is the silent-success shape this whole port exists
// to remove.
func StoreItems(ctx context.Context, baseURL string, timeout time.Duration) ([]Item, error) {
	request, err := http.NewRequestWithContext(
		ctx, http.MethodGet, strings.TrimRight(baseURL, "/")+StorePath, nil)
	if err != nil {
		return nil, errors.Wrap(ctx, err, "build the store list request")
	}
	response, err := (&http.Client{Timeout: timeout}).Do(request)
	if err != nil {
		return nil, errors.Wrap(ctx, err, "read the attention store")
	}
	defer func() { _ = response.Body.Close() }()
	body, err := io.ReadAll(response.Body)
	if err != nil {
		return nil, errors.Wrap(ctx, err, "read the store body")
	}
	if response.StatusCode >= http.StatusBadRequest {
		return nil, errors.Errorf(ctx, "store returned HTTP %d", response.StatusCode)
	}
	// The Python read an empty body as `[]` rather than as a parse failure.
	text := strings.TrimSpace(string(body))
	if text == "" {
		text = "[]"
	}
	var raw any
	if unmarshalErr := json.Unmarshal([]byte(text), &raw); unmarshalErr != nil {
		return nil, errors.Wrap(ctx, unmarshalErr, "the store answered with something that is not JSON")
	}
	switch typed := raw.(type) {
	case []any:
		return toItems(typed), nil
	case map[string]any:
		// ⚠️ An `items` value that is neither absent, null nor a list is an ERROR, not an
		// empty queue. The Python's `payload.get("items") or []` then `isinstance(list)`
		// returns None for it, and returning `[]` here would turn a store answering garbage
		// into a clean sweep — the same silent-success shape the unreachable-store branch
		// above exists to prevent. Absent and null both mean "no items" and are `[]`.
		rawItems, present := typed["items"]
		if !present || rawItems == nil {
			return []Item{}, nil
		}
		list, isList := rawItems.([]any)
		if !isList {
			return nil, errors.Errorf(ctx, "the store's `items` field is %T, not a list", rawItems)
		}
		return toItems(list), nil
	default:
		// A JSON string or number is neither shape the store may answer with.
		return nil, errors.Errorf(ctx, "the store answered with %T, which is neither a list nor an envelope", raw)
	}
}

// toItems keeps the elements that are objects.
//
// The Python would keep a scalar and fail on `.get` at the first gate that touched it; keeping
// only objects means a malformed element costs its own resolution rather than the whole sweep.
func toItems(entries []any) []Item {
	items := make([]Item, 0, len(entries))
	for _, entry := range entries {
		if object, ok := entry.(map[string]any); ok {
			items = append(items, Item(object))
		}
	}
	return items
}

// GateCandidates is every open item this gate could be about, in store order.
//
// The join is `producer_id == <the gate's subject session>`, and it is the only one available:
// the store owns `item_id`, and the watcher's dedup key is the HOOK LOG's id
// (`sha256(session_id + tool_use_id)`), which a manager has no way to compute — it reads a
// pane, not an event.
//
// Split out of GateItem so a caller can tell a session holding NO item from one holding
// SEVERAL; GateItem answers nil to both, and reading the second as the first is the defect the
// `ambiguous` report exists to remove.
func GateCandidates(gate Gate, items []Item) []Item {
	session := Normalise(gate.Session)
	if session == "" {
		return nil
	}
	mine := make([]Item, 0, len(items))
	for _, item := range items {
		if item.String("producer_id") == session {
			mine = append(mine, item)
		}
	}
	return mine
}

// GateItem is the store item this gate is about, or nil when none can be resolved.
//
// ⚠️ **nil covers TWO situations**, and the caller must separate them by asking
// GateCandidates: no item at all, and 2+ items whose tiebreak could not pick one. Reading the
// second as the first makes a session holding two open cards report as item-less, losing
// cross-layer de-dup without saying so.
//
// When a session holds more than one open item, the gate `text` is matched against the item
// `payload` as a TIEBREAK ONLY, and a weak one: the manager paraphrases the gate while
// `payload` is the hook's own detail. So a tiebreak matching nothing returns nil — never the
// first, never all of them. A tiebreak that quietly picks wrong is worse than one that reports
// it could not pick.
func GateItem(gate Gate, items []Item) Item {
	mine := GateCandidates(gate, items)
	if len(mine) == 0 {
		return nil
	}
	if len(mine) == 1 {
		return mine[0]
	}
	wanted := Normalise(gate.Text)
	for _, item := range mine {
		if Normalise(item.String("payload")) == wanted {
			return item
		}
	}
	return nil
}

// StoreStampOf is what suppresses this gate, or nil when it is this session's to raise.
//
// It takes the already-resolved ITEM rather than the gate, so the join is made once per gate
// and the caller can act on the same item it just resolved — stamping a different item than
// the one whose stamp was read is the one way this could go quietly wrong.
//
// nil covers two cases that are NOT interchangeable, and the caller reports them differently:
//
//   - no stamp on the item — nobody has raised it, so this session should.
//   - own stamp — this session already raised it, so it must stay free to re-raise on its own
//     cadence. Treating an own stamp as a suppression would deadlock the manager against
//     itself on every later sweep, the mirror-image bug that makes a boolean flag worse than
//     no flag.
//
// The third case — no resolvable item at all — is the CALLER's to report as `unresolved`
// rather than read as "no stamp".
//
// There is no expiry check, deliberately: the item's own answered/closed transition is the
// expiry, so a stamp on an item that has left the queue is unreachable rather than stale.
func StoreStampOf(item Item, me string) *Stamp {
	raisedBy := item.String("escalated_by")
	if raisedBy == "" || raisedBy == me {
		return nil
	}
	return &Stamp{SessionID: raisedBy, ItemID: item.String("item_id")}
}

// StampItem records on the store item that `sessionID` is carrying it.
//
// Returns "" on success or a short reason on failure, and never an error: a stamp that could
// not be written means the duplicate this exists to prevent comes back, and that must be
// REPORTED rather than take out the notification — the gate itself still has to reach the
// operator.
func StampItem(ctx context.Context, baseURL, itemID, sessionID string, timeout time.Duration) string {
	if itemID == "" {
		return "no item id to stamp"
	}
	body, err := json.Marshal(map[string]string{"escalated_by": sessionID})
	if err != nil {
		return "the stamp body could not be built"
	}
	request, err := http.NewRequestWithContext(
		ctx, http.MethodPost,
		strings.TrimRight(baseURL, "/")+StorePath+"/"+itemID+"/escalate",
		bytes.NewReader(body),
	)
	if err != nil {
		return "the stamp request could not be built"
	}
	request.Header.Set("Content-Type", "application/json")
	response, err := (&http.Client{Timeout: timeout}).Do(request)
	if err != nil {
		return "store unreachable (" + err.Error() + ")"
	}
	defer func() { _ = response.Body.Close() }()
	_, _ = io.Copy(io.Discard, response.Body)
	// 409 is a lost race rather than a failure: another session stamped the item between this
	// round's read and this write, which is the outcome the stamp exists to produce.
	if response.StatusCode == http.StatusConflict {
		return "lost the race to another session"
	}
	if response.StatusCode >= http.StatusBadRequest {
		return "store returned HTTP " + strconv.Itoa(response.StatusCode)
	}
	return ""
}

// EscalatingSessionID is the session id of the manager running this escalation, or "".
//
// Empty means the identity is unknown, which is reported rather than papered over: a stamp
// written with a blank identity cannot distinguish "escalated by me" from "escalated by
// someone else", so it would reintroduce the boolean bug in another costume. The gate is still
// escalated — this never fails closed on a real gate — and the degradation is named in the
// output.
func EscalatingSessionID(environ map[string]string) string {
	return environ["CLAUDE_CODE_SESSION_ID"]
}
