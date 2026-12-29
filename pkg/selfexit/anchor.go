// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package selfexit

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/bborbe/claude-supervisor/pkg"
	"github.com/bborbe/claude-supervisor/pkg/goalclosureread"
)

// pagesTimeout bounds one vault-api read. It is longer than the client's default,
// which suits a tick that comes round again; an exit is asked for once.
const pagesTimeout = 30 * time.Second

func newPageReader() PageReader {
	client := pkg.VaultAPIClientFromEnv(pkg.VaultAPIURL())
	client.Timeout = pagesTimeout
	return client
}

// PageReader reads vault pages. An outage is an error, never an empty list.
//
// ⚠️ A page whose frontmatter does not parse is served without its session id or
// left out, so its claim is invisible here. That frees the session only when
// another page of its own is finished, or when its own session-close ended clean.
type PageReader interface {
	ListFields(ctx context.Context, kind string, fields []string) ([]pkg.VaultAPIRow, error)
	Page(ctx context.Context, kind, id, vault string) (pkg.VaultAPIPage, error)
}

// pageFields is what each list is asked for; a field that is missing here arrives
// empty without an error. Goals and topics serve no `phase_raw` / `defer_date_raw`
// and refuse a request that names them.
var pageFields = map[string][]string{
	"task": {
		"id", "vault", "title", "status", "phase", "phase_raw", "claude_session_id",
		"metrics_sessions", "defer_date", "defer_date_raw",
	},
	"goal":  {"id", "vault", "title", "status", "claude_session_id", "metrics_sessions", "defer_date"},
	"topic": {"id", "vault", "title", "status", "claude_session_id", "metrics_sessions", "defer_date"},
}

// page is one vault page that records this session.
type page struct {
	kind string // "task", "goal" or "topic"
	row  pkg.VaultAPIRow
}

func (p page) label() string {
	if p.kind == "task" {
		return p.row.Title + ".md"
	}
	return p.kind + " " + p.row.Title
}

func (p page) deferDate() string { return firstNonEmpty(p.row.DeferDateRaw, p.row.DeferDate) }

// pageScan is every page of one kind that records the session. All of them are
// kept, not the first: pages stay stamped after they end, so one session can hold a
// completed page and a live one, and the live one must decide.
type pageScan struct {
	held   []page // `claude_session_id` is this session
	handed []page // listed only under `metrics_sessions`, and owned by a successor
	left   []page // the same, but still open and owned by nobody
}

// finishedReason names why the session's work is over, or why it is not proven.
func (d Deps) finishedReason(ctx context.Context, sid string, target terminal) (reason, refusal string) {
	tasks, refusal := d.scanPages(ctx, "task", sid)
	if refusal != "" {
		return "", refusal
	}
	if target.headless {
		// A headless SDK query has no pane of its own and inherits its spawner's
		// $WEZTERM_PANE, so exiting would close the spawner's tab. Its process ends
		// with its turn, so it refuses on every anchor, finished or not.
		return "", d.headlessRefusal(ctx, sid, tasks)
	}
	if len(tasks.held) > 0 {
		// Held tasks decide alone, even over a live goal or topic: a session that
		// opened a goal and then worked its task stays stamped on both, and must be
		// able to close when the task is done.
		return d.heldTasksReason(ctx, sid, tasks.held)
	}
	var pages pageScan
	for _, kind := range []string{"goal", "topic"} {
		scan, refusal := d.scanPages(ctx, kind, sid)
		if refusal != "" {
			return "", refusal
		}
		pages.held = append(pages.held, scan.held...)
		pages.handed = append(pages.handed, scan.handed...)
		pages.left = append(pages.left, scan.left...)
	}
	pages.left = append(pages.left, tasks.left...)
	switch {
	case len(pages.held) > 0:
		return d.heldPagesReason(sid, pages.held)
	case len(tasks.handed) > 0:
		return "handed off to " + orNone(tasks.handed[0].row.SessionID), ""
	case len(pages.handed) > 0:
		p := pages.handed[0]
		return fmt.Sprintf("%s handed off to %s (session %s)", p.label(), orNone(p.row.SessionID), sid), ""
	case len(pages.left) > 0:
		p := pages.left[0]
		return "", fmt.Sprintf("%s is %s, lists session %s and has no owner — nothing proves the work is finished",
			p.label(), orNone(p.row.Status), sid)
	}
	return d.noPageReason(ctx, sid, target)
}

// headlessRefusal names the page a headless SDK query is anchored on, when one is
// readable. An unreadable list names no page: the refusal is the same either way.
func (d Deps) headlessRefusal(ctx context.Context, sid string, tasks pageScan) string {
	label := ""
	for _, p := range slices.Concat(tasks.held, tasks.handed) {
		label = p.label()
		break
	}
	for _, kind := range []string{"goal", "topic"} {
		if label != "" {
			break
		}
		scan, refusal := d.scanPages(ctx, kind, sid)
		if refusal != "" {
			continue
		}
		for _, p := range slices.Concat(scan.held, scan.handed) {
			label = p.label()
			break
		}
	}
	if label == "" {
		label = "session " + sid
	}
	return fmt.Sprintf("%s: this session is a headless SDK query with no pane of its own "+
		"— it inherits its spawner's $WEZTERM_PANE, so exiting would close that tab", label)
}

// heldTasksReason requires every held task to be finished or parked. A session can
// carry a completed task and a live one; the live one must win.
func (d Deps) heldTasksReason(ctx context.Context, sid string, held []page) (string, string) {
	reasons := make([]string, 0, len(held))
	for _, task := range held {
		label := task.label()
		ok, verdict := taskVerdict(task, d.Now)
		if ok && task.row.Status == "completed" {
			ok, verdict = d.boxesVerdict(ctx, task, verdict)
		}
		if !ok {
			return "", label + ": " + verdict
		}
		if refusal := d.parkGuard(sid, label, verdict); refusal != "" {
			return "", refusal
		}
		reasons = append(reasons, label+" is "+verdict)
	}
	return strings.Join(reasons, "; "), ""
}

func (d Deps) heldPagesReason(sid string, held []page) (string, string) {
	reasons := make([]string, 0, len(held))
	for _, p := range held {
		label := p.label()
		ok, verdict := pageVerdict(p, d.Now)
		if !ok {
			return "", label + ": " + verdict
		}
		if refusal := d.parkGuard(sid, label, verdict); refusal != "" {
			return "", refusal
		}
		reasons = append(reasons, label+" is "+verdict)
	}
	return fmt.Sprintf("%s (session %s)", strings.Join(reasons, "; "), sid), ""
}

const parkedPrefix = "parked until "

func taskVerdict(task page, now time.Time) (bool, string) {
	status, deferDate := task.row.Status, task.deferDate()
	if status == "aborted" {
		return true, status
	}
	if status == "in_progress" && deferDate != "" {
		return parkVerdict("task is in_progress", deferDate, now)
	}
	if status != "completed" {
		return false, fmt.Sprintf("task status is %s, not completed or aborted", orNone(status))
	}
	if phase := firstNonEmpty(task.row.PhaseRaw, task.row.Phase); phase != "done" {
		return false, fmt.Sprintf("task is completed but phase is %s, not done", orNone(phase))
	}
	return true, status
}

// boxesVerdict refuses a completed task whose page still carries open boxes.
func (d Deps) boxesVerdict(ctx context.Context, task page, verdict string) (bool, string) {
	content, err := d.Pages.Page(ctx, task.kind, task.row.ID, task.row.Vault)
	if err != nil {
		return false, fmt.Sprintf("its page is unreadable (%v) — open boxes cannot be ruled out", err)
	}
	// The same boxes `vault-cli task complete` refuses on: `-`, `*` or `+` bullets.
	if open := goalclosureread.VerbOpenBoxes(content.Body); open > 0 {
		return false, fmt.Sprintf("task is completed but carries %d open box(es)", open)
	}
	return true, verdict
}

// pageVerdict is the goal/topic rule. The task rule does not transfer: a goal or
// topic stays `in_progress` across many sessions and its boxes describe the page's
// whole life, so gating on them would make every manager refuse.
func pageVerdict(p page, now time.Time) (bool, string) {
	status, deferDate := p.row.Status, p.deferDate()
	if ended(status) {
		return true, status
	}
	if deferDate != "" {
		return parkVerdict(fmt.Sprintf("%s is %s", p.kind, orNone(status)), deferDate, now)
	}
	return false, fmt.Sprintf("this session still holds the %[1]s (claude_session_id) and its status is "+
		"%[2]s with no future defer_date — a %[1]s outlives its sessions, "+
		"so only a handover, a completed/aborted page or a park frees it", p.kind, orNone(status))
}

func ended(status string) bool { return status == "completed" || status == "aborted" }

func parkVerdict(state, deferDate string, now time.Time) (bool, string) {
	instant, ok := deferInstant(deferDate)
	if !ok {
		return false, fmt.Sprintf("%s and defer_date '%s' is not a future instant "+
			"— a date-only, offset-less or unparseable value is not a park", state, deferDate)
	}
	if !instant.After(now) {
		return false, fmt.Sprintf("%s and defer_date '%s' has already elapsed", state, deferDate)
	}
	return true, parkedPrefix + deferDate
}

// deferLayouts all carry an offset. A date-only or offset-less value names no
// instant, and guessing one would let a stale row free its session.
var deferLayouts = []string{
	time.RFC3339, "2006-01-02T15:04:05Z0700", "2006-01-02T15:04Z07:00",
	"2006-01-02 15:04:05Z07:00", "2006-01-02 15:04Z07:00",
}

// goTimeLayout is how vault-api serves an unquoted goal or topic `defer_date`. A
// bare date arrives in it as midnight UTC, which therefore names no instant.
const goTimeLayout = "2006-01-02 15:04:05 -0700"

func deferInstant(value string) (time.Time, bool) {
	for _, layout := range deferLayouts {
		if instant, err := time.Parse(layout, value); err == nil {
			return instant, true
		}
	}
	if len(value) > len(goTimeLayout) && !strings.HasSuffix(value, " 00:00:00 +0000 UTC") {
		if instant, err := time.Parse(goTimeLayout, value[:len(goTimeLayout)]); err == nil {
			return instant, true
		}
	}
	return time.Time{}, false
}

// scanPages collects one kind's pages that record sid. A failed read refuses.
func (d Deps) scanPages(ctx context.Context, kind, sid string) (scan pageScan, refusal string) {
	rows, err := d.Pages.ListFields(ctx, kind, pageFields[kind])
	if err != nil {
		return pageScan{}, fmt.Sprintf("%s pages unreadable (%v) — one could be this session's live claim", kind, err)
	}
	for _, row := range rows {
		switch p := (page{kind: kind, row: row}); {
		case row.SessionID == sid:
			scan.held = append(scan.held, p)
		case !slices.Contains(row.MetricsSessions, sid):
		case row.SessionID != "" || ended(row.Status):
			scan.handed = append(scan.handed, p)
		default:
			scan.left = append(scan.left, p)
		}
	}
	return scan, ""
}

func orNone(value string) string {
	if value == "" {
		return "(none)"
	}
	return value
}
