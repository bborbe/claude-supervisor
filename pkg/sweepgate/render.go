// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package sweepgate

import (
	"context"
	"fmt"
	"os"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/bborbe/claude-supervisor/pkg/jumplink"
)

// sessionCellRe matches a cell that is exactly a `[<sid8>]` token. Only that
// shape is ever resolved to a jump link; a fleet table's Session cell carries a
// session NAME and must not be linked from its own text.
var sessionCellRe = regexp.MustCompile(`^\[([0-9a-fA-F]{6,8})\]$`)

// noLinksValues are the BOX_TABLE_NO_LINKS spellings that disable jump links.
var noLinksValues = map[string]bool{"1": true, "true": true, "yes": true, "on": true}

// SessionCell renders the Session column: `[<sid8>]` alive, `(<sid8>)` not
// alive, `—` no id ever recorded.
//
// `—` is a PROVENANCE claim, never a liveness one: it is returned only when the
// whole id set is empty. `parked` is alive (the session holds a socket waiting on
// a gate), so it takes the live-shaped cell.
func SessionCell(t Task) string {
	ids := t.SessionIDs
	if ids == nil {
		if t.Session != "" {
			ids = []string{t.Session}
		}
	}
	if len(ids) == 0 {
		return "—"
	}
	sid := t.Session
	if sid == "" {
		sid = ids[len(ids)-1]
	}
	short := shortSessionID(sid)
	if t.Liveness == LivenessLive || t.Liveness == LivenessParked {
		return "[" + short + "]"
	}
	return "(" + short + ")"
}

// shortSessionID keeps the first eight characters of a session id.
func shortSessionID(sid string) string {
	runes := []rune(sid)
	if len(runes) <= 8 {
		return sid
	}
	return string(runes[:8])
}

// Marker is the frame's first line: the clock, the subject, the row count, the
// per-bucket tally and the verdict.
func Marker(cfg Config, prepared Prepared, changed bool) string {
	now := cfg.Now.Now().Time()
	counts := map[string]int{}
	for _, task := range prepared.Tasks {
		_, key := Bucket(now, prepared.Holds, task)
		counts[key]++
	}
	parts := make([]string, 0, len(BucketOrder))
	for _, key := range BucketOrder {
		if counts[key] > 0 {
			parts = append(parts, fmt.Sprintf("%d %s", counts[key], Glyphs[key]))
		}
	}
	verdict := "no change"
	if changed {
		verdict = "change"
	}
	return fmt.Sprintf("%s ✓ %s — %d tasks · %s · %s",
		now.Format("15:04"), cfg.Subject, len(prepared.Tasks),
		strings.Join(parts, " · "), verdict)
}

// RenderTable draws the grouped box: one row per level, carried by indent alone.
//
// The root is flush left on BOTH branches. On the topic branch the root is the
// topic, a goal sits three spaces down and a task six; on the goal branch the
// goal IS the root and its tasks sit three spaces down. The goal branch therefore
// emits no synthetic topic row — that row drew the goal name twice.
//
// A task naming several member goals is listed once, under its first member goal.
// A task matching no member goal goes under one `(declared directly — no member
// goal)` row. A goal owning no tasks is skipped entirely.
//
// `now` is read once and passed to every Bucket and StatusLabel call, so one
// render cannot bucket two rows against two clocks.
func RenderTable(ctx context.Context, cfg Config, prepared Prepared, _ bool) (string, error) {
	now := cfg.Now.Now().Time()
	branch := prepared.Snapshot.Branch
	members := prepared.Snapshot.Members

	goalDepth, taskDepth := "   ", "      "
	if branch != "topic" {
		goalDepth, taskDepth = "", "   "
	}

	rows := make([][]string, 0, len(prepared.Tasks)+2)
	if branch == "topic" {
		rows = append(rows, topicRow(cfg, now))
	}

	groups := make(map[string][]Task, len(members))
	for _, member := range members {
		groups[member] = nil
	}
	ungrouped := make([]Task, 0)
	for _, task := range prepared.Tasks {
		placed := false
		for _, goal := range task.Goals {
			if _, ok := groups[goal]; ok {
				groups[goal] = append(groups[goal], task)
				placed = true
				break
			}
		}
		if !placed {
			ungrouped = append(ungrouped, task)
		}
	}

	for _, member := range members {
		owned := groups[member]
		if len(owned) == 0 {
			continue
		}
		rows = append(rows, goalRow(cfg, now, member, goalDepth))
		for _, task := range owned {
			rows = append(rows, taskRow(now, prepared.Holds, task, taskDepth))
		}
	}

	if len(ungrouped) > 0 {
		rows = append(rows, []string{
			goalDepth + "(declared directly — no member goal)", "—", "—", "—", "—",
		})
		for _, task := range ungrouped {
			rows = append(rows, taskRow(now, prepared.Holds, task, taskDepth))
		}
	}

	return renderBoxWithURLs(FrameHeader, rows, HeaderWidths, linkResolver(ctx, cfg, prepared)), nil
}

// topicRow renders the topic root row.
//
// The page is read through the index, not from disk. A missing page or an
// unreachable index both render the tallies as "—", which is what an unreadable
// page rendered before — the row is a display, not a verdict, so it degrades
// rather than failing the whole frame.
func topicRow(cfg Config, now time.Time) []string {
	doc := subjectPageDoc(cfg, "23 Topics/"+cfg.Subject+".md")
	sc := CheckboxCount(doc.Body, "Success Criteria")
	gate := CheckboxCount(doc.Body, "Completion Gate")
	return []string{
		cfg.Subject,
		"—",
		StatusLabel(now, Task{Status: "in_progress"}),
		"—",
		fmt.Sprintf("SC %s · Gate %s", sc, gate),
	}
}

// goalRow renders one member-goal row from its own page, read through the index.
func goalRow(cfg Config, now time.Time, member, depth string) []string {
	doc := subjectPageDoc(cfg, "24 Goals/"+member+".md")
	status := "in_progress"
	if doc.Status != "" {
		status = doc.Status
	}
	return []string{
		depth + member,
		"—",
		StatusLabel(now, Task{Status: status}),
		"—",
		CheckboxCount(doc.Body, "Success Criteria"),
	}
}

// taskRow renders one task row at the given depth.
func taskRow(now time.Time, holds map[string]Hold, task Task, depth string) []string {
	label, _ := Bucket(now, holds, task)
	phase := task.Phase
	if phase == "" {
		phase = "—"
	}
	met := task.Met
	if met == "" {
		met = "—"
	}
	return []string{depth + task.Name, SessionCell(task), label, phase, met}
}

// readOptional returns a page's text, or "" when it cannot be read. An
// unreadable topic or goal page contributes empty text, never an error.
// subjectPageText returns a goal or topic page's raw markdown, read through the
// index rather than from disk.
//
// It is deliberately lenient: a missing page, an unwired source and an index
// outage all return "". The callers are two display rows whose only use of the
// text is a checkbox tally, and a frame that refused to render because one goal
// page was momentarily unreadable would hide every other row with it. The tick's
// own fail-closed path is the task scan, which returns an error and skips.
func subjectPageDoc(cfg Config, relPath string) PageDocument {
	if cfg.SubjectPages == nil {
		return PageDocument{}
	}
	ctx, cancel := context.WithTimeout(context.Background(), DefaultReadTimeout)
	defer cancel()
	doc, found, err := cfg.SubjectPages.Page(ctx, cfg.Vault, relPath)
	if err != nil || !found {
		return PageDocument{}
	}
	return doc
}

// scalarString renders one frontmatter value as the scalar a label needs.
//
// Frontmatter arrives as `map[string]any`, so a value can be a string, a number
// or a bool; `%v` covers all three and an absent key yields "".
func scalarString(value any) string {
	if value == nil {
		return ""
	}
	return fmt.Sprintf("%v", value)
}

// heldLabelPrefix is the prefix every HELD Status cell carries (HeldLabel).
const heldLabelPrefix = "⏸️ HELD — "

// HeldSelfCheck renders the HELD overlay self-check line for a rendered frame.
//
// rendered counts the HELD Status cells in the table text the frame actually
// rendered, and held counts the tracked rows whose session the hold store holds.
// When the two disagree the line names the discrepancy with a ⚠️ marker, so a
// dropped overlay is never silent.
func HeldSelfCheck(table string, prepared Prepared) string {
	rendered := strings.Count(table, heldLabelPrefix)
	held := 0
	for _, task := range prepared.Tasks {
		if _, ok := holdEntry(prepared.Holds, task.Session); ok {
			held++
		}
	}
	if rendered != held {
		return fmt.Sprintf("⚠️ HELD mismatch: %d rendered · %d held in store", rendered, held)
	}
	return fmt.Sprintf("HELD: %d rendered · %d held in store", rendered, held)
}

// Frame assembles the marker, the box two spaces under it, the HELD self-check
// line and the action lines two spaces under the box.
func Frame(ctx context.Context, cfg Config, prepared Prepared, changed bool) (string, error) {
	table, err := RenderTable(ctx, cfg, prepared, changed)
	if err != nil {
		return "", err
	}
	actions, err := ActionLines(ctx, cfg, prepared)
	if err != nil {
		return "", err
	}
	lines := make([]string, 0, len(actions)+3)
	lines = append(lines, Marker(cfg, prepared, changed))
	lines = append(lines, "  "+strings.ReplaceAll(table, "\n", "\n  "))
	lines = append(lines, "  "+HeldSelfCheck(table, prepared))
	for _, action := range actions {
		lines = append(lines, "  "+action)
	}
	return strings.Join(lines, "\n"), nil
}

// linkResolver returns the per-cell jump-link resolver for one render.
//
// It resolves each `[<sid8>]` prefix at most once, and every failure — an
// unresolved pane, a non-numeric pane, a URL that is not http — yields no link,
// so the cell renders plain. BOX_TABLE_NO_LINKS disables the whole thing.
//
// The session-to-pane resolution is ONE read per render (PaneResolver), not one
// `wezterm cli list` per cell: a table of N live sessions used to pay N spawns.
func linkResolver(ctx context.Context, cfg Config, prepared Prepared) func(string) string {
	if noLinksValues[strings.ToLower(strings.TrimSpace(os.Getenv("BOX_TABLE_NO_LINKS")))] {
		return func(string) string { return "" }
	}
	resolver := &PaneResolver{
		RegistryDir: cfg.RegistryDir,
		Records:     recordedPanes(prepared.Feed),
	}
	cache := map[string]string{}
	return func(cell string) string {
		match := sessionCellRe.FindStringSubmatch(strings.TrimSpace(StripLinks(cell)))
		if match == nil {
			return ""
		}
		sid := match[1]
		if url, ok := cache[sid]; ok {
			return url
		}
		url := resolveJumpURL(ctx, resolver, sid)
		cache[sid] = url
		return url
	}
}

// recordedPanes narrows the feed to the (session, pane) pairs a jump link prefers.
//
// The feed keeps one record per session, so this is one pair per session and
// carries no ordering question.
func recordedPanes(feed map[string]FeedRecord) []RecordedPane {
	out := make([]RecordedPane, 0, len(feed))
	for _, rec := range feed {
		if rec.Pane == "" || rec.SessionID == "" {
			continue
		}
		out = append(out, RecordedPane{SessionID: rec.SessionID, Pane: rec.Pane})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].SessionID < out[j].SessionID })
	return out
}

// resolveJumpURL turns a session-id prefix into a jump URL in two hops: the
// ported pane resolution, then the in-process jump-link port (`pkg/jumplink`,
// the port of `scripts/jump-link.py`).
func resolveJumpURL(
	ctx context.Context,
	resolver *PaneResolver,
	sid string,
) string {
	pane, _ := resolver.Pane(ctx, sid)
	if pane == "" {
		return ""
	}
	if _, convErr := strconv.Atoi(pane); convErr != nil {
		return ""
	}
	url := strings.TrimSpace(jumplink.Render(jumplink.DefaultDeps(), pane, false))
	if !strings.HasPrefix(url, "http://") && !strings.HasPrefix(url, "https://") {
		return ""
	}
	return url
}
