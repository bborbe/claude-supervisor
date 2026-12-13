// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package notifygate

import "strings"

// Truncate shortens a rendered gate line for the one-line reports, as the Python's `[:60]` did.
func Truncate(text string, limit int) string {
	if limit <= 0 {
		return ""
	}
	runes := []rune(text)
	if len(runes) <= limit {
		return text
	}
	return string(runes[:limit])
}

// OrUnknown names a missing store item id rather than printing an empty field.
func OrUnknown(value string) string {
	if value == "" {
		return "unknown"
	}
	return value
}

// LossTail renders the ", N unresolved" / ", N ambiguous" tail shared by the two summary lines.
func LossTail(unresolved, ambiguous int) string {
	tail := ""
	if unresolved > 0 {
		tail += ", " + itoa(unresolved) + " unresolved"
	}
	if ambiguous > 0 {
		tail += ", " + itoa(ambiguous) + " ambiguous"
	}
	return tail
}

// JoinDelivered renders the `; `-joined delivered list that ends the round's summary line.
func JoinDelivered(delivered []string) string {
	return strings.Join(delivered, "; ")
}

// RegistryLookup adapts the name→session-id registry to the PaneLookup seam InHoldWindow takes.
//
// It exists so the Hold question can be asked with the same seam in production and in a test: the
// caller passes the real registry, a test passes a map literal.
func RegistryLookup(registry map[string]string) PaneLookup {
	return func(target string, listing []Pane) (any, bool) {
		pane := SessionPane(target, listing, registry)
		if pane == nil {
			return nil, false
		}
		return pane, true
	}
}

// GateBuckets is the per-gate classification a store read produces.
type GateBuckets struct {
	// ItemIDs is key → the store item id the gate resolved to.
	ItemIDs map[string]string
	// Suppressed is key → the foreign stamp that suppresses this gate.
	Suppressed map[string]Stamp
	// Unresolved is the keys with no open store item at all.
	Unresolved []string
	// Ambiguous is the keys whose session holds 2+ items the tiebreak could not pick between.
	Ambiguous []string
	// AmbiguousCounts is key → how many candidate items the session held.
	AmbiguousCounts map[string]int
}

// ClassifyGates resolves every gate against one store reading.
//
// ⚠️ **`nil` from GateItem covers TWO situations and they are reported differently.** No item at
// all is a genuine absence — the accepted cost of retiring the local stamp ledger. Two or more
// items the tiebreak could not pick between is a session that DOES hold items, and reporting that
// as an absence hides a de-dup loss behind a clean-looking row. Keeping the two apart is the point.
func ClassifyGates(items []Item, current map[string]Gate, me string) GateBuckets {
	buckets := GateBuckets{
		ItemIDs:         map[string]string{},
		Suppressed:      map[string]Stamp{},
		AmbiguousCounts: map[string]int{},
	}
	for key, gate := range current {
		item := GateItem(gate, items)
		if item == nil {
			if candidates := GateCandidates(gate, items); len(candidates) > 1 {
				buckets.Ambiguous = append(buckets.Ambiguous, key)
				buckets.AmbiguousCounts[key] = len(candidates)
				continue
			}
			buckets.Unresolved = append(buckets.Unresolved, key)
			continue
		}
		buckets.ItemIDs[key] = item.String("item_id")
		if stamp := StoreStampOf(item, me); stamp != nil {
			buckets.Suppressed[key] = *stamp
		}
	}
	return buckets
}

// itoa is strconv.Itoa without the import in every caller.
func itoa(value int) string {
	if value == 0 {
		return "0"
	}
	digits := ""
	negative := value < 0
	if negative {
		value = -value
	}
	for value > 0 {
		digits = string(rune('0'+value%10)) + digits
		value /= 10
	}
	if negative {
		return "-" + digits
	}
	return digits
}
