// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package gateanswercheck

import "fmt"

// TierCeiling is the refusal a `--max-tier` caller gets for a card above its ceiling. It is
// a SKIP, not an escalate: the card is not refused outright, it is left for the
// gate-answerer, which is the party that may settle it.
//
// ⚠️ The ceiling is enforced at every ACTING step rather than only at the caller's own
// probe: the tier is re-read from the store on the answer call, so a payload edit between
// probe and answer can raise it while the `--expect` hash still matches.
func TierCeiling(reading map[string]any, maxTier string) (string, string) {
	tier, _ := reading["tier"].(string)
	reason, _ := reading["reason"].(string)
	if tier == "operator" {
		return Escalate, fmt.Sprintf("operator tier: %s", reason)
	}
	if tier != "allowlist" && tier != "manager" {
		return Escalate, fmt.Sprintf("unknown tier %q reads as operator", tier)
	}
	if _, known := tierRank[maxTier]; !known {
		return Skip, fmt.Sprintf("unknown max tier %q — refusing to widen the ceiling", maxTier)
	}
	if rank(tier) > rank(maxTier) {
		return Skip, fmt.Sprintf("tier %q is above this path's ceiling %q — left for the gate-answerer",
			tier, maxTier)
	}
	return "", ""
}

// rank orders the tiers, an unknown one ranking top (the strictest).
func rank(tier string) int {
	if value, ok := tierRank[tier]; ok {
		return value
	}
	return 3
}
