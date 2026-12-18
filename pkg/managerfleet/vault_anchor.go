// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package managerfleet

import (
	"context"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/bborbe/claude-supervisor/pkg"
)

// anchorKinds are the three page kinds a session can be anchored to, in the same
// order the vault-api serves them.
var anchorKinds = []string{"task", "goal", "topic"}

// taskTerminal is `close-worker.py`'s TERMINAL, which includes `hold` — the
// operator's own decision, not an absence of one.
var taskTerminal = map[string]bool{
	"completed": true,
	"aborted":   true,
	"hold":      true,
}

// pageClosable is `PAGE_CLOSABLE`, the goal/topic rule. Narrower than the task set
// on purpose, and wider than "finished": `hold` is the operator's park — the page
// is not being worked, so the session holding it must not keep a fleet slot. It is
// not a finished page, which is why this is named closable rather than terminal:
// the flag survives, and the flagged tick reopens the row when the hold is lifted.
var pageClosable = map[string]bool{
	"completed": true,
	"aborted":   true,
	"hold":      true,
}

// productionTouchingMarker is the checkbox marker that declares an operator gate.
const productionTouchingMarker = "⚠️ production-touching"

// cardIDPattern is the 32-hex attention card id, word-bounded the way
// `close-worker.py`'s CARD_ID_RE is.
var cardIDPattern = regexp.MustCompile(`\b[0-9a-f]{32}\b`)

// anchorRow is the part of one page row the close path's anchor questions read.
//
// The cache used to hold the whole VaultAPIRow (every projected field, its
// slices and decoded strings) and a second kinds map for the lifetime of the
// process — 21.08 MiB of the daemon's live heap on v0.493.0 (profile 18:17:22,
// pid 39899). Three questions read only these fields, so the cache keeps only
// them: a page's identity and kind, its status, its running state and its defer
// date.
type anchorRow struct {
	id         string
	kind       string
	vault      string
	status     string
	running    bool
	runningSet bool
	deferDate  string
	cardID     string
}

// anchorFieldsByKind is the projection load() asks vault-api for, per kind.
// Every field the anchor reads must be named here — a projected row carries only
// the fields requested, and a missing field arrives empty with no error.
//
// `running_set` is served on all three projections since vault-api v0.84.0 and
// `card_id` since PR #189. A vault-api older than that answers 400
// `unknown_field` for a field it does not serve, so load() retries with
// anchorFieldsLegacyByKind and keeps working until the build is upgraded.
var anchorFieldsByKind = map[string][]string{
	"task":  {"id", "vault", "status", "claude_session_id", "defer_date", "running", "running_set", "card_id"},
	"goal":  {"id", "vault", "status", "claude_session_id", "defer_date", "running", "running_set", "card_id"},
	"topic": {"id", "vault", "status", "claude_session_id", "defer_date", "running", "running_set", "card_id"},
}

// anchorFieldsLegacyByKind is the fallback projection for a vault-api that
// answers 400 unknown_field for a newer field. It drops `running_set` for task
// (served since v0.84.0) and `card_id` for every kind (served since PR #189);
// goal/topic keep `running_set`, which predates both. On that fallback a task's
// absent-vs-false running distinction and the card_id check read as absent —
// the same degraded answer as a page carrying neither field — so the close path
// keeps answering instead of refusing every row with task-unresolved.
var anchorFieldsLegacyByKind = map[string][]string{
	"task":  {"id", "vault", "status", "claude_session_id", "defer_date", "running"},
	"goal":  {"id", "vault", "status", "claude_session_id", "defer_date", "running", "running_set"},
	"topic": {"id", "vault", "status", "claude_session_id", "defer_date", "running", "running_set"},
}

// VaultAnchor answers the close path's anchor questions from the vault API.
//
// It reads the row index ONCE and caches it, because the three questions are
// asked about one session in a single close and each would otherwise walk three
// kinds.
type VaultAnchor struct {
	Client pkg.VaultAPIClient
	// Now is the clock a `defer_date` is compared against. Nil reads time.Now.
	Now func() time.Time

	once     sync.Once
	rows     map[string]anchorRow
	complete bool
}

// Sessions is `find_tasks` reduced to "which session ids does any page carry".
//
// `complete` false means a read failed: the search proved nothing, which is NOT
// the same as "nothing anchors it" and must read as `task-unresolved`.
func (a *VaultAnchor) Sessions(context.Context) (map[string]bool, bool) {
	a.load()
	carried := make(map[string]bool, len(a.rows))
	for sessionID := range a.rows {
		carried[sessionID] = true
	}
	return carried, a.complete
}

// Open reports whether the session's page is non-terminal — that is, whether it
// REFUSES the close.
//
// `close-worker.py`'s terminal rule has three arms, and all three are checked
// here: a terminal status (the task and goal/topic sets differ), a future
// `defer_date`, and an operator stand-down (`running: false`). Implementing only
// the status arm would refuse a task the operator deliberately stopped, and would
// refuse a goal the operator parked on `hold` — whose session must not keep a slot.
//
// The page's `running` field is the only stand-down signal: an absent `running`
// is never a stand-down. Every kind's row carries the absent-vs-false distinction
// in its `running_set` projection.
func (a *VaultAnchor) Open(ctx context.Context, sessionID string) bool {
	a.load()
	row, ok := a.rows[sessionID]
	if !ok {
		// A load that could not read every kind cannot prove the session is
		// unanchored: fail CLOSED and refuse the close rather than read an
		// unreadable index as terminal.
		return !a.complete
	}
	terminal := taskTerminal
	if row.kind != "task" {
		terminal = pageClosable
	}
	if terminal[strings.ToLower(strings.TrimSpace(row.status))] {
		return false
	}
	if row.runningSet && !row.running {
		// The operator's own stand-down.
		return false
	}
	if state, _, err := pkg.DeferState(ctx, row.deferDate, a.now()); err == nil &&
		state == pkg.DeferDeferred {
		return false
	}
	return true
}

// now is the clock the defer comparison uses.
func (a *VaultAnchor) now() time.Time {
	if a.Now != nil {
		return a.Now()
	}
	return time.Now()
}

// GateUncarded is `uncarded_gate()`: a declared operator gate with no card.
//
// A page that cannot be read answers FALSE — "cannot tell" — so the caller falls
// through to the generic `task-not-terminal` refusal. That still refuses; it is
// only less specific, and inventing a gate would refuse a task that has none.
func (a *VaultAnchor) GateUncarded(ctx context.Context, sessionID string) bool {
	a.load()
	row, ok := a.rows[sessionID]
	if !ok || row.kind == "" {
		return false
	}
	page, err := a.Client.Page(ctx, row.kind, row.id, row.vault)
	if err != nil {
		return false
	}
	if !GateDeclared(page.Body) {
		return false
	}
	return !CardRecorded(row.cardID, page.Body)
}

// load reads the row index once.
func (a *VaultAnchor) load() {
	a.once.Do(func() {
		a.rows = map[string]anchorRow{}
		if a.Client == nil {
			return
		}
		complete := true
		for _, kind := range anchorKinds {
			// A background context is deliberate: load() is called from the three
			// interface methods, which do not all carry one, and the reads are
			// bounded by the client's own timeout.
			rows, err := a.Client.ListFields(context.Background(), kind, anchorFieldsByKind[kind])
			if err != nil {
				// An older vault-api answers 400 unknown_field for a projection field
				// it does not serve; retry with the legacy projection so the close
				// path keeps answering until the build is upgraded.
				rows, err = a.Client.ListFields(
					context.Background(), kind, anchorFieldsLegacyByKind[kind],
				)
			}
			if err != nil {
				complete = false
				continue
			}
			for _, row := range rows {
				if row.SessionID == "" {
					continue
				}
				a.rows[row.SessionID] = anchorRow{
					id:         row.ID,
					kind:       kind,
					vault:      row.Vault,
					status:     row.Status,
					running:    row.Running,
					runningSet: row.RunningSet,
					deferDate:  row.DeferDate,
					cardID:     row.CardID,
				}
			}
		}
		a.complete = complete
	})
}

// LastProgressLine is `last_progress_line()`: the last non-empty line of the
// page's `# Progress` section, or "" when the section is absent or empty.
//
// Both heading levels are recognised: a structured task writes `# Progress`, a
// page following the vault's no-H1 rule writes `## Progress`. The section ends
// at the next heading of either level.
func LastProgressLine(body string) string {
	lines := strings.Split(body, "\n")
	start := -1
	for index, line := range lines {
		if trimmed := strings.TrimSpace(line); trimmed == "# Progress" || trimmed == "## Progress" {
			start = index + 1
			break
		}
	}
	if start < 0 {
		return ""
	}
	tail := ""
	for _, line := range lines[start:] {
		if strings.HasPrefix(line, "# ") || strings.HasPrefix(line, "## ") {
			break
		}
		if trimmed := strings.TrimSpace(line); trimmed != "" {
			tail = trimmed
		}
	}
	return tail
}

// heldAwaitingPhrases is `HELD_AWAITING_PHRASES`: the free-text fallback arm of
// `gate_declared()`. It is best-effort by design — a worker that words its hold
// differently slips past it, and that costs only the specific message, not the
// refusal.
var heldAwaitingPhrases = []string{
	"held for the operator's explicit go-ahead",
	"held for the operator",
	"waiting on the operator",
}

// GateDeclared is `gate_declared()`: a task checkbox naming a production-touching
// or operator-only step, or a last progress line carrying a held-awaiting phrase.
func GateDeclared(body string) bool {
	for _, line := range strings.Split(body, "\n") {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "- [ ] ") && strings.Contains(trimmed, productionTouchingMarker) {
			return true
		}
	}
	tail := LastProgressLine(body)
	if tail == "" {
		return false
	}
	lowered := strings.ToLower(tail)
	for _, phrase := range heldAwaitingPhrases {
		if strings.Contains(lowered, phrase) {
			return true
		}
	}
	return false
}

// CardRecorded is `card_recorded()`: a card id by either convention — the
// typed `card_id` field, or a 32-hex token in the body's last progress line.
func CardRecorded(cardID, body string) bool {
	if strings.TrimSpace(cardID) != "" {
		return true
	}
	tail := LastProgressLine(body)
	return tail != "" && cardIDPattern.MatchString(tail)
}
