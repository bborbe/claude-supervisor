// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/bborbe/errors"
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
// still `session-liveness.py --check` through `SessionLivenessProbe`, and owner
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
// task→topic map and the live registry names.
//
// ⚠️ **A failed read is `nil`, never `false`.** An unreadable registry or topic
// map must keep every subject as its owner (`keepsAsOwner(nil)`), so a failed
// probe can never demote a live manager to the fleet and resume its worker.
//
// ⚠️ **A LIVE session whose loop is STOPPED is not an owner.** The deleted
// `worker-keepalive.py` walked `owner.keeper_detail()` → `_page_ownership`,
// which read the subject's loop cadence and answered `not-owner` for a manager
// that ran `/supervisor:stop` (session LIVE, loop STOPPED) — the boundary the
// deleted test `test_a_goal_manager_stopped_with_its_loop_is_not_an_owner`
// pinned. Registry-name liveness alone would keep that manager as owner and
// park its worker forever. `VerdictOf(SessionVerdictLive, loop)` gives the
// owner answer: owner keeps it, not-owner demotes, cannot-tell keeps it.
//
// The name match goes through `liveManagerName`, the same helper the topic tier
// uses: a registry label carries the `⚙ ` marker and a ` Goal Manager` /
// ` Topic Manager` suffix, so a bare-name equality never fires for a real manager.
func NewWorkerOwnerContext(
	ctx context.Context,
	vaultPath string,
	topicOf map[string]string,
	names []string,
	namesErr, topicErr error,
) OwnerContext {
	probes := DefaultOwnershipProbes()
	return OwnerContext{
		TopicOf:         topicOf,
		TopicUnreadable: topicErr != nil,
		SubjectLive: func(kind, name string) *bool {
			if namesErr != nil || topicErr != nil {
				return nil
			}
			session := SessionVerdictAbsent
			if _, live := liveManagerName(names, name); live {
				session = SessionVerdictLive
			}
			// ⚠️ Read the loop state even when the registry name is not live: a
			// date-gated (SLEEPING) manager whose session is absent is `cannot-tell`,
			// not `not-owner` — the Python's `VerdictOf(ABSENT, SLEEPING)` rule — and
			// demoting it to not-owner would resume its worker while it is only
			// waiting on its own clock.
			loop, _ := runLoopState(ctx, probes, name, kind, vaultPath)
			verdict, _ := VerdictOf(session, loop)
			switch verdict {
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

// WorkerKeepaliveDecider decides one task page's keep-alive action.
type WorkerKeepaliveDecider struct {
	// VaultPath is the vault ROOT path (the script resolves it as a directory).
	VaultPath string
	// Task is the task page name.
	Task string
	// Dir overrides the task directory. Empty means `25 Tasks`.
	Dir string
	// Session answers `session-liveness.py --check <id>`. Required.
	Session SessionLivenessProbe
	// Owner is the owner-resolution context: the task→topic map and the
	// registry-name liveness probe. `SubjectLive` MUST be non-nil; an unanswerable
	// registry is expressed by returning nil from it, which keeps a subject as its
	// owner and therefore never resumes.
	Owner OwnerContext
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
	dir := d.Dir
	if dir == "" {
		dir = "25 Tasks"
	}
	directory := workerTaskDirectory(d.VaultPath, dir)
	text, block, found := readWorkerTaskPageIn(directory, d.Task)
	if !found {
		return workerDecision("cannot-tell", fmt.Sprintf(
			"no task page at %s/%s.md", directory, d.Task,
		), ""), nil
	}

	status := topicScalar(block, "status")
	if status == "completed" || status == "aborted" {
		return workerDecision("jump", fmt.Sprintf("task is %s; nothing to resume", status), ""), nil
	}
	// ⚠️ Ahead of the parked check, on the same footing as TERMINAL: the operator
	// ended this row deliberately, so a dead process is not a death to recover from.
	if IsStopped(&block) {
		return workerDecision("jump", "task is stopped by the operator; a stop is not a death", ""), nil
	}
	phase := topicScalar(block, "phase")
	if workerParkedStatus(status) || workerParkedPhase(phase) {
		return workerDecision("jump", fmt.Sprintf(
			"task is parked (status %s, phase %s); a park is not a death", status, phase,
		), ""), nil
	}
	deferValue := topicScalar(block, "defer_date")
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
	// Only the `fleet` answer licenses a resume here. `ResolveOwner` keeps a subject
	// when its liveness is UNANSWERABLE (`nil`), so a failed registry read never
	// demotes a live manager to the fleet.
	owner := ResolveOwner("task", d.Task, block, d.Owner)
	if owner.IsFleet() {
		owner = d.declaringTopicOwner(block)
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

	sessionID := pageSessionID(block)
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
	spent := d.spent(text, block)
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

// declaringTopicOwner is the rung `ResolveOwner`'s TASK ladder does not walk: a
// task whose goal's own manager is gone is still kept by the TOPIC that declares
// that goal.
//
// ⚠️ **Omitting it is a double-drive regression, not a simplification.** The
// retired `worker-keepalive.py` walked goal manager → declaring topic → fleet
// through `owner.keeper_detail()`; `ResolveOwner` checks a task's `goals:` for a
// live GOAL manager and the task's OWN topic, but never a goal's declaring topic.
// So a worker whose goal manager is dead while the goal's topic manager is live
// read `fleet` here and was resumed by this leg — the exact second writer the
// keep-alive exists to prevent.
//
// The answer keeps a topic on an UNANSWERABLE probe (`nil`), the same rule
// `keepsAsOwner` applies: only a proven-false demotes.
func (d *WorkerKeepaliveDecider) declaringTopicOwner(block string) Owner {
	if d.Owner.SubjectLive == nil {
		return FleetOwnerRef
	}
	for _, goal := range goalsOf(block) {
		topic, ok := topicOfLookup(d.Owner.TopicOf, goal)
		if !ok || topic == "" {
			continue
		}
		if live := d.Owner.SubjectLive("topic", topic); live == nil || *live {
			return Owner{Kind: "topic", Name: topic}
		}
	}
	return FleetOwnerRef
}

// spent is how many resumes the cap counts for this task: 0 when the task made
// progress since the last record, the whole count otherwise, and the retired
// 30-minute window for a legacy ledger that carries no progress marker.
func (d *WorkerKeepaliveDecider) spent(text, block string) int {
	state := loadWorkerState(workerResumePath(d.VaultPath, d.Task))
	if state.Progress == nil {
		now := float64(d.now().UnixNano()) / float64(time.Second)
		return len(recentStamps(state.Resumes, now))
	}
	openBoxes, progressHash := workerProgressSignature(text)
	if workerMadeProgress(state.Progress, openBoxes, progressHash, workerRepoHead(block)) {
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
	return time.Now()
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

// workerTaskDirectory resolves the decider's task directory. `Dir` may be
// ABSOLUTE: the keep-alive tick resolves a vault's folder through
// `resolve-folders.py`, which prints `filepath.Join(vaultRoot, folder)`, and
// hands that value straight through. Joining it again would nest it
// (`/vault/vault/25 Tasks`), `os.ReadDir` would fail, and the verdict would be
// `cannot-tell` for a page that exists. A relative value keeps the original
// meaning, so both forms are accepted.
func workerTaskDirectory(vaultPath, dir string) string {
	if filepath.IsAbs(dir) {
		return dir
	}
	return filepath.Join(vaultPath, dir)
}

// readWorkerTaskPageIn reads a task page from a resolved task directory.
func readWorkerTaskPageIn(directory, task string) (text, block string, found bool) {
	entries, err := os.ReadDir(directory)
	if err != nil {
		return "", "", false
	}
	want := strings.ToLower(task) + ".md"
	for _, entry := range entries {
		if strings.ToLower(entry.Name()) != want {
			continue
		}
		raw, readErr := os.ReadFile(filepath.Join(directory, entry.Name()))
		if readErr != nil {
			return "", "", false
		}
		full := string(raw)
		return full, topicFrontmatter(full), true
	}
	return "", "", false
}
