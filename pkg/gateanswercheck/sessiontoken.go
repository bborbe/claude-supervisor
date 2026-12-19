// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package gateanswercheck

import "strings"

// ExpandSessionToken returns the open items a SESSION token names — a full session id, or
// its 8-hex prefix.
//
// ⚠️ This exists because the gate-answerer's evaluated set was empty for woken manager-tier
// gates. attention-controller's aged-gate wake types
// `attention gate: <sid8> (<label>): <detail>` — a session prefix in the slot the watcher
// step tells the manager to hand over as an item id — and the wake record carries no item
// id, so every one of those gates returned `skip | not a store item`. Measured 2026-11-29:
// 231 of 239 `rule=tier-manager` gates in a 15 h window were never checked by any answerer.
//
// A pane id never matches a producer id, so the tab-gate skip is unchanged: this returns
// nothing for one and the caller falls through to the existing verdict.
func ExpandSessionToken(token string, items []map[string]any) []map[string]any {
	if token == "" {
		return nil
	}
	want := strings.ToLower(token)
	prefixOnly := len(want) == 8
	var out []map[string]any
	for _, item := range items {
		producer, _ := item["producer_id"].(string)
		producer = strings.ToLower(producer)
		if producer == "" {
			continue
		}
		if producer == want || (prefixOnly && strings.HasPrefix(producer, want)) {
			out = append(out, item)
		}
	}
	return out
}
