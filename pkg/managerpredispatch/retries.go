// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package managerpredispatch

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/bborbe/claude-supervisor/pkg"
	"github.com/bborbe/claude-supervisor/pkg/reapcloser"
)

// crashLoopWindow is the 30-minute crash-loop cap agents/goal-drive.md puts on
// last_auto_resume: a second auto-resume is withheld inside the window and owed
// once it has passed.
const crashLoopWindow = 30 * time.Minute

var (
	gatingHeadingRe = regexp.MustCompile(`^# (Success Criteria|Definition of Done|Completion Gate)\s*$`)
	topHeadingRe    = regexp.MustCompile(`^# `)
	gatingBoxRe     = regexp.MustCompile(`^\s*-\s*\[([ /xX])\]`)
)

// retryReasons returns one reason per drive-leg retry that is due on this tree
// and that no digest input re-triggers: the 30-minute crash-loop auto-resume,
// and the repeated reap notice for a finished worker whose closer is still
// OPEN. The frozen-tree predicate must not answer FROZEN while either is due —
// a skipped drive would silence the fleet's self-healing path.
func (e *gateEnv) retryReasons(vault string, tracked []*task, now time.Time) []string {
	reasons := []string{}
	for _, item := range tracked {
		if reason, ok := e.crashLoopRetryReason(vault, item, now); ok {
			reasons = append(reasons, reason)
		}
		if reason, ok := e.reapRetryReason(vault, item); ok {
			reasons = append(reasons, reason)
		}
	}
	sort.Strings(reasons)
	return reasons
}

// crashLoopRetryReason reports a dead orphan whose crash-loop window has
// expired: a task whose last_auto_resume (the page's typed field, read from
// vault-api's frontmatter object) is at least 30 minutes old, still in_progress
// in planning or execution, with no live session. A task whose last_auto_resume
// is younger than the window is withheld by the crash-loop cap and is not due.
// A task with no last_auto_resume (never auto-resumed) or an unparseable one is
// due: the cap cannot hold without a stamp, so the gate's first auto-resume is
// owed. A newly dead worker also moves the live digest through the liveness
// input; this covers the retry that fires once the stored dead state has
// settled.
//
// The check deliberately over-approximates the auto-resume gate's other
// clauses (blocked_by, shared ids, roster, transcript staleness, mode, remote):
// a false NOT-FROZEN costs one sweep, while a false FROZEN would silence a due
// retry.
func (e *gateEnv) crashLoopRetryReason(vault string, item *task, now time.Time) (string, bool) {
	if item.Liveness != livenessNone {
		return "", false
	}
	if strings.TrimSpace(item.Status) != "in_progress" {
		return "", false
	}
	switch strings.TrimSpace(item.Phase) {
	case "planning", "execution":
	default:
		return "", false
	}
	if item.Stopped {
		return "", false
	}
	if strings.Trim(item.Session, `'"`) == "" && len(item.Sessions) == 0 {
		return "", false
	}
	if state, _, err := pkg.DeferState(e.ctx, item.DeferDate, now); err == nil && state == pkg.DeferDeferred {
		return "", false
	}
	page, ok := e.taskPage(vault, item)
	if !ok {
		return retryInputsUnreadableReason(item), true
	}
	stamp := strings.TrimSpace(page.lastAutoResume)
	if stamp == "" {
		return fmt.Sprintf(
			"crash-loop auto-resume due for %s (no last_auto_resume — never auto-resumed)",
			pyRepr(item.Name)), true
	}
	parsed, hasStamp, err := pkg.ParseDeferDate(e.ctx, stamp)
	if err != nil || !hasStamp {
		return fmt.Sprintf(
			"crash-loop auto-resume due for %s (unreadable last_auto_resume %s)",
			pyRepr(item.Name), pyRepr(stamp)), true
	}
	if now.Sub(parsed) < crashLoopWindow {
		return "", false
	}
	return fmt.Sprintf(
		"crash-loop auto-resume due for %s (last_auto_resume %s, now %s)",
		pyRepr(item.Name), pyRepr(stamp), pyTimeISO(float64(now.UnixNano())/1e9),
	), true
}

// reapRetryReason reports a finished worker whose last closer is still OPEN:
// status completed, phase done, zero open gating boxes, a live session, and a
// closer the canonical reap rule still reaps — OPEN, or UNREADABLE, because a
// failed closer read never suppresses a reap (agents/goal-drive.md § fourth
// read). Only CLOSED (closed clean) and PARKED (parked on the operator)
// withhold the notice.
func (e *gateEnv) reapRetryReason(vault string, item *task) (string, bool) {
	if strings.ToLower(strings.TrimSpace(item.Status)) != "completed" {
		return "", false
	}
	if strings.TrimSpace(item.Phase) != "done" {
		return "", false
	}
	if item.Liveness != livenessLive {
		return "", false
	}
	sid := strings.Trim(item.Session, `'"`)
	if sid == "" && len(item.Sessions) > 0 {
		sid = strings.Trim(item.Sessions[0], `'"`)
	}
	if sid == "" {
		return "", false
	}
	page, ok := e.taskPage(vault, item)
	if !ok {
		return retryInputsUnreadableReason(item), true
	}
	if openGatingBoxes(page.body) != 0 {
		return "", false
	}
	verdict, line := reapcloser.Classify(sid, e.projectsDir())
	if verdict != reapcloser.Open && verdict != reapcloser.Unreadable {
		return "", false
	}
	return fmt.Sprintf("reap notice due for %s (%s)", pyRepr(item.Name), line), true
}

// retryInputsUnreadableReason is the fail-open reason when the page a retry
// check reads cannot be fetched: an unreadable read is never evidence that no
// retry is due, so the predicate answers NOT-FROZEN and the drive runs.
func retryInputsUnreadableReason(item *task) string {
	return fmt.Sprintf(
		"retry inputs unreadable for %s (task page read failed) — cannot confirm no retry is due",
		pyRepr(item.Name),
	)
}

// taskPage is the part of the vault-api page the retry checks read: the body
// (gating boxes) and the typed last_auto_resume stamp. The stamp comes from
// the page's typed field because vault-api's record body is the markdown after
// the closing frontmatter fence and carries no frontmatter.
type taskPage struct {
	body           string
	lastAutoResume string
}

// taskPage returns the task page: from the task when the row read already
// fetched it, otherwise fetched once and cached for the run.
func (e *gateEnv) taskPage(vault string, item *task) (taskPage, bool) {
	if item.PageLoaded {
		return taskPage{body: item.Body, lastAutoResume: item.LastAutoResume}, true
	}
	if page, ok := e.pages[item.Name]; ok {
		return page, true
	}
	page, err := vaultAPIClient().Page(e.ctx, "task", item.ID, vaultNameOf(vault))
	if err != nil {
		return taskPage{}, false
	}
	if e.pages == nil {
		e.pages = map[string]taskPage{}
	}
	e.pages[item.Name] = taskPage{body: page.Body, lastAutoResume: page.LastAutoResume}
	return e.pages[item.Name], true
}

// projectsDir is the transcript root reapcloser reads: the same override and
// default as claude-wrapper reap-closer.
func (e *gateEnv) projectsDir() string {
	if dir := strings.TrimSpace(os.Getenv("REAP_CLOSER_PROJECTS_DIR")); dir != "" {
		return dir
	}
	return filepath.Join(e.home, ".claude", "projects")
}

// openGatingBoxes counts the open boxes the reap test reads: the open boxes
// under the gating headings, or every open box when the page carries none —
// the same fallback agents/goal-drive.md's jq probe uses.
func openGatingBoxes(body string) int {
	open, total, sections := gatingBoxes(body)
	if sections == 0 {
		return countOpenBoxes(body)
	}
	if total == 0 {
		return 0
	}
	return open
}

// gatingBoxes counts the open and total boxes under the gating headings.
// sections is 0 when the page has none, which is not the same as none open.
func gatingBoxes(body string) (open, total, sections int) {
	inside := false
	for _, line := range strings.Split(body, "\n") {
		if topHeadingRe.MatchString(line) {
			inside = gatingHeadingRe.MatchString(line)
			if inside {
				sections++
			}
			continue
		}
		if !inside {
			continue
		}
		if match := gatingBoxRe.FindStringSubmatch(line); match != nil {
			total++
			if match[1] == " " || match[1] == "/" {
				open++
			}
		}
	}
	return open, total, sections
}

// countOpenBoxes counts every open checkbox in the page body.
func countOpenBoxes(body string) int {
	open := 0
	for _, line := range strings.Split(body, "\n") {
		if match := gatingBoxRe.FindStringSubmatch(line); match != nil &&
			(match[1] == " " || match[1] == "/") {
			open++
		}
	}
	return open
}
