// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package managerfleet

import (
	"context"
	stderrors "errors"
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
	// operatorFlagged is the operator's own flag, which counts as running
	// whatever `running` says.
	operatorFlagged bool
	deferDate       string
	cardID          string
	// legacy reports that the row came from the fallback projection, which does
	// not serve `card_id` (any kind) and `running_set` (task). Open and
	// GateUncarded then read those two signals from the record endpoint's typed
	// fields so the close path answers as it did before the row projection
	// carried them.
	legacy bool
}

// anchorFieldsByKind is the projection load() asks vault-api for, per kind.
// Every field the anchor reads must be named here — a projected row carries only
// the fields requested, and a missing field arrives empty with no error.
//
// `running_set` is served on all three projections since vault-api v0.84.0 and
// `card_id` since PR #189. A vault-api older than that answers 400
// `unknown_field` for a field it does not serve, so load() retries with
// anchorFieldsLegacyByKind and keeps working until the build is upgraded. Only
// that refusal retries: any other error is a fault and stays a failed read.
var anchorFieldsByKind = map[string][]string{
	"task":  {"id", "vault", "status", "claude_session_id", "defer_date", "running", "running_set", "card_id", "flag", "flag_set_by"},
	"goal":  {"id", "vault", "status", "claude_session_id", "defer_date", "running", "running_set", "card_id", "flag", "flag_set_by"},
	"topic": {"id", "vault", "status", "claude_session_id", "defer_date", "running", "running_set", "card_id", "flag", "flag_set_by"},
}

// anchorFieldsLegacyByKind is the fallback projection for a vault-api that
// answers 400 unknown_field for a newer field. It drops `running_set` for task
// (served since v0.84.0) and `card_id` for every kind (served since PR #189);
// goal/topic keep `running_set`, which predates both. Rows read through this
// projection are marked legacy: Open reads a task's running state from the
// record endpoint's typed `Running`, and GateUncarded reads `card_id` from its
// typed `CardID`, so the close path keeps the answers it gave before the row
// projection carried those fields instead of refusing closes it previously
// allowed.
var anchorFieldsLegacyByKind = map[string][]string{
	"task":  {"id", "vault", "status", "claude_session_id", "defer_date", "running", "flag", "flag_set_by"},
	"goal":  {"id", "vault", "status", "claude_session_id", "defer_date", "running", "running_set", "flag", "flag_set_by"},
	"topic": {"id", "vault", "status", "claude_session_id", "defer_date", "running", "running_set", "flag", "flag_set_by"},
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
func (a *VaultAnchor) Sessions(ctx context.Context) (map[string]bool, bool) {
	a.load(ctx)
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
	a.load(ctx)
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
	running, runningSet := row.running, row.runningSet
	if row.kind == "task" && row.legacy {
		// The legacy task projection does not serve running_set, so the
		// absent-vs-false distinction comes from the record endpoint's typed
		// Running, as it did before the row projection carried running_set.
		page, err := a.Client.Page(ctx, row.kind, row.id, row.vault)
		if err != nil {
			// Cannot tell whether the task is non-terminal: fail CLOSED and refuse
			// the close rather than read an unreadable page as terminal.
			return true
		}
		running, runningSet = false, false
		if page.Running != nil {
			running, runningSet = *page.Running, true
		}
	}
	if runningSet && !running && !row.operatorFlagged {
		// The operator's own stand-down. The operator's flag outranks it.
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
	a.load(ctx)
	row, ok := a.rows[sessionID]
	if !ok || row.kind == "" {
		return false
	}
	page, err := a.Client.Page(ctx, row.kind, row.id, row.vault)
	if err != nil {
		return false
	}
	tail := a.lastLine(ctx, row, page.Body)
	if !GateDeclaredTail(page.Body, tail) {
		return false
	}
	cardID := row.cardID
	if row.legacy && cardID == "" {
		// The legacy projection does not serve card_id; the record endpoint's
		// typed CardID is the same page frontmatter the row would have carried.
		cardID = page.CardID
	}
	return !CardRecordedTail(cardID, tail)
}

// waitPageLogReader is the optional vault-api read for a page's log file. A
// client that does not serve it (an older client, a test fake) answers "no log
// file" and the page's `# Progress` section stays the source.
type waitPageLogReader interface {
	WaitPageLog(ctx context.Context, vault, kind, name string) (string, bool, error)
}

// lastLine returns the tail a gate or card check reads: the last line of the
// page's log file when the vault has one with entries, else the last line of
// the page's `# Progress` section.
func (a *VaultAnchor) lastLine(ctx context.Context, row anchorRow, body string) string {
	if reader, ok := a.Client.(waitPageLogReader); ok {
		if content, found, err := reader.WaitPageLog(ctx, row.vault, row.kind, row.id); err == nil && found {
			if tail := LastLogLine(content); tail != "" {
				return tail
			}
		}
	}
	return LastProgressLine(body)
}

// load reads the row index once.
func (a *VaultAnchor) load(ctx context.Context) {
	a.once.Do(func() {
		a.rows = map[string]anchorRow{}
		if a.Client == nil {
			return
		}
		complete := true
		// The row index is cached for the anchor's lifetime, so the read must
		// not inherit the first caller's cancellation: one cancelled request
		// would poison the cache for every later close. WithoutCancel keeps the
		// caller's values and drops only its cancellation.
		loadCtx := context.WithoutCancel(ctx)
		for _, kind := range anchorKinds {
			rows, err := a.Client.ListFields(loadCtx, kind, anchorFieldsByKind[kind])
			legacy := false
			if err != nil {
				// Only an older vault-api refusing a newer projection field
				// (400 unknown_field) retries with the legacy projection; any
				// other failure is a fault and must stay a failed read.
				if !stderrors.Is(err, pkg.ErrVaultAPIUnknownField) {
					complete = false
					continue
				}
				rows, err = a.Client.ListFields(loadCtx, kind, anchorFieldsLegacyByKind[kind])
				if err != nil {
					complete = false
					continue
				}
				legacy = true
			}
			for _, row := range rows {
				if row.SessionID == "" {
					continue
				}
				a.rows[row.SessionID] = anchorRow{
					id:              row.ID,
					kind:            kind,
					vault:           row.Vault,
					status:          row.Status,
					running:         row.Running,
					runningSet:      row.RunningSet,
					operatorFlagged: pkg.FlagKeepsRunning(row.Status, row.Flag, row.FlagSetBy),
					deferDate:       row.DeferDate,
					cardID:          row.CardID,
					legacy:          legacy,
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

// LastLogLine returns the last non-empty line of a log file's content, skipping
// the log frontmatter, or "" when the log holds no entry.
func LastLogLine(logText string) string {
	tail := ""
	for _, line := range strings.Split(logText, "\n") {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" || trimmed == "---" || strings.HasPrefix(trimmed, "page_type:") {
			continue
		}
		tail = trimmed
	}
	return tail
}

// GateDeclared is `gate_declared()`: a task checkbox naming a production-touching
// or operator-only step, or a last progress line carrying a held-awaiting phrase.
func GateDeclared(body string) bool {
	return GateDeclaredTail(body, LastProgressLine(body))
}

// GateDeclaredTail is GateDeclared with the tail line given by the caller — the
// log file's last line when the page has a log, else LastProgressLine(body).
func GateDeclaredTail(body, tail string) bool {
	for _, line := range strings.Split(body, "\n") {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "- [ ] ") && strings.Contains(trimmed, productionTouchingMarker) {
			return true
		}
	}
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
	return CardRecordedTail(cardID, LastProgressLine(body))
}

// CardRecordedTail is CardRecorded with the tail line given by the caller.
func CardRecordedTail(cardID, tail string) bool {
	if strings.TrimSpace(cardID) != "" {
		return true
	}
	return tail != "" && cardIDPattern.MatchString(tail)
}
