// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package sessioncensus

import (
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"
)

// logStampLayout is the Python's `%Y-%m-%dT%H:%M:%S%z` — no colon in the
// offset.
const logStampLayout = "2006-01-02T15:04:05-0700"

// LogLine renders the one line a run appends to the census log.
//
// Format, frozen: the manager round reads `tok 15m manager=` out of it and a
// missing line fails that round.
//
//	<stamp> claude-session-census: ok total=<n> series=<n> <stats> | <mix> | tok 15m manager=<sum> worker=<sum> | fleet <note>
func LogLine(c Census, stats Stats, fleetNote string) string {
	return fmt.Sprintf(
		"%s claude-session-census: ok total=%d series=%d %s | %s | tok 15m manager=%d worker=%d | fleet %s",
		c.Now.Format(logStampLayout),
		len(c.Sessions),
		len(sessionMix(c.Sessions)),
		statsSlot(c, stats),
		mixSlot(c.Sessions),
		roleTokens(c.Sessions, RoleManager),
		roleTokens(c.Sessions, ""),
		fleetNote,
	)
}

// FleetNote renders the `fleet` slot: the published counts, the classifier's
// failure, and — prefixed — the reason a bounded read did not finish.
func FleetNote(c Census) string {
	var note string
	if c.Fleet != nil {
		note = fmt.Sprintf("%d rows, %d absent untimed", fleetRowTotal(c.Fleet), c.FleetUntimed)
	} else {
		note = "unavailable: " + c.FleetErr
	}
	if c.Partial {
		note = "partial: " + c.PartialReason + "; " + note
	}
	return note
}

// FailLine renders the only other line a run may write: a hard failure, with
// no `tok` slot, because a run that pushed nothing has no token sum to report.
func FailLine(now time.Time, reason string) string {
	return now.Format(logStampLayout) + " claude-session-census: FAIL " + reason
}

// FlushLine renders the line a run writes after replaying buffered payloads.
//
// Format, frozen: `replayed=<n>` is how many payloads were replayed, `sha256` is
// their hashes oldest first (so the last one is the newest body pushed), and
// `last_success` is the newest replayed payload's own capture epoch — which sits
// inside the outage window, not at the flush. A re-render at flush time would
// report the flush clock instead, which is the difference this line exists to
// make visible.
func FlushLine(now time.Time, entries []Entry) string {
	hashes := make([]string, 0, len(entries))
	var last int64
	for _, entry := range entries {
		hashes = append(hashes, entry.Hash)
		last = entry.Stamp
	}
	return fmt.Sprintf(
		"%s claude-session-census: FLUSH replayed=%d sha256=%s last_success=%d",
		now.Format(logStampLayout),
		len(entries),
		strings.Join(hashes, ","),
		last,
	)
}

// fleetRowTotal sums every published count.
func fleetRowTotal(fleet *Fleet) int {
	total := 0
	for _, roles := range fleet.Counts {
		for _, states := range roles {
			for _, count := range states {
				total += count
			}
		}
	}
	return total
}

// statsSlot renders the stats slot, sorted by key.
func statsSlot(c Census, stats Stats) string {
	ids := distinctSessionIDs(c.Sessions)
	values := map[string]int{
		"anchored":                 stats.Anchored,
		"subjects":                 stats.Subjects,
		"ids":                      ids,
		"tok_sessions":             ids,
		"defaulted_kind":           countSessions(c.Sessions, func(s Session) bool { return s.DefaultedKind }),
		"defaulted_mode":           countSessions(c.Sessions, func(s Session) bool { return s.DefaultedMode }),
		"invalid_entrypoint":       countSessions(c.Sessions, func(s Session) bool { return s.InvalidEntrypoint }),
		"invalid_manager_headless": countSessions(c.Sessions, func(s Session) bool { return s.InvalidManagerHeadless }),
		"manager_named":            countSessions(c.Sessions, func(s Session) bool { return s.ManagerNamed }),
	}
	keys := make([]string, 0, len(values))
	for key := range values {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	parts := make([]string, 0, len(keys))
	for _, key := range keys {
		parts = append(parts, key+"="+strconv.Itoa(values[key]))
	}
	return strings.Join(parts, " ")
}

// mixSlot renders the session mix, sorted by the tuple.
func mixSlot(sessions []Session) string {
	mix := sessionMix(sessions)
	keys := make([][4]string, 0, len(mix))
	for key := range mix {
		keys = append(keys, key)
	}
	sort.Slice(keys, func(i, j int) bool { return tupleLess(keys[i], keys[j]) })
	parts := make([]string, 0, len(keys))
	for _, key := range keys {
		parts = append(parts, strings.Join(key[:], "/")+"="+strconv.Itoa(mix[key]))
	}
	return strings.Join(parts, " ")
}

// sessionMix counts the distinct (kind, mode, role, task_mode) tuples.
func sessionMix(sessions []Session) map[[4]string]int {
	mix := make(map[[4]string]int, len(sessions))
	for _, session := range sessions {
		mix[[4]string{session.Kind, session.Mode, session.Role, session.TaskMode}]++
	}
	return mix
}

// roleTokens sums output tokens over sessions of one role. An empty role sums
// every session that is not a manager.
func roleTokens(sessions []Session, role string) int {
	total := 0
	for _, session := range sessions {
		if role == "" {
			if session.Role == RoleManager {
				continue
			}
		} else if session.Role != role {
			continue
		}
		total += session.OutputTokens
	}
	return total
}

// distinctSessionIDs counts the non-empty session ids.
func distinctSessionIDs(sessions []Session) int {
	seen := make(map[string]bool, len(sessions))
	for _, session := range sessions {
		if session.SessionID != "" {
			seen[session.SessionID] = true
		}
	}
	return len(seen)
}

// countSessions counts the sessions satisfying predicate.
func countSessions(sessions []Session, predicate func(Session) bool) int {
	count := 0
	for _, session := range sessions {
		if predicate(session) {
			count++
		}
	}
	return count
}
