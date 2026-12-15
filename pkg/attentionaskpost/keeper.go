// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package attentionaskpost

import "strings"

// KeeperFromOutput parses `owner.py --keeper` output into (tier, manager_sid) — the
// Python's `_keeper` parsing half.
//
// ⚠️ `cannot-tell` is UNKNOWN, not a tier. It degrades to ("unknown", ""), which must
// NOT fall through to the fleet rung: the rung that stopped the walk could not be
// measured, so a live manager may exist above this row.
//
// ⚠️ `NONE` / `-` / empty in the session field: a non-fleet tier then degrades to
// ("", ""), and only `fleet` keeps its tier with an empty session.
func KeeperFromOutput(out string) (string, string) {
	var lines []string
	for _, line := range strings.Split(out, "\n") {
		if strings.TrimSpace(line) != "" {
			lines = append(lines, line)
		}
	}
	tier := ""
	if len(lines) > 0 {
		tier = strings.TrimSpace(lines[0])
	}
	if tier == "cannot-tell" {
		return "unknown", ""
	}
	if tier != "goal" && tier != "topic" && tier != "fleet" {
		return "", ""
	}
	sid := ""
	if len(lines) > 1 {
		fields := strings.Split(lines[1], "\t")
		if len(fields) >= 4 {
			sid = strings.TrimSpace(fields[3])
		}
	}
	if sid == "NONE" || sid == "-" || sid == "" {
		if tier == "fleet" {
			return tier, ""
		}
		return "", ""
	}
	return tier, sid
}
