// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"
	"time"

	"github.com/bborbe/errors"
	libtime "github.com/bborbe/time"
)

// This file is the VERDICT half of `scripts/worker-keepalive.py`, ported to Go.
//
// The ladder is the script's, rung for rung:
//
//	page missing          → cannot-tell
//	status terminal       → jump
//	operator stop         → jump
//	status/phase parked   → jump
//	defer unreadable      → jump
//	defer deferred        → jump
//	no open boxes         → jump
//	goal/topic owner      → jump
//	no recorded id        → cannot-tell
//	probe undecidable     → cannot-tell
//	session LIVE          → jump
//	cap spent             → crash-loop
//	else                  → resume
//
// ⚠️ **The action ladder is what moved; the two probes did not.** Liveness is
// still `liveness-oracle.py --check` through `SessionLivenessProbe`, and owner
// selection is still the registry's names through `ResolveOwner`. Re-deriving
// either would put a second implementation of one judgement in the fleet.
//
// ⚠️ **The record half is already Go** (`pkg/worker_keepalive_record.go`), and it
// writes the Python's ledger shape. This decider READS that same ledger, so the
// cap keeps counting close→resume cycles across the cutover: a task mid-crash-loop
// when the Python was retired still reads `crash-loop` here.

// WorkerResumeCap is how many close→resume cycles one task may take with no
// progress before the verdict becomes `crash-loop`. It matches the script's
// `RESUME_CAP`.
const WorkerResumeCap = 3

// NewWorkerOwnerContext builds the OwnerContext a worker decider reads from the
// task→topic map and the subject pages' ownership.
//
// ⚠️ **Ownership comes from the subject PAGE's recorded session id and its loop
// state** — `owner.py`'s `_page_ownership` → `of_page` — never from registry
// labels: a tab title is not an ownership fact, and a manager whose title
// changed or whose recorded session rotated would read `not-owner` while it
// still owns the row, so its worker would be resumed. `PageOwnership` does the
// page read, the session probe, the loop probe and `VerdictOf` in one place.
//
// ⚠️ **A failed read is `cannot-tell`, never `not-owner`.** An unreadable topic
// map or page keeps the subject as its owner (`keepsAsOwner(nil)`), so a failed
// probe can never demote a live manager to the fleet and resume its worker.
func NewWorkerOwnerContext(
	ctx context.Context,
	vaultPath string,
	topicOf map[string]string,
	topicErr error,
) OwnerContext {
	return NewWorkerOwnerContextWithProbes(
		ctx, vaultPath, topicOf, topicErr, DefaultOwnershipProbes(),
	)
}

// NewWorkerOwnerContextWithProbes is NewWorkerOwnerContext over probes the
// caller built once for a whole tick, so every worker decision in the tick
// shares one manager-liveness transcript index and state cache instead of
// building a fresh one per decision.
func NewWorkerOwnerContextWithProbes(
	ctx context.Context,
	vaultPath string,
	topicOf map[string]string,
	topicErr error,
	probes OwnershipProbes,
) OwnerContext {
	ownershipOf := func(kind, name string) Ownership {
		return PageOwnership(ctx, probes, vaultPath, name, kind, "")
	}
	return OwnerContext{
		TopicOf:          topicOf,
		TopicUnreadable:  topicErr != nil,
		SubjectOwnership: ownershipOf,
		SubjectLive: func(kind, name string) *bool {
			own := ownershipOf(kind, name)
			switch own.Verdict {
			case OwnershipOwner:
				owner := true
				return &owner
			case OwnershipNotOwner:
				notOwner := false
				return &notOwner
			default:
				return nil
			}
		},
	}
}

// WorkerKeepaliveDecision is the verdict word, the reason line, and the session
// the page records.
type WorkerKeepaliveDecision struct {
	// Verdict is `jump` / `resume` / `crash-loop` / `cannot-tell`.
	Verdict string
	// Detail is the human line the script printed under the verdict.
	Detail string
	// SessionID is the page's `claude_session_id`, or "" when it records none.
	SessionID string
}

// WorkerKeepalivePage is one task page as vault-api serves it: the typed row
// plus the page body the open-box tally and the `# Progress` hash are read from.
//
// Log is the task's log file content when one exists and holds dated entries.
// The open-box tally still comes from the page body, but the progress hash is
// read from the log's entries — a worker that logs to its log file no longer
// writes `# Progress` on the page, so the page hash would read a working worker
// as making no progress.
type WorkerKeepalivePage struct {
	Row  VaultAPIRow
	Body string
	Log  string
}

// WorkerKeepalivePageProbe reads one task page from vault-api.
//
// found=false is "no such task row" (the decider answers cannot-tell with its
// detail); an error is an index outage, which the decider also folds to
// cannot-tell — never a resume.
type WorkerKeepalivePageProbe func(ctx context.Context) (WorkerKeepalivePage, bool, error)

// NewWorkerKeepaliveVaultAPIPageProbe builds the page probe over the vault-api
// list and record routes: the row comes from the vault's task list, and the body
// from the task record endpoint.
//
// `dir` is the vault's tasks folder (absolute, as `resolve-folders.py` returns
// it, or vault-relative); empty falls back to `25 Tasks`. Only a row directly
// inside that folder matches, so a same-named page in another folder can never
// be mistaken for the task.
func NewWorkerKeepaliveVaultAPIPageProbe(
	client VaultScopedTaskLister,
	lister VaultLister,
	vaultPath, dir, task string,
) WorkerKeepalivePageProbe {
	return func(ctx context.Context) (WorkerKeepalivePage, bool, error) {
		if client == nil || lister == nil {
			return WorkerKeepalivePage{}, false, ErrVaultAPIUnavailable
		}
		vault, err := VaultForPath(ctx, lister, vaultPath)
		if err != nil {
			return WorkerKeepalivePage{}, false, err
		}
		vaultName := vaultNameForSource(vault)
		if vaultName == "" {
			return WorkerKeepalivePage{}, false, nil
		}
		rows, err := client.ListVault(ctx, "task", vaultName)
		if err != nil {
			return WorkerKeepalivePage{}, false, err
		}
		return workerPageFromRows(ctx, client, vaultName, workerDirRelative(vaultPath, dir), task, rows, nil)
	}
}

// WorkerPageReader is the record-endpoint read the page probe makes once it has
// matched a row.
type WorkerPageReader interface {
	Page(ctx context.Context, kind, id, vault string) (VaultAPIPage, error)
}

// NewWorkerKeepaliveVaultAPIPageProbeFromRows builds the page probe from rows
// the caller already listed for the vault — one ListVault per vault per tick
// rather than one per task the tick decides. `rowsErr` is the list's own error,
// surfaced rather than read as an empty vault.
//
// `vaultPath` is the vault ROOT and `dir` its tasks folder (absolute, as
// `resolve-folders.py` returns it, or vault-relative) — the absolute folder is
// converted to the vault-relative path a row carries before matching.
func NewWorkerKeepaliveVaultAPIPageProbeFromRows(
	client WorkerPageReader,
	vaultPath, vaultName, dir, task string,
	rows []VaultAPIRow,
	rowsErr error,
) WorkerKeepalivePageProbe {
	return func(ctx context.Context) (WorkerKeepalivePage, bool, error) {
		if client == nil {
			return WorkerKeepalivePage{}, false, ErrVaultAPIUnavailable
		}
		return workerPageFromRows(
			ctx, client, vaultName, workerDirRelative(vaultPath, dir), task, rows, rowsErr,
		)
	}
}

// workerDirRelative renders a tasks folder as the vault-relative slash path a
// row carries, converting an absolute folder under vaultPath. Empty falls back
// to `25 Tasks`, the decider's default subject directory.
func workerDirRelative(vaultPath, dir string) string {
	dir = strings.TrimSpace(dir)
	if dir == "" {
		return "25 Tasks"
	}
	if filepath.IsAbs(dir) && vaultPath != "" {
		if rel, err := filepath.Rel(vaultPath, dir); err == nil {
			dir = rel
		}
	}
	return strings.Trim(filepath.ToSlash(dir), "/")
}

// workerPageFromRows finds the task row in `dir` and reads its body. A row
// outside `dir` is skipped even when its basename matches.
func workerPageFromRows(
	ctx context.Context,
	client WorkerPageReader,
	vaultName, dir, task string,
	rows []VaultAPIRow,
	rowsErr error,
) (WorkerKeepalivePage, bool, error) {
	if rowsErr != nil {
		return WorkerKeepalivePage{}, false, rowsErr
	}
	want := strings.TrimSpace(task) + ".md"
	wantDir := strings.Trim(filepath.ToSlash(strings.TrimSpace(dir)), "/")
	for _, row := range rows {
		path := strings.Trim(filepath.ToSlash(strings.TrimSpace(row.Path)), "/")
		if path == "" {
			continue
		}
		if wantDir != "" && filepath.Dir(path) != wantDir {
			continue
		}
		if !strings.EqualFold(filepath.Base(path), want) {
			continue
		}
		page, pageErr := client.Page(ctx, "task", row.ID, vaultName)
		if pageErr != nil {
			return WorkerKeepalivePage{}, false, pageErr
		}
		logContent, _, logErr := readTaskLog(ctx, client, vaultName, taskNameFromRow(row))
		if logErr != nil {
			return WorkerKeepalivePage{}, false, logErr
		}
		return WorkerKeepalivePage{Row: row, Body: page.Body, Log: logContent}, true, nil
	}
	return WorkerKeepalivePage{}, false, nil
}

// WorkerKeepaliveDecider decides one task page's keep-alive action.
type WorkerKeepaliveDecider struct {
	// VaultPath is the vault ROOT path (the script resolves it as a directory).
	VaultPath string
	// Task is the task page name.
	Task string
	// Session answers `liveness-oracle.py --check <id>`. Required.
	Session SessionLivenessProbe
	// Owner is the owner-resolution context: the task→topic map and the
	// registry-name liveness probe. `SubjectLive` MUST be non-nil; an unanswerable
	// registry is expressed by returning nil from it, which keeps a subject as its
	// owner and therefore never resumes.
	Owner OwnerContext
	// Page reads the task page's typed vault-api row and body. nil answers
	// cannot-tell — the decider never reads the page off disk.
	Page WorkerKeepalivePageProbe
	// Now is the instant the defer check is measured at. Zero means the wall clock.
	Now time.Time
}

// NewWorkerKeepaliveDecider builds a decider with the default clock.
func NewWorkerKeepaliveDecider(
	vaultPath, task string,
	session SessionLivenessProbe,
	owner OwnerContext,
) *WorkerKeepaliveDecider {
	return &WorkerKeepaliveDecider{
		VaultPath: vaultPath,
		Task:      task,
		Session:   session,
		Owner:     owner,
	}
}

// Decide runs the ladder. Every branch returns a verdict and a nil error: the
// script's exit code is not part of the contract its caller reads, and
// `cannot-tell` is an answer, not a failure.
func (d *WorkerKeepaliveDecider) Decide(ctx context.Context) (WorkerKeepaliveDecision, error) {
	if d.Session == nil {
		return WorkerKeepaliveDecision{}, errors.New(ctx, "worker keepalive needs a session probe")
	}
	if d.Page == nil {
		return workerDecision("cannot-tell", "no vault-api page probe wired", ""), nil
	}
	page, found, pageErr := d.Page(ctx)
	if pageErr != nil {
		return workerDecision("cannot-tell", pageErr.Error(), ""), nil
	}
	if !found {
		return workerDecision("cannot-tell", fmt.Sprintf("no task page at %s", d.Task), ""), nil
	}
	row, text := page.Row, page.Body

	status := row.Status
	if status == "completed" || status == "aborted" {
		return workerDecision("jump", fmt.Sprintf("task is %s; nothing to resume", status), ""), nil
	}
	// ⚠️ Ahead of the parked check, on the same footing as TERMINAL: the operator
	// ended this row deliberately, so a dead process is not a death to recover from.
	if IsStoppedRow(row) {
		return workerDecision("jump", "task is stopped by the operator; a stop is not a death", ""), nil
	}
	phase := row.Phase
	if workerParkedStatus(status) || workerParkedPhase(phase) {
		return workerDecision("jump", fmt.Sprintf(
			"task is parked (status %s, phase %s); a park is not a death", status, phase,
		), ""), nil
	}
	// ⚠️ Read the RAW scalar, not the parsed `defer_date`: vault-api's parsed
	// field is nil for a value it could not parse (fail-open: an unreadable defer
	// would read as absent and license a resume) and renders a date-only defer as
	// an instant, losing this decider's date-only-is-local-midnight grammar.
	deferValue := row.DeferDateRaw
	if row.DeferDateInvalid {
		return workerDecision("jump",
			"the defer_date could not be read — a defer this decider cannot read is not an invitation to resume",
			""), nil
	}
	deferState, _, deferErr := DeferState(ctx, deferValue, d.now())
	if deferErr != nil || deferState == DeferInvalid {
		return workerDecision("jump",
			"the defer_date could not be read — a defer this decider cannot read is not an invitation to resume",
			""), nil
	}
	if deferState == DeferDeferred {
		return workerDecision("jump", fmt.Sprintf(
			"task is deferred to %s; a snooze is not a death", Display(ctx, deferValue),
		), ""), nil
	}
	if workerOpenBoxes(text) == 0 {
		return workerDecision("jump", "no open boxes; the worker has nothing left to drive", ""), nil
	}

	// ⚠️ **A live lower tier defers the row, and that is the no-double-drive rule.**
	// Only the `fleet` answer licenses a resume here. The walk mirrors the
	// deleted `owner.keeper_detail()`: a definite owner keeps the row (`jump`), an
	// undecidable rung answers `cannot-tell` (never `jump`), and only a HANDS_UP
	// cause (`loop-unarmed`, `loop-wrong-branch`) at the goal rung continues.
	owner, cannotTell := d.ownerWalk(row.Goals)
	if cannotTell != nil {
		return workerDecision("cannot-tell", fmt.Sprintf(
			"%s %q → %s (%s); an undecidable owner read never hands the worker to the fleet leg",
			cannotTell.Kind, cannotTell.Name, cannotTell.Ownership.Verdict, cannotTell.Ownership.Reason,
		), ""), nil
	}
	if !owner.IsFleet() {
		return workerDecision("jump", fmt.Sprintf(
			"%s %q is an owner and keeps the row; the fleet leg does not resume it",
			owner.Kind, owner.Name,
		), ""), nil
	}

	// ⚠️ **An unreadable topic map is not proof that no topic owns the row.**
	// With `TopicOf` nil, a goal-less task whose only owner is its own topic
	// would fall straight to the fleet and be resumed while that topic manager
	// is live — the double-drive the Python refused as `cannot-tell`.
	if d.Owner.TopicUnreadable {
		return workerDecision("cannot-tell",
			"the task→topic map could not be read; an unreadable map is not an absent topic owner", ""), nil
	}

	sessionID := strings.TrimSpace(row.SessionID)
	if sessionID == "" {
		return workerDecision("cannot-tell",
			"no claude_session_id recorded — nothing to resume; report the row", ""), nil
	}
	live := d.sessionVerdict(ctx, sessionID)
	switch {
	case live == SessionVerdictLive:
		return workerDecision("jump", fmt.Sprintf("session %s is live", sessionID), sessionID), nil
	case live != SessionVerdictAbsent:
		return workerDecision("cannot-tell", fmt.Sprintf(
			"session %s → %s; an undecidable probe is never death", sessionID, live,
		), sessionID), nil
	}

	// ABSENT — the only verdict that licenses a resume. The count is close→resume
	// cycles since the last progress, NOT resumes inside a time window.
	spent := d.spent(page)
	if spent >= WorkerResumeCap {
		return workerDecision("crash-loop", fmt.Sprintf(
			"⚠️ WORKER CRASH-LOOP: %s — %d resumes with no progress; stop resuming",
			d.Task, spent,
		), sessionID), nil
	}
	return workerDecision("resume", fmt.Sprintf(
		`session %s is ABSENT; resume with /supervisor:open --task "%s" — attempt %d of %d`,
		sessionID, d.Task, spent+1, WorkerResumeCap,
	), sessionID), nil
}

// workerCannotTell is the undecidable rung an owner walk stopped at.
type workerCannotTell struct {
	Kind      string
	Name      string
	Ownership Ownership
}

// ownerWalk mirrors `owner.keeper_detail()`: the task's declared goals' own
// managers, then the topics that declare those goals, then the task's own topic,
// then the fleet.
//
// ⚠️ **A `cannot-tell` rung is `cannot-tell`, never `jump`, and only a HANDS_UP
// cause continues.** The retired `worker-keepalive.py` printed `cannot-tell` when
// the deciding rung read `cannot-tell`; collapsing that into `jump` parked a
// worker whose owner was merely undecidable. At the GOAL rung only a cause that
// proves no keeper is running (`loop-unarmed`, `loop-wrong-branch`) continues the
// walk — every other cannot-tell stops it; the topic rungs stop on any
// cannot-tell, exactly as `keeper_detail` does.
func (d *WorkerKeepaliveDecider) ownerWalk(goals []string) (Owner, *workerCannotTell) {
	goalNames := GoalNamesFromRow(goals)
	for _, goal := range goalNames {
		if goal == "" {
			continue
		}
		own := d.subjectOwnership("goal", goal)
		if own.IsOwner() {
			return Owner{Kind: "goal", Name: goal}, nil
		}
		if own.IsCannotTell() && !containsString(handsUpReasons, own.Reason) {
			return FleetOwnerRef, &workerCannotTell{Kind: "goal", Name: goal, Ownership: own}
		}
	}
	for _, goal := range goalNames {
		topic, ok := topicOfLookup(d.Owner.TopicOf, goal)
		if !ok || topic == "" {
			continue
		}
		own := d.subjectOwnership("topic", topic)
		if own.IsOwner() {
			return Owner{Kind: "topic", Name: topic}, nil
		}
		if own.IsCannotTell() {
			return FleetOwnerRef, &workerCannotTell{Kind: "topic", Name: topic, Ownership: own}
		}
	}
	if topic, ok := topicOfLookup(d.Owner.TopicOf, d.Task); ok && topic != "" {
		own := d.subjectOwnership("topic", topic)
		if own.IsOwner() {
			return Owner{Kind: "topic", Name: topic}, nil
		}
		if own.IsCannotTell() {
			return FleetOwnerRef, &workerCannotTell{Kind: "topic", Name: topic, Ownership: own}
		}
	}
	return FleetOwnerRef, nil
}

// subjectOwnership answers the three-way ownership verdict for one subject,
// preferring the rich probe and falling back to SubjectLive.
func (d *WorkerKeepaliveDecider) subjectOwnership(kind, name string) Ownership {
	if d.Owner.SubjectOwnership != nil {
		return d.Owner.SubjectOwnership(kind, name)
	}
	if d.Owner.SubjectLive == nil {
		return Ownership{Verdict: OwnershipCannotTell, Reason: "session-undecidable"}
	}
	live := d.Owner.SubjectLive(kind, name)
	if live == nil {
		return Ownership{Verdict: OwnershipCannotTell, Reason: "session-undecidable"}
	}
	if *live {
		return Ownership{Verdict: OwnershipOwner}
	}
	return Ownership{Verdict: OwnershipNotOwner}
}

// spent is how many resumes the cap counts for this task: 0 when the task made
// progress since the last record, the whole count otherwise, and the retired
// 30-minute window for a legacy ledger that carries no progress marker.
func (d *WorkerKeepaliveDecider) spent(page WorkerKeepalivePage) int {
	state := loadWorkerState(workerResumeReadPath(d.VaultPath, d.Task))
	if state.Progress == nil {
		now := float64(d.now().UnixNano()) / float64(time.Second)
		return len(recentStamps(state.Resumes, now))
	}
	openBoxes, progressHash := workerTaskProgressSignature(page.Body, page.Log)
	if workerMadeProgress(state.Progress, openBoxes, progressHash, workerRepoHead(page.Row.Repo)) {
		return 0
	}
	return len(state.Resumes)
}

// sessionVerdict reads the liveness probe, folding a failed or unknown answer to
// UNKNOWN — never ABSENT, which licenses a resume.
func (d *WorkerKeepaliveDecider) sessionVerdict(ctx context.Context, sessionID string) string {
	verdict, err := d.Session(ctx, sessionID)
	if err != nil {
		return SessionVerdictUnknown
	}
	switch trimmed := strings.TrimSpace(verdict); trimmed {
	case SessionVerdictLive, SessionVerdictAbsent, SessionVerdictUnknown,
		SessionVerdictAmbiguous, SessionVerdictMalformed:
		return trimmed
	default:
		return SessionVerdictUnknown
	}
}

// now returns the decider's clock.
func (d *WorkerKeepaliveDecider) now() time.Time {
	if !d.Now.IsZero() {
		return d.Now
	}
	return libtime.NewCurrentDateTime().Now().Time()
}

// workerDecision builds a decision.
func workerDecision(verdict, detail, sessionID string) WorkerKeepaliveDecision {
	return WorkerKeepaliveDecision{Verdict: verdict, Detail: detail, SessionID: sessionID}
}

// workerParkedStatus is the status set a park may carry. A parked worker is not a
// dead one.
func workerParkedStatus(status string) bool {
	return status == "hold" || status == "blocked"
}

// workerParkedPhase is the phase set a park may carry.
func workerParkedPhase(phase string) bool {
	switch phase {
	case "human_review", "todo", "done":
		return true
	}
	return false
}
