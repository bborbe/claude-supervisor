// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package contextusage

import (
	"fmt"
	"io"
	"sort"
	"strings"
)

// Row is one session's report line.
type Row struct {
	SID         string
	Pct         float64
	Rec         map[string]any
	Pane        string
	Addressable bool
	Phantom     bool
	Alive       bool
	Blocked     bool
	Busy        bool
	Self        bool
	Detail      string
}

// RowDeps are the three reads the row build needs.
type RowDeps struct {
	Context  map[string]map[string]any
	Needs    map[string]map[string]any
	Tools    map[string]map[string]any
	Live     map[string]bool
	Sessions map[string]bool
	// Self is this session's id, or "".
	Self string
}

// BuildRows turns the stores into report rows, highest fill first.
func BuildRows(deps RowDeps) []Row {
	rows := make([]Row, 0, len(deps.Context))
	for sid, record := range deps.Context {
		pct, ok := record["used_percentage"]
		if !ok || pct == nil {
			continue
		}
		need := deps.Needs[sid]
		tool := deps.Tools[sid]
		// A stale tool entry (no PostToolUse) is not proof of an in-flight call, but it is
		// the only signal on disk; treat it as busy and let the manager confirm on the pane.
		kind, _ := need["kind"].(string)
		blocked := kind == "permission" || kind == "question"
		busy := len(tool) > 0
		// Python's `d.get("pane") or n.get("pane") or t.get("pane")` falls through on any
		// falsy value (None, "", 0, False), not only None.
		pane := firstTruthy(record["pane"], need["pane"], tool["pane"])
		display, addressable, phantom := PaneState(pane, deps.Live)
		// A pane id outlives its session and is reused by a later one, so a record whose
		// session is no longer registered must not carry a pane address. UNKNOWN keeps the
		// row instead of sweeping it — an unreadable registry proves nothing.
		alive := deps.Sessions == nil || deps.Sessions[sid]
		if !alive {
			display, addressable = "—", false
		}
		detail, _ := need["detail"].(string)
		rows = append(rows, Row{
			SID: sid, Pct: number(pct), Rec: record, Pane: display,
			Addressable: addressable, Phantom: phantom, Alive: alive,
			Blocked: blocked, Busy: busy,
			Self: deps.Self != "" && sid == deps.Self, Detail: detail,
		})
	}
	// ⚠️ **Ties break on the session id, so the report is REPRODUCIBLE.** Sorting on the
	// percentage alone leaves equal rows in Go map-iteration order, which is randomised —
	// two runs of the same census print different orders, and every diff and every eyeball
	// comparison becomes noise. The Python's tie order came from `glob` and was stable on a
	// given machine; this is stable on every machine.
	sort.SliceStable(rows, func(a, b int) bool {
		if rows[a].Pct != rows[b].Pct {
			return rows[a].Pct > rows[b].Pct
		}
		return rows[a].SID < rows[b].SID
	})
	return rows
}

// Options are the report's filters.
type Options struct {
	Threshold   float64
	Tokens      *float64
	Over        *float64
	Compactable bool
}

// Render prints the report and returns the exit code.
func Render(out io.Writer, rows []Row, opts Options, live, sessions map[string]bool, now float64) int {
	if len(rows) == 0 {
		_, _ = fmt.Fprintln(out, "No context data yet — the statusline publishes it on its next redraw.")
		return 0
	}
	verdicts := make(map[string]*bool, len(rows))
	for _, row := range rows {
		verdicts[row.SID] = BoundVerdict(row.Rec, row.Pct, opts.Threshold, opts.Tokens)
	}
	shown := rows
	if opts.Over != nil {
		filtered := make([]Row, 0, len(rows))
		for _, row := range rows {
			if row.Pct >= *opts.Over {
				filtered = append(filtered, row)
			}
		}
		shown = filtered
	} else if opts.Compactable || opts.Tokens != nil {
		// ⚠️ An UNKNOWN verdict is SHOWN rather than filtered out — it is the answer the
		// bound could not produce, and hiding it would read as "under".
		filtered := make([]Row, 0, len(rows))
		for _, row := range rows {
			if v := verdicts[row.SID]; v == nil || *v {
				filtered = append(filtered, row)
			}
		}
		shown = filtered
	}
	if opts.Compactable {
		filtered := make([]Row, 0, len(shown))
		for _, row := range shown {
			if IsCandidate(rowMap(row)) {
				filtered = append(filtered, row)
			}
		}
		shown = filtered
	}

	if live == nil {
		_, _ = fmt.Fprintln(out, "⚠️  `wezterm cli list` unreadable — pane ids withheld. A pane "+
			"that cannot be checked is UNKNOWN: not live, and not gone either.")
	}
	if sessions == nil {
		_, _ = fmt.Fprintln(out, "⚠️  session registry unreadable — session liveness UNKNOWN. "+
			"Every record is kept: a session that cannot be checked is not proven gone.")
	}
	_, _ = fmt.Fprintf(out, "Context usage (%d of %d sessions, highest first)\n", len(shown), len(rows))
	_, _ = fmt.Fprintf(out, "Bound in force: %s\n", BoundLabel(opts.Threshold, opts.Tokens))
	for _, row := range shown {
		name := sessionName(row)
		used := UsedTokens(row.Rec, row.Pct)
		toks := "    ?k/   ?k"
		if used != nil {
			toks = fmt.Sprintf("%5.0fk/%0.0fk", float64(*used)/1000, number(row.Rec["context_window_size"])/1000)
		}
		flag := " "
		if row.Blocked {
			flag = "⌛"
		} else if row.Busy {
			flag = "⚙"
		}
		_, _ = fmt.Fprintf(out, " %s %5.0f%%  %s  %s  %-34s  pane %4s  %s\n",
			flag, row.Pct, Bar(row.Pct, 10), toks, name, row.Pane,
			Age(number(row.Rec["ts"]), now))
	}

	over, unknown, cand := []Row{}, []Row{}, []Row{}
	for _, row := range rows {
		switch v := verdicts[row.SID]; {
		case v == nil:
			unknown = append(unknown, row)
		case *v:
			over = append(over, row)
			if IsCandidate(rowMap(row)) {
				cand = append(cand, row)
			}
		}
	}
	label := BoundLabel(opts.Threshold, opts.Tokens)
	if len(over) > 0 {
		_, _ = fmt.Fprintf(out, "\n⚠️  Over %s: %d\n", label, len(over))
		for _, row := range over {
			_, _ = fmt.Fprintf(out, "   %5.0f%%  %-40s  pane %4s  %s\n",
				row.Pct, sessionName40(row), row.Pane, why(row))
		}
	}
	if len(unknown) > 0 {
		_, _ = fmt.Fprintf(out, "\n⚠️  Window UNKNOWN — %d session(s) cannot be judged against "+
			"the %s bound, so none is offered. UNKNOWN is not 'under': the record carries no "+
			"context_window_size.\n", len(unknown), label)
		for _, row := range unknown {
			_, _ = fmt.Fprintf(out, "   %5.0f%%  %-40s  pane %4s  window unknown\n",
				row.Pct, sessionName40(row), row.Pane)
		}
	}
	if len(cand) > 0 {
		_, _ = fmt.Fprintf(out, "\n♻️  Compaction candidates (%d) — idle and over threshold. "+
			"Confirm the composer is empty on the pane before sending.\n", len(cand))
		for _, row := range cand {
			_, _ = fmt.Fprintf(out, "   %5.0f%%  pane %4s  %s\n", row.Pct, row.Pane, sessionName50(row))
		}
	}
	return 0
}

// why is the per-row explanation printed in the over-bound section.
func why(row Row) string {
	switch {
	case row.Self:
		return "this session — never a candidate"
	case !row.Alive:
		return "session gone — not compactable"
	case row.Blocked:
		return "blocked"
	case row.Busy:
		return "in a tool call"
	case row.Phantom:
		return "pane gone — not compactable"
	case !row.Addressable:
		return "pane unverified — not compactable"
	}
	return "idle — compactable"
}

// rowMap adapts a Row for IsCandidate.
func rowMap(row Row) map[string]any {
	return map[string]any{
		"blocked": row.Blocked, "busy": row.Busy, "self": row.Self,
		"alive": row.Alive, "addressable": row.Addressable,
	}
}

// firstTruthy returns the first truthy value, mirroring Python's `a or b or c`.
func firstTruthy(values ...any) any {
	for _, value := range values {
		if truthy(value) {
			return value
		}
	}
	return nil
}

// sidPrefix is Python's `sid[:8]` — never panics on a short session id.
func sidPrefix(sid string) string {
	runes := []rune(sid)
	if len(runes) <= 8 {
		return sid
	}
	return string(runes[:8])
}

// sessionName is the row's display name, truncated to 34.
func sessionName(row Row) string {
	name, _ := row.Rec["session_name"].(string)
	if name == "" {
		name = sidPrefix(row.SID)
	}
	return truncate(name, 34)
}

// sessionName40 is the same, truncated to 40.
func sessionName40(row Row) string {
	name, _ := row.Rec["session_name"].(string)
	if name == "" {
		name = sidPrefix(row.SID)
	}
	return truncate(name, 40)
}

// sessionName50 is the same, truncated to 50.
func sessionName50(row Row) string {
	name, _ := row.Rec["session_name"].(string)
	if name == "" {
		name = sidPrefix(row.SID)
	}
	return truncate(name, 50)
}

// truncate cuts a name to at most n characters.
func truncate(value string, n int) string {
	runes := []rune(value)
	if len(runes) <= n {
		return value
	}
	return string(runes[:n])
}

// SelfPct prints this session's own fill level and returns the exit code.
//
// ⚠️ **`UNKNOWN`, never a sentence.** The flag answers from the context store alone,
// before the empty-store early return, so a caller parsing this output never receives prose
// where a percentage belongs.
func SelfPct(out io.Writer, ctx map[string]map[string]any, sessionID string) int {
	var pct any
	if sessionID != "" {
		if record, ok := ctx[sessionID]; ok {
			pct = record["used_percentage"]
		}
	}
	if pct == nil {
		_, _ = fmt.Fprintln(out, "UNKNOWN")
		return 0
	}
	_, _ = fmt.Fprintf(out, "%.0f\n", number(pct))
	return 0
}

// unused keeps strings imported for the truncate helper's package.
var _ = strings.TrimSpace
