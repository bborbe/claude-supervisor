// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

// Package contextusage renders the fleet's context-window report, the Go port of the
// retired `scripts/context-usage.py` (reachable as `claude-wrapper context-usage`):
// the bar, the age, the pane resolution, the candidate rule, the two bounds and the
// report loop with its two delegated live reads.
package contextusage

import (
	"fmt"
	"math"
	"strings"
)

// Bar is the filled/unfilled bar for a percentage.
func Bar(pct float64, width int) string {
	filled := int(pct * float64(width) / 100)
	if filled > width {
		filled = width
	}
	if filled < 0 {
		filled = 0
	}
	return strings.Repeat("█", filled) + strings.Repeat("░", width-filled)
}

// Age renders how long ago `ts` was, in minutes or hours-and-minutes.
//
// ⚠️ **A missing timestamp reads `0m`, not an error** — the Python's `if ts else 0`
// treats absent and zero alike, and a record with no timestamp is "just now" rather than
// unmeasurable.
func Age(ts float64, now float64) string {
	minutes := 0
	if ts != 0 {
		// Python's `(time.time() - ts) // 60` floors; Go's int conversion truncates
		// toward zero, which differs for a future timestamp (-0.5 -> 0 vs -1).
		minutes = int(math.Floor((now - ts) / 60))
	}
	if minutes < 60 {
		return fmt.Sprintf("%dm", minutes)
	}
	return fmt.Sprintf("%dh%02dm", minutes/60, minutes%60)
}

// PaneState resolves one recorded pane id against the live set: display, addressable,
// phantom.
//
// ⚠️ **A pane that cannot be confirmed is never printed as an id** — a printed id reads
// as a live one, which is the whole defect. `phantom` distinguishes "recorded but gone"
// from "never recorded", so the report can say which.
//
// ⚠️ `live == nil` means the pane query FAILED, which is a different answer from "no panes
// exist": the first cannot prove anything and renders `?`, the second proves the recorded
// pane is gone and renders `—` with `phantom`.
func PaneState(pane any, live map[string]bool) (display string, addressable, phantom bool) {
	if live == nil {
		return "?", false, false
	}
	if !truthy(pane) {
		return "—", false, false
	}
	text := fmt.Sprint(pane)
	if text == "" || text == "?" {
		return "—", false, false
	}
	if live[text] {
		return text, true, false
	}
	return "—", false, true
}

// IsCandidate reports whether a row may be compacted: idle, not this session, live, and
// with a live pane.
//
// ⚠️ **A pane is a lease, not an identity.** A record whose session has exited can leave a
// pane id that another live session now wears, so pane existence alone would offer a
// stranger's session for compaction; the registry's liveness is what separates the two.
func IsCandidate(row map[string]any) bool {
	return !truthy(row["blocked"]) && !truthy(row["busy"]) && !truthy(row["self"]) &&
		truthy(row["alive"]) && truthy(row["addressable"])
}

// UsedTokens is the absolute token count, or nil when the record carries no window size.
//
// ⚠️ **A missing `context_window_size` must stay nil, never 0.** Folding it to 0 reads as
// "tiny, under every bound", so a token filter would silently drop exactly the sessions it
// cannot evaluate. UNKNOWN is its own answer, the same rule `PaneState` applies to an
// unreadable pane query.
func UsedTokens(record map[string]any, pct float64) *int {
	size := number(record["context_window_size"])
	if size == 0 {
		return nil
	}
	used := int(pct / 100 * size)
	return &used
}

// BoundVerdict is true over the bound, false under, and nil when the record cannot be
// evaluated.
//
// ⚠️ **A token bound is a PRECONDITION, not an alternative.** The two bounds used to be
// ORed, which let the percentage fire on its own at 70% of a 128k window — 90k, far below
// the 500k floor that must hold on every path. A session below the token bound is under the
// bound however full its window is, and the percentage is consulted only when no token
// bound is given.
func BoundVerdict(record map[string]any, pct, threshold float64, tokens *float64) *bool {
	if tokens == nil {
		over := pct >= threshold
		return &over
	}
	used := UsedTokens(record, pct)
	if used == nil {
		return nil
	}
	over := float64(*used) >= *tokens
	return &over
}

// BoundLabel is the bound as printed — the in-force bound, which is the one a gate's own
// output carries.
//
// ⚠️ **Only the bound that can actually fire is named.** Printing "70% or 200k tokens" while
// the percentage cannot fire below the token bound would describe a gate this code does not
// have — a reader would check the percentage half and find it inert.
func BoundLabel(threshold float64, tokens *float64) string {
	if tokens == nil {
		return fmt.Sprintf("%.0f%%", threshold)
	}
	return fmt.Sprintf("%.0fk tokens", *tokens/1000)
}

// truthy reads a JSON-ish boolean field.
func truthy(value any) bool {
	switch typed := value.(type) {
	case bool:
		return typed
	case nil:
		return false
	case float64:
		return typed != 0
	case int:
		return typed != 0
	case int64:
		return typed != 0
	case string:
		return typed != ""
	}
	return true
}

// number reads a JSON-ish numeric field.
func number(value any) float64 {
	switch typed := value.(type) {
	case float64:
		return typed
	case int:
		return float64(typed)
	}
	return 0
}
