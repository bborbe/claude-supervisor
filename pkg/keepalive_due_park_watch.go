// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"context"
	"strings"
	"sync"

	"github.com/bborbe/errors"
)

// DueParkWatchProcedure resumes a worker whose park watch has come due.
//
// A park watch is a session that parked itself with a re-check time. Nothing else
// wakes it: the worker is not lapsed (its process may be gone) and no round owns
// it, so a missed re-check leaves the row parked forever. This procedure is the
// only leg that resumes one.
//
// ⚠️ **The watch is CONSUMED by the resume, and that is the de-duplication.**
// There is no separate claim store here, because the store the watch lives in is
// the same store the resume writes: once the row is resumed it is no longer due,
// so a second writer finds nothing. That is why this procedure does not take
// `--claim-resume` — the script's claim covers the topic tier's recorded session
// ids, and a park watch is not one of those.
type DueParkWatchProcedure struct {
	// DueTasks reports every TASK whose watch has come due, sorted, with the
	// liveness word of its parked member sessions.
	//
	// ⚠️ A task NAME, not a session id. `park-event.py due` prints one line per
	// watch naming the task — several sessions parked on one watch are still ONE
	// line — and the act is `/supervisor:open --task "<name>"`, which takes a name.
	// Naming a session here would make the act open the wrong thing.
	DueTasks func(ctx context.Context) ([]DueParkTask, error)
	// Index loads the subject index ONCE per run. Every due row's status and
	// blockers are answered from it, so a run pays one download per kind instead of
	// three per due row. nil means no check, which is the pre-fix behaviour and is
	// wired only by a caller that genuinely has no index.
	Index func(ctx context.Context) (DueParkIndex, error)
	// Logf reports the run's own line — the due depth and how many vault-api
	// downloads that run actually issued. nil means silent.
	Logf func(format string, args ...any)
	// Release drops the watch that carries the task, so a terminal-task watch
	// stops being due. It is required whenever Index is wired: a terminal task
	// with no release seam would be skipped forever and the watch would stay due.
	Release func(ctx context.Context, task string) error
	// Repark re-arms one due watch after its task was resumed, so the watch
	// leaves the due set until its new re-check instant. It receives the watch's
	// slug, a member session that carries the task, and the task name. nil means
	// no re-park — the pre-fix behaviour, wired only by a caller with no watch
	// store to re-arm.
	Repark func(ctx context.Context, slug string, session string, task string) error
	// Resume opens the task BY NAME through the open surface (`OpenRow{Kind: task,
	// Vault, Name}` — the vault resolved by first hit across the filtered vault
	// list). It takes the TASK, not a session id: the watch names a task, and the
	// resume opens that task so a fresh session picks it up.
	Resume func(ctx context.Context, task string) error
	// Detached reports which of sessionIDs are live dtach-held sessions with no
	// attach client — alive but with no pane to resume into. Called ONCE per
	// run with every watch session of a live due task, so the process table and
	// registry are read once, not once per watch. nil means never detached (the
	// pre-fix behaviour).
	Detached func(ctx context.Context, sessionIDs []string) map[string]bool
	// MaxResumes overrides the depth-gated resume budget when it is positive.
	MaxResumes int
	// Guard is held for a whole run. The keep-alive tick and the event wake run
	// this procedure from two goroutines; without a shared guard both could read
	// the same watch as due and open its task twice. nil means a single caller.
	Guard sync.Locker
}

// Name is the `action=` value this procedure writes.
func (p *DueParkWatchProcedure) Name() string { return "due-park-watch" }

// dueParkDrainThreshold is the due depth at which one run may resume more than
// one watch. Below it the run keeps the original one-per-tick cap.
const dueParkDrainThreshold = 10

// dueParkDrainBatch is how many watches one run may resume while the due depth
// is at or above dueParkDrainThreshold.
const dueParkDrainBatch = 3

// resumeBudget returns how many due watches one run may resume at the given due
// depth.
//
// The bound's own reason is that "a backlog of due watches after a long outage
// must not fire at once". That reason forbids an UNBOUNDED burst, not the number
// one: a constant of dueParkDrainBatch bounds any single run to that many
// session spawns while the depth is high, and the steady-state cap returns to
// one as soon as the depth falls below dueParkDrainThreshold. A permanently
// raised cap would not return.
func resumeBudget(dueDepth int) int {
	if dueDepth >= dueParkDrainThreshold {
		return dueParkDrainBatch
	}
	return 1
}

// Run resumes due watches, up to a depth-gated budget per tick.
//
// The budget is resumeBudget: one watch per tick below the drain threshold, and
// dueParkDrainBatch at or above it. The bound exists for the same reason the
// dead-worker procedure resumes one — a backlog of due watches after a long
// outage must not fire at once — and a constant batch keeps that promise while
// letting a standing backlog drain at all.
func (p *DueParkWatchProcedure) Run(ctx context.Context) (KeepaliveEffect, error) {
	if p.DueTasks == nil {
		return KeepaliveEffect{}, errors.New(ctx, "due-park-watch has no watch source")
	}
	if p.Resume == nil {
		return KeepaliveEffect{}, errors.New(ctx, "due-park-watch has no resume action")
	}
	if p.Index != nil && p.Release == nil {
		return KeepaliveEffect{}, errors.New(ctx, "due-park-watch has an index but no release action")
	}
	if p.Guard != nil {
		p.Guard.Lock()
		defer p.Guard.Unlock()
	}
	tasks, err := p.DueTasks(ctx)
	if err != nil {
		return KeepaliveEffect{}, errors.Wrap(ctx, err, "read park watches failed")
	}
	if len(tasks) == 0 {
		return KeepaliveEffect{Result: KeepaliveResultNone}, nil
	}
	index, err := p.loadIndex(ctx)
	if err != nil {
		return KeepaliveEffect{}, err
	}
	// Build the lookup maps once on this copy, so every actOnTask copy shares
	// them instead of rebuilding over every task row per due task.
	index.ensureTaskMaps()
	if p.Logf != nil {
		p.Logf(
			"due-park-watch: due=%d vault-api ListAll calls=%d counted=%t",
			len(tasks), index.Calls, index.Counted,
		)
	}
	return p.actOnFirstFree(ctx, index, tasks)
}

// loadIndex reads this run's subject index, or returns the zero index when no
// index seam is wired — the pre-fix behaviour, where every row resumes unchecked.
func (p *DueParkWatchProcedure) loadIndex(ctx context.Context) (DueParkIndex, error) {
	if p.Index == nil {
		return DueParkIndex{}, nil
	}
	index, err := p.Index(ctx)
	if err != nil {
		return DueParkIndex{}, errors.Wrap(ctx, err, "load subject index failed")
	}
	return index, nil
}

// taskAction is what actOnTask did with one due task.
type taskAction int

const (
	taskResumed taskAction = iota
	taskReleased
	taskSkipped
	taskReleaseFailed
	taskResumeFailed
)

// taskOutcome is the result of handling one due task: the action taken, the
// effect that describes it, and — for a failed release — the error it carried.
type taskOutcome struct {
	action taskAction
	effect KeepaliveEffect
	err    error
}

// actOnFirstFree resumes due tasks that are not gated, up to the run's budget,
// releases terminal watches, and reports the resumes when any happened, else the
// first release, gated skip or release failure.
//
// ⚠️ **No head-of-line blocking, and no silent stall.** A gated or terminal task
// must not stop the scan: `DueTasks` is sorted, so the same task would otherwise
// be first every tick and the leg would resume nothing at all while it stayed
// open. Handle it, remember it for the log, continue — and a release or a
// resume that fails is remembered, never allowed to abort the scan, or the
// failure recreates the very stall this procedure removes.
func (p *DueParkWatchProcedure) actOnFirstFree(
	ctx context.Context,
	index DueParkIndex,
	tasks []DueParkTask,
) (KeepaliveEffect, error) {
	budget := resumeBudget(len(tasks))
	if p.MaxResumes > 0 {
		budget = p.MaxResumes
	}
	detached := p.detachedSessions(ctx, tasks)
	resumed := 0
	var firstResume *KeepaliveEffect
	var firstSkip *KeepaliveEffect
	var firstRelease *KeepaliveEffect
	var firstErr error
	for _, due := range tasks {
		if due.Task == "" {
			return KeepaliveEffect{}, errors.New(ctx, "due park watch names no task")
		}
		outcome, err := p.actOnTask(ctx, index, due, detached)
		if err != nil {
			return KeepaliveEffect{}, err
		}
		switch outcome.action {
		case taskResumed:
			resumed++
			if firstResume == nil {
				effect := outcome.effect
				firstResume = &effect
			} else {
				firstResume.Reparked = append(firstResume.Reparked, outcome.effect.Reparked...)
			}
			if resumed >= budget {
				firstResume.Count = resumed
				return *firstResume, nil
			}
		case taskReleased:
			if firstRelease == nil {
				firstRelease = &outcome.effect
			}
		case taskSkipped:
			if firstSkip == nil {
				effect := outcome.effect
				firstSkip = &effect
			} else {
				firstSkip.Reparked = append(firstSkip.Reparked, outcome.effect.Reparked...)
			}
		case taskReleaseFailed, taskResumeFailed:
			// A refused resume (a parked/deferred task, or any other refusal) must
			// not abort the scan either: remember it and continue, or the refusal
			// recreates the very head-of-line stall this procedure removes.
			if firstErr == nil {
				firstErr = outcome.err
			}
		}
	}
	if firstResume != nil {
		firstResume.Count = resumed
		return *firstResume, nil
	}
	if firstRelease != nil {
		return *firstRelease, nil
	}
	if firstSkip != nil {
		return *firstSkip, nil
	}
	if firstErr != nil {
		return KeepaliveEffect{}, firstErr
	}
	return KeepaliveEffect{Result: KeepaliveResultNone}, nil
}

// actOnTask handles one due task: release a terminal watch, skip a gated row,
// skip a task whose parked session is still live, or resume. Exactly one action
// is taken.
func (p *DueParkWatchProcedure) actOnTask(
	ctx context.Context,
	index DueParkIndex,
	due DueParkTask,
	detached map[string]bool,
) (taskOutcome, error) {
	task := due.Task
	status, err := index.TaskStatus(task)
	if err != nil {
		return taskOutcome{}, errors.Wrapf(ctx, err, "read status for %s failed", task)
	}
	if isTerminalTaskStatus(status) {
		if releaseErr := p.release(ctx, task); releaseErr != nil {
			return taskOutcome{action: taskReleaseFailed, err: releaseErr}, nil
		}
		return taskOutcome{action: taskReleased, effect: *releasedEffect(task)}, nil
	}
	blockers, err := index.Blockers(task)
	if err != nil {
		return taskOutcome{}, errors.Wrapf(ctx, err, "read blockers for %s failed", task)
	}
	if len(blockers) > 0 {
		return taskOutcome{action: taskSkipped, effect: *blockedSkip(task, blockers)}, nil
	}
	if liveOutcome, skip := liveSkipOutcome(due); skip {
		if detachedLive(due, detached) {
			effect := *liveSkip(due.Task, "detached")
			effect.Reparked = p.repark(ctx, due)
			return taskOutcome{action: taskSkipped, effect: effect}, nil
		}
		return liveOutcome, nil
	}
	if resumeErr := p.Resume(ctx, task); resumeErr != nil {
		// ⚠️ **A resume the open refused as already live is not a failure.** The
		// open decided `live` (or `jump`) and started no session because one is
		// already running for the row — typically the session the PREVIOUS tick
		// resumed when that tick's re-park failed and the watch stayed due. The
		// watch is re-parked here instead of erroring every tick: the open would
		// keep refusing `not-opened-live` for as long as that session lives, and
		// the watch would never be re-parked.
		if alreadyLiveOpen(resumeErr) {
			effect := *liveSkip(task, "live")
			effect.Reparked = p.repark(ctx, due)
			return taskOutcome{action: taskSkipped, effect: effect}, nil
		}
		return taskOutcome{action: taskResumeFailed, err: errors.Wrapf(ctx, resumeErr, "resume %s failed", task)}, nil
	}
	reparked := p.repark(ctx, due)
	return taskOutcome{
		action: taskResumed,
		effect: KeepaliveEffect{Result: KeepaliveResultResumed, SessionID: task, Reparked: reparked},
	}, nil
}

// alreadyLiveOpen reports whether a resume error is the open refusing because a
// session is already live for the row (`not-opened-live` / `not-opened-jump`),
// which starts no session but leaves the row served — not a resume failure.
func alreadyLiveOpen(err error) bool {
	reason, ok := AsOpenRefused(err)
	if !ok {
		return false
	}
	return reason == "not-opened-live" || reason == "not-opened-jump"
}

// repark re-arms every due watch that carries the resumed task, so each leaves
// the due set until its new re-check instant. A task can be carried by several
// watches and each watch record is re-parked on its own slug.
//
// ⚠️ **A failed re-park is logged and does not undo the resume.** The session is
// open, and the watch stays due; the next tick's open decides the row already
// live and re-parks the watch there (see actOnTask), so a failure is never
// swallowed and never leaves the watch due with an error every round. The slugs
// that were re-armed are returned so the tick's own line carries the causal
// artifact (`repark=<slug>`).
func (p *DueParkWatchProcedure) repark(ctx context.Context, due DueParkTask) []string {
	if p.Repark == nil || len(due.Watches) == 0 {
		return nil
	}
	reparked := make([]string, 0, len(due.Watches))
	for _, watch := range due.Watches {
		if err := p.Repark(ctx, watch.Slug, watch.Session, due.Task); err != nil {
			if p.Logf != nil {
				p.Logf("due-park-watch: repark %s for %q failed: %v", watch.Slug, due.Task, err)
			}
			continue
		}
		reparked = append(reparked, watch.Slug)
	}
	return reparked
}

// detachedSessions asks the Detached seam once per run about every watch
// session of every live due task, so the process table and registry are read
// once rather than once per watch. A nil seam or no live watch sessions
// answers nil.
func (p *DueParkWatchProcedure) detachedSessions(
	ctx context.Context,
	tasks []DueParkTask,
) map[string]bool {
	if p.Detached == nil {
		return nil
	}
	ids := make([]string, 0, len(tasks))
	for _, due := range tasks {
		if due.Live != ParkLiveYes {
			continue
		}
		if ctx.Err() != nil {
			break
		}
		for _, watch := range due.Watches {
			if watch.Session != "" {
				ids = append(ids, watch.Session)
			}
		}
	}
	if len(ids) == 0 {
		return nil
	}
	return p.Detached(ctx, ids)
}

// detachedLive reports a due task whose parked session is live AND is a
// dtach-held session with no attach client. Such a session is alive but has no
// pane to resume into, so the watch is re-parked once instead of skipping every
// tick with reason=live forever.
func detachedLive(due DueParkTask, detached map[string]bool) bool {
	if due.Live != ParkLiveYes || len(detached) == 0 {
		return false
	}
	for _, watch := range due.Watches {
		if watch.Session != "" && detached[watch.Session] {
			return true
		}
	}
	return false
}

// liveSkipOutcome reports whether the task's liveness withholds the resume.
// Only a proven `no` authorises one; `yes` skips with `reason=live` and
// `unknown` (or an absent word) with `reason=live-unknown`, so the two are
// distinguishable in the tick log and an unknown is never folded into `no`.
func liveSkipOutcome(due DueParkTask) (taskOutcome, bool) {
	switch due.Live {
	case ParkLiveNo:
		return taskOutcome{}, false
	case ParkLiveYes:
		return taskOutcome{action: taskSkipped, effect: *liveSkip(due.Task, "live")}, true
	default:
		return taskOutcome{action: taskSkipped, effect: *liveSkip(due.Task, "live-unknown")}, true
	}
}

// liveSkip builds the attributable skip: the task whose parked session is still
// live (or whose liveness could not be read) and the reason word.
func liveSkip(task, reason string) *KeepaliveEffect {
	return &KeepaliveEffect{
		Result:    KeepaliveResultSkipped,
		SessionID: task,
		Reason:    reason,
	}
}

// release drops the watch that carries the task.
func (p *DueParkWatchProcedure) release(ctx context.Context, task string) error {
	if p.Release == nil {
		return errors.New(ctx, "due-park-watch has no release action")
	}
	if err := p.Release(ctx, task); err != nil {
		return errors.Wrapf(ctx, err, "release watch for %s failed", task)
	}
	return nil
}

// isTerminalTaskStatus reports whether a task status means the watch has nothing
// left to resume. `hold` is included because a held row is a deliberate operator
// park, not a due resume: releasing its watch is what stops the tick retrying it.
func isTerminalTaskStatus(status string) bool {
	switch strings.ToLower(strings.TrimSpace(status)) {
	case "completed", "aborted", "hold":
		return true
	default:
		return false
	}
}

// releasedEffect builds the attributable release: the watch's task and the reason
// it was terminal.
func releasedEffect(task string) *KeepaliveEffect {
	return &KeepaliveEffect{
		Result:    KeepaliveResultReleased,
		SessionID: task,
		Reason:    "terminal-task",
	}
}

// blockedSkip builds the attributable skip: the row, the reason, and the blockers
// that caused it.
func blockedSkip(task string, blockers []string) *KeepaliveEffect {
	return &KeepaliveEffect{
		Result:    KeepaliveResultSkipped,
		SessionID: task,
		Reason:    "blocked",
		Blockers:  blockers,
	}
}
