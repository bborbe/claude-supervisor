// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package sessioncensus

import (
	"context"
	"fmt"
	"strconv"
	"strings"

	"github.com/bborbe/errors"
)

const (
	// DailyCarrier names the carrier in the entry's heading and its schedule
	// line. It replaces the launchd label the Python quoted, because the
	// plist it named no longer exists.
	DailyCarrier = "`claude-wrapper` session-census-daily tick"
	// DailyEntryMarker is the substring every day-end entry's heading carries.
	// The per-date idempotence check matches a line that starts with
	// "## <date>" AND contains this marker, so no other dated entry is
	// mistaken for the census.
	DailyEntryMarker = "day-end idle census"
)

// dailyBucketOrder is the emission order of the activity buckets. A bucket
// with a zero count is omitted, so a quiet day prints a shorter line rather
// than a row of zeros.
var dailyBucketOrder = []string{
	"working", "light", "gated", "watching", "unclassified", "idle", "unknown",
}

// ActivitySession is one session as `session-activity.py --json` reported it.
// RenderDaily does not read these; the daily tick filters the slice to the
// idle, non-test-harness population.
type ActivitySession struct {
	SessionID   string
	Name        string
	Bucket      string
	TestSession bool
}

// Activity is the third instrument: the idle buckets and the two idle
// populations. IdleExcludingTestSessions is the population SC1 is measured
// over; IdleTotal is the raw bucket, quoted only beside it.
type Activity struct {
	WindowMin                 int
	Counts                    map[string]int
	IdleTotal                 int
	IdleExcludingTestSessions int
	RulePrefixes              []string
	RulePattern               string
	// Sessions is the probe's per-session rows in its own order. The daily
	// tick filters this slice to the idle, non-test-harness population.
	Sessions []ActivitySession
}

// IdleSession is one row of the entry's two lists. Parked is the reason the
// session is NOT closable — "parked: `status: hold` on <page>",
// "parked — <closer line>", "already closed — <closer line>" or
// "unreadable — <closer line>". Empty means a manager could have closed it.
type IdleSession struct {
	SessionID string
	Name      string
	Parked    string
}

// DailyInput is everything one entry renders from.
type DailyInput struct {
	// Stamp is "YYYY-MM-DD HH:MM", the minute the run happened.
	Stamp   string
	Carrier string
	// At is the configured wall-clock time, "23:55".
	At  string
	PID int
	// Total is the in-process live session count.
	Total int
	// Statuses is the registry status split (busy/idle/shell/waiting).
	Statuses map[string]int
	Activity Activity
	Idle     []IdleSession
}

// RenderDaily renders the day-end entry.
//
// Format, frozen: the heading names the date and DailyEntryMarker so a
// date-scoped grep finds exactly one entry per day. The renderer is pure — it
// reads no file, spawns nothing and reaches for no clock; its only error is a
// cancelled context.
func RenderDaily(ctx context.Context, in DailyInput) (string, error) {
	if ctx.Err() != nil {
		return "", errors.Wrap(ctx, ctx.Err(), "render daily entry")
	}
	lines := make([]string, 0, 12)
	lines = append(lines,
		"## "+in.Stamp+" — "+DailyEntryMarker+" ("+in.Carrier+")",
		"",
	)
	lines = append(lines, renderDailySchedule(in)...)
	lines = append(lines, "")
	lines = append(lines, renderDailyStatus(in)...)
	lines = append(lines, renderDailyBuckets(in)...)
	lines = append(lines, renderDailyPopulation(in)...)
	lines = append(lines, "")
	lines = append(lines, renderDailyLists(in)...)
	return strings.Join(lines, "\n") + "\n", nil
}

// renderDailySchedule renders the schedule line, naming the daemon tick.
func renderDailySchedule(in DailyInput) []string {
	return []string{
		"Schedule: " + in.Carrier + " · `--session-census-daily-at " + in.At +
			"` · daemon pid " + strconv.Itoa(in.PID) + ".",
	}
}

// renderDailyStatus renders the in-process census line and the registry status
// split.
func renderDailyStatus(in DailyInput) []string {
	return []string{
		fmt.Sprintf("- in-process snapshot → `claude_sessions_total %d`", in.Total),
		fmt.Sprintf("- registry `~/.claude/sessions/*.json`, pid-alive → `%s` of %d",
			dailyStatusSplit(in.Statuses), dailyStatusSum(in.Statuses)),
	}
}

// dailyStatusSplit renders the status counts sorted by key. An empty map reads
// `none`, because an absent split is not a zero count.
func dailyStatusSplit(statuses map[string]int) string {
	if len(statuses) == 0 {
		return "none"
	}
	keys := sortedKeys(statuses)
	parts := make([]string, 0, len(keys))
	for _, key := range keys {
		parts = append(parts, key+" "+strconv.Itoa(statuses[key]))
	}
	return strings.Join(parts, " · ")
}

// dailyStatusSum sums the status counts.
func dailyStatusSum(statuses map[string]int) int {
	total := 0
	for _, count := range statuses {
		total += count
	}
	return total
}

// renderDailyBuckets renders the activity bucket line.
func renderDailyBuckets(in DailyInput) []string {
	return []string{
		fmt.Sprintf("- `session-activity.py --json` (%d m window) → %s",
			in.Activity.WindowMin, dailyBucketText(in.Activity.Counts)),
	}
}

// dailyBucketText renders the non-zero buckets in dailyBucketOrder. Counts for
// keys outside the order are never rendered, because an unknown bucket is not
// a number the entry can explain.
func dailyBucketText(counts map[string]int) string {
	parts := make([]string, 0, len(dailyBucketOrder))
	for _, bucket := range dailyBucketOrder {
		if counts[bucket] == 0 {
			continue
		}
		parts = append(parts, bucket+" "+strconv.Itoa(counts[bucket]))
	}
	if len(parts) == 0 {
		return "no sessions"
	}
	return strings.Join(parts, " · ")
}

// renderDailyPopulation renders the SC1 population line.
func renderDailyPopulation(in DailyInput) []string {
	return []string{
		fmt.Sprintf(
			"- **idle: %d total · %d excluding test-harness sessions** — "+
				"the SC1 population (rule: prefixes %s + `%s`)",
			in.Activity.IdleTotal,
			in.Activity.IdleExcludingTestSessions,
			dailyPrefixes(in.Activity.RulePrefixes),
			dailyPattern(in.Activity.RulePattern),
		),
	}
}

// dailyPrefixes wraps every prefix in backticks. An empty slice reads none.
func dailyPrefixes(prefixes []string) string {
	if len(prefixes) == 0 {
		return "none"
	}
	parts := make([]string, 0, len(prefixes))
	for _, prefix := range prefixes {
		parts = append(parts, "`"+prefix+"`")
	}
	return strings.Join(parts, ", ")
}

// dailyPattern renders the rule pattern. An empty pattern reads ?.
func dailyPattern(pattern string) string {
	if pattern == "" {
		return "?"
	}
	return pattern
}

// renderDailyLists renders the two lists, closable then not closable,
// preserving the input order — the probe's order is the entry's order.
func renderDailyLists(in DailyInput) []string {
	var closable, blocked []IdleSession
	for _, session := range in.Idle {
		if session.Parked == "" {
			closable = append(closable, session)
			continue
		}
		blocked = append(blocked, session)
	}
	lines := make([]string, 0, len(closable)+len(blocked)+4)
	lines = append(lines,
		fmt.Sprintf("**Closable idle — %d** (live, idle, not parked):", len(closable)),
	)
	lines = append(lines, dailyRows(closable)...)
	lines = append(lines,
		"",
		fmt.Sprintf("**Not closable — %d**:", len(blocked)),
	)
	lines = append(lines, dailyRows(blocked)...)
	return lines
}

// dailyRows renders one list's rows, or the single line - none when empty.
func dailyRows(sessions []IdleSession) []string {
	if len(sessions) == 0 {
		return []string{"- none"}
	}
	lines := make([]string, 0, len(sessions))
	for _, session := range sessions {
		lines = append(lines, dailyRow(session))
	}
	return lines
}

// dailyRow renders one session row. The parked reason, when present, follows
// the name after an em dash.
func dailyRow(session IdleSession) string {
	name := session.Name
	if name == "" {
		name = "-"
	}
	row := fmt.Sprintf("- `%s` \"%s\"", dailyShortID(session.SessionID), name)
	if session.Parked != "" {
		row += " — " + session.Parked
	}
	return row
}

// dailyShortID is the first 8 characters of the id, the whole id when it is
// shorter than 8 (a slice would panic), and ? when it is empty.
func dailyShortID(id string) string {
	if id == "" {
		return "?"
	}
	if len(id) <= 8 {
		return id
	}
	return id[:8]
}
