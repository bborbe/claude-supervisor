// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package managerliveness

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/bborbe/errors"
)

// legacyExts are the pre-split records a first prefixed write retires.
//
// ⚠️ `stopped` is NOT here, and its absence is the fix: a legacy `.stopped` is
// MIGRATED (renamed to its prefixed twin) and never removed.
var legacyExts = []string{"cadence", "arms", "reset"}

// migrateLegacy retires a pre-split unprefixed record once its prefixed twin is
// written. A legacy `.stopped` is RENAMED, never removed — deleting it would
// destroy a stand-down that is still in force.
func (r *Runner) migrateLegacy(subject, s string) {
	base := baseSlug(subject)
	var removed []string
	for _, ext := range legacyExts {
		legacy := r.path(base, ext)
		if exists(legacy) {
			if err := os.Remove(legacy); err == nil {
				removed = append(removed, ext)
			}
		}
	}
	if len(removed) > 0 {
		fmt.Fprintf(r.Err, "migrated legacy %s (%s)\n", base, strings.Join(removed, ", "))
	}
	legacyStop := r.path(base, "stopped")
	if s != "" && exists(legacyStop) {
		prefixedStop := r.path(s, "stopped")
		var err error
		if exists(prefixedStop) {
			err = os.Remove(legacyStop)
		} else {
			err = os.Rename(legacyStop, prefixedStop)
		}
		if err == nil {
			fmt.Fprintf(r.Err, "migrated legacy %s.stopped -> %s.stopped\n", base, s)
		}
	}
}

// delivered ACKs one lapse: it moves from owed to reported. Written ONLY by the
// sender, after the transport returned success. It stores the CROSSING time, not
// the ack time, so a manager that re-armed while the report was owed still starts
// a NEW lapse on its next STALE. Idempotent.
func (r *Runner) delivered(ctx context.Context, s string) error {
	pending := r.readPending()
	entry, ok := pending[s]
	if !ok {
		fmt.Fprintf(r.Out, "not-pending %s\n", s)
		return nil
	}
	delete(pending, s)
	notified := r.readNotified()
	notified[s] = entry.DetectedAt
	if err := r.writePending(ctx, pending); err != nil {
		return err
	}
	if err := r.writeNotified(ctx, notified); err != nil {
		return err
	}
	fmt.Fprintf(r.Out, "delivered %s\n", s)
	return nil
}

// failed records ONE failed delivery attempt. The entry STAYS owed — that is the
// retry. `pid` and `rowTS` are the PRODUCER's identity.
func (r *Runner) failed(ctx context.Context, s, errText, pid, rowTS string) error {
	pending := r.readPending()
	entry, ok := pending[s]
	if !ok {
		fmt.Fprintf(r.Out, "not-pending %s\n", s)
		return nil
	}
	entry.Attempts++
	entry.LastError = truncateRunes(errText, 500)
	if pid != "" {
		entry.Pid = truncateRunes(pid, 40)
	}
	if rowTS != "" {
		entry.RowTS = truncateRunes(rowTS, 40)
	}
	if err := r.writePending(ctx, pending); err != nil {
		return err
	}
	fmt.Fprintf(r.Out, "failed %s attempts=%d\n", s, entry.Attempts)
	return nil
}

// lastArm is when the subject last armed, from its cadence file's mtime; 0 when
// unreadable.
func (r *Runner) lastArm(s string) float64 {
	target, _ := r.stateResolve(s, "cadence")
	modified, _ := r.stateScan().mtime(target)
	return modified
}

// sleep records a sleep until `until`. Distinct from `--stop` on purpose: a
// stand-down says "nothing left to drive", a sleep says "nothing can happen
// before this instant" and expires by itself.
func (r *Runner) sleep(ctx context.Context, subject, branch, until string) (int, error) {
	s := slug(subject, branch)
	if _, ok := parseSleepInstant(until); !ok {
		fmt.Fprintf(r.Err, "manager-liveness: --until is not an ISO 8601 instant: %s\n", until)
		return 2, nil
	}
	if err := r.writeAtomic(ctx, r.path(s, "sleeping"), until+"\n"); err != nil {
		return 0, err
	}
	r.migrateLegacy(subject, s)
	fmt.Fprintf(r.Out, "sleeping %s until %s\n", s, until)
	return 0, nil
}

// reachJob is the fire-and-forget answer-reach emission of one arm.
type reachJob struct {
	done   chan struct{}
	buffer *bytes.Buffer
	lock   sync.Mutex
	// recorded is the emitter's own verdict: whether the reach file was written.
	// It is read under the same lock the emitter writes through, and it defaults
	// to false so a panic or a timeout reports "no reach" rather than success.
	recorded bool
}

// startReach emits the wrapper answer-reach in the background, so a network call
// never lengthens the arm-to-arm gap `observedPeriod` measures.
func (r *Runner) startReach(ctx context.Context, sessionID string) *reachJob {
	job := &reachJob{done: make(chan struct{}), buffer: &bytes.Buffer{}}
	go func() {
		defer close(job.done)
		// This goroutine is outside the in-process adapter's recover; a panic in
		// the emitter must not take the daemon down with it.
		defer func() {
			if rec := recover(); rec != nil {
				job.lock.Lock()
				job.recorded = false
				job.lock.Unlock()
				_, _ = fmt.Fprintf(&lockedWriter{lock: &job.lock, buffer: job.buffer}, "reach: emitter panic: %v\n", rec)
			}
		}()
		recorded := r.Reach.Emit(ctx, sessionID, &lockedWriter{lock: &job.lock, buffer: job.buffer})
		job.lock.Lock()
		job.recorded = recorded
		job.lock.Unlock()
	}()
	return job
}

type lockedWriter struct {
	lock   *sync.Mutex
	buffer *bytes.Buffer
}

func (w *lockedWriter) Write(p []byte) (int, error) {
	w.lock.Lock()
	defer w.lock.Unlock()
	return w.buffer.Write(p)
}

// joinReach waits for the reach, bounded, then reports whatever it printed. It
// returns whether a reach was written; it never fails the arm's own write.
//
// A job that is nil means the arm ran without a session id, so no reach was
// attempted — that is reported as true, because it is not this check's failure
// and turning it into one would change behaviour for every `--arm` without
// `CLAUDE_CODE_SESSION_ID`.
func (r *Runner) joinReach(job *reachJob) bool {
	if job == nil {
		return true
	}
	select {
	case <-job.done:
	case <-time.After(20 * time.Second):
	}
	job.lock.Lock()
	defer job.lock.Unlock()
	_, _ = r.Err.Write(job.buffer.Bytes())
	return job.recorded
}

// arm records a re-arm. It NEVER resumes a stood-down subject unless `resume` is
// set.
//
// ⚠️ The arm does not touch `<slug>.stopped`, and that is the whole point: an arm
// runs at EVERY round, so an arm that cleared the marker made taking a
// measurement destroy the evidence that the subject had deliberately stopped.
// Only `--resume` clears it.
func (r *Runner) arm(
	ctx context.Context,
	subject, branch string,
	interval int,
	resume bool,
	beat, vault string,
) (int, error) {
	s := slug(subject, branch)
	// ⚠️ A refused resume must not write arm state or consume `.reset`: the subject
	// would then read armed (fresh cadence, reset gone) while the exit says UNARMED.
	// Do the page clear FIRST, before any write, and return on refusal. The clear runs
	// only when the page actually reads as stood down (value check): an active page
	// carrying `running: true` must never have `running` cleared off it.
	if resume {
		stopped, _, ok, readErr := subjectPageStopped(subject, vault, branch)
		if readErr != nil {
			// An unreadable page is NOT a missing one: fail closed and keep the marker.
			fmt.Fprintf(r.Err, "refused: page not cleared (page unreadable: %s) — the subject would still read stopped\n",
				readErr.Error())
			return 1, nil
		}
		if ok && stopped {
			if reasons := r.pageClearer().ClearStanddownFields(ctx, branch, vault, subject); len(reasons) > 0 {
				fmt.Fprintf(r.Err, "refused: page not cleared (%s) — the subject would still read stopped\n",
					strings.Join(reasons, "; "))
				return 1, nil
			}
		}
	}
	if err := r.writeAtomic(ctx, r.path(s, "cadence"), fmt.Sprintf("%d\n", interval)); err != nil {
		return 0, err
	}
	// The tier marker: THIS process's session id, which is the manager's because
	// `--arm` runs inside the manager's own session.
	sessionID := r.Getenv("CLAUDE_CODE_SESSION_ID")
	if sessionID != "" {
		if err := r.writeAtomic(ctx, r.path(s, "session"), sessionID+"\n"); err != nil {
			return 0, err
		}
	}
	// The fleet tier's registration is written HERE, by the arm itself, and is
	// NON-FATAL: the arm is the liveness READING and must not lose its record.
	if branch == "fleet" && sessionID != "" {
		name := baseName(absPath(vault))
		if err := r.Registrar.Register(ctx, sessionID, name, r.Now.Now().Time()); err != nil {
			fmt.Fprintf(r.Err, "registration not written: %s\n", err.Error())
		}
	}
	var reach *reachJob
	if sessionID != "" {
		reach = r.startReach(ctx, sessionID)
	}
	// A re-arm after a stand-down starts a NEW cadence sample: `--stop` leaves a
	// `.reset` epoch and this is the one arm that consumes it. The ring is rebuilt
	// from (epoch, interval) PAIRS, never from epochs alone.
	resetPath, _ := r.resolve(s, "reset")
	hasReset := exists(resetPath)
	var prior []armLine
	if !hasReset {
		prior = r.readArmPairs(s)
	}
	now := r.epoch()
	arms := append(prior, armLine{epoch: now, interval: &interval, tail: beat == "tail"})
	if len(arms) > ArmsKeep {
		arms = arms[len(arms)-ArmsKeep:]
	}
	// The ring keeps TWO columns; the tail marker lives in `<slug>.tail`, which a
	// pre-upgrade writer never touches. The store is rebuilt from the retained
	// beats' own flags so it stays bounded by ArmsKeep.
	tailKeys := map[string]bool{}
	for _, line := range arms {
		if line.tail {
			tailKeys[fmt.Sprintf("%.0f", line.epoch)] = true
		}
	}
	if beat == "tail" {
		tailKeys[fmt.Sprintf("%.0f", now)] = true
	}
	var ring strings.Builder
	for _, line := range arms {
		if line.interval == nil {
			fmt.Fprintf(&ring, "%.0f\n", line.epoch)
		} else {
			fmt.Fprintf(&ring, "%.0f %d\n", line.epoch, *line.interval)
		}
	}
	if err := r.writeAtomic(ctx, r.path(s, "arms"), ring.String()); err != nil {
		return 0, err
	}
	if err := r.writeTailEpochs(ctx, s, tailKeys); err != nil {
		return 0, err
	}
	// BEFORE the reset is consumed, so a pre-split `.reset` is migrated (and
	// reported) rather than silently deleted by the consumption below.
	r.migrateLegacy(subject, s)
	if hasReset {
		_ = os.Remove(resetPath)
	}
	if resume {
		// The page was cleared above (page first); the marker goes after the arm state.
		stopPath, _ := r.resolve(s, "stopped")
		if err := os.Remove(stopPath); err != nil && !os.IsNotExist(err) {
			return 0, errors.Wrapf(ctx, err, "remove %s failed", stopPath)
		}
	}
	// An arm ENDS a sleep: the marker that suppressed the STALE report must not
	// outlive the state it described.
	if err := os.Remove(r.path(s, "sleeping")); err != nil && !os.IsNotExist(err) {
		return 0, errors.Wrapf(ctx, err, "remove sleeping marker failed")
	}
	suffix := ""
	if resume {
		suffix = " resumed"
	}
	fmt.Fprintf(r.Out, "armed %s interval=%ds%s\n", s, interval, suffix)
	// The arm's own write landed, so the cadence is fresh. The wrapper reach is a
	// SEPARATE write, and a caller checking status must not read success while it
	// is stale: on 2026-12-13 a reach that never landed went unnoticed for ~5 h
	// behind this exact success line and cost 729 fleet-wide `answer-path`
	// refusals. The reason is already on stderr; the exit code is what makes it
	// unmissable to a shell caller.
	//
	// Exit 4, not 1: the session IS armed, so a caller that treats any non-zero
	// code as "UNARMED" (the documented meaning of exit 1 here) would misread it.
	if !r.joinReach(reach) {
		return 4, nil
	}
	return 0, nil
}

func baseName(path string) string {
	trimmed := strings.TrimRight(path, "/")
	if idx := strings.LastIndex(trimmed, "/"); idx >= 0 {
		return trimmed[idx+1:]
	}
	return trimmed
}

// stop refuses to stand a manager down while it still has live spawned workers:
// their permission prompts park with it, and only it can release them. A caller
// with no session id (a script or a test) skips the guard.
//
// A stop writes no `.stopped` marker: it clears the page's `running` field
// (callers do that) and records the `.reset` epoch the next arm consumes to
// start a fresh cadence sample.
func (r *Runner) stop(ctx context.Context, subject, branch string) (int, error) {
	caller := r.Getenv("CLAUDE_CODE_SESSION_ID")
	if caller == "" {
		caller = r.Getenv("CLAUDE_SESSION_ID")
	}
	if caller != "" {
		children, known := r.Workers.LiveWorkers(ctx, caller)
		if known && len(children) > 0 {
			short := make([]string, 0, len(children))
			for _, child := range children {
				short = append(short, truncateRunes(child, 8))
			}
			fmt.Fprintf(r.Err, "refused: live-workers %s — %s still has %d live worker(s); "+
				"a stand-down would leave them without an answer path\n",
				strings.Join(short, ", "), caller, len(children))
			return 1, nil
		}
		if !known {
			// Liveness unknown: the stop still records the reset epoch, so warn
			// rather than skip it.
			fmt.Fprintf(r.Err, "warning: liveness-unknown — %s's live workers could not be counted; "+
				"recording the stop's reset epoch unverified\n", caller)
		}
	}
	s := slug(subject, branch)
	if err := r.writeAtomic(ctx, r.path(s, "reset"), fmt.Sprintf("%.0f\n", r.epoch())); err != nil {
		return 0, err
	}
	r.migrateLegacy(subject, s)
	fmt.Fprintf(r.Out, "stopped %s\n", s)
	return 0, nil
}

// clearStanddown clears a stand-down marker WITHOUT arming anything: no cadence,
// no arms, no session, no new reset epoch. Every twin goes — the prefixed record
// and its pre-split twin — and a `.reset` stand-down record is marked cleared
// (kept so the next arm still rebuilds the cadence ring); a subject with no
// marker is a success.
//
// It also clears the page's stand-down fields. A marker-only clear leaves the page
// saying stopped, which every running-preferring reader honours — the same defect
// the resume path fixes — so both verbs clear both halves.
func (r *Runner) clearStanddown(ctx context.Context, subject, branch, vault string) (int, error) {
	s := slug(subject, branch)
	// ⚠️ The PAGE goes first. Removing the marker before a failed page clear would
	// leave the subject stopped with its marker already gone — a reopen that reports
	// failure and cannot be retried from the same state. The clear runs only when the
	// page actually reads as stood down (value check): an active page carrying
	// `running: true` must never have `running` cleared off it.
	stopped, _, ok, readErr := subjectPageStopped(subject, vault, branch)
	if readErr != nil {
		// An unreadable page is NOT a missing one: fail closed and keep the marker.
		fmt.Fprintf(r.Err, "page not cleared (page unreadable: %s) — the subject still reads stopped\n",
			readErr.Error())
		return 1, nil
	}
	if ok && stopped {
		if reasons := r.pageClearer().ClearStanddownFields(ctx, branch, vault, subject); len(reasons) > 0 {
			fmt.Fprintf(r.Err, "page not cleared (%s) — the subject still reads stopped\n",
				strings.Join(reasons, "; "))
			return 1, nil
		}
	}
	candidates := []string{r.path(s, "stopped")}
	resets := []string{r.path(s, "reset")}
	if base := legacyBase(s); base != "" {
		candidates = append(candidates, r.path(base, "stopped"))
		resets = append(resets, r.path(base, "reset"))
	}
	removed := false
	for _, candidate := range candidates {
		err := os.Remove(candidate)
		switch {
		case err == nil:
			removed = true
		case os.IsNotExist(err):
		default:
			return 0, errors.Wrapf(ctx, err, "remove %s failed", candidate)
		}
	}
	// ⚠️ A `.reset` record is MARKED cleared, never removed: the next `--arm`
	// consumes its presence to drop the pre-stand-down arms ring, and deleting it
	// would let the old arms history inflate the observed period after a restart.
	for _, reset := range resets {
		if !exists(reset) || !r.resetIsStandDown(reset) {
			continue
		}
		if err := os.WriteFile(reset, []byte(clearedResetContent), 0o644); err != nil {
			return 0, errors.Wrapf(ctx, err, "mark %s cleared failed", reset)
		}
		removed = true
	}
	if removed {
		fmt.Fprintf(r.Out, "cleared %s\n", s)
	} else {
		fmt.Fprintf(r.Out, "not stopped %s\n", s)
	}
	return 0, nil
}

var standDownLayouts = []string{
	"2006-01-02T15:04:05-0700",
	"2006-01-02T15:04:05-07:00",
	"2006-01-02T15:04:05Z0700",
	"2006-01-02T15:04:05Z07:00",
}

// standDownPast lists every subject whose stand-down is older than `minutes`, as
// `<age-seconds>\t<slug>`, oldest first.
//
// ⚠️ SLEEPING never appears: a sleep writes `<slug>.sleeping`, not `.stopped`, so
// a date-gated manager is excluded structurally. Exit 0 whenever the scan
// completed; exit 2 when the state dir cannot be read, never 0 on a failed scan.
func (r *Runner) standDownPast(minutes, now float64) int {
	bound := minutes * 60
	entries, err := os.ReadDir(r.Config.StateDir)
	if err != nil {
		fmt.Fprintf(r.Err, "state dir unreadable: %s\n", pyOSError(err, r.Config.StateDir))
		return 2
	}
	type row struct {
		age  float64
		slug string
	}
	var rows []row
	for _, entry := range entries {
		name := entry.Name()
		if !strings.HasSuffix(name, ".stopped") {
			continue
		}
		raw, readErr := os.ReadFile(r.Config.StateDir + "/" + name)
		var when time.Time
		parsed := false
		if readErr == nil {
			text := strings.TrimSpace(string(raw))
			for _, layout := range standDownLayouts {
				if instant, perr := time.Parse(layout, text); perr == nil {
					when, parsed = instant, true
					break
				}
			}
		}
		if !parsed {
			// An unreadable marker is not a close candidate: report it, never guess an age.
			fmt.Fprintf(r.Err, "unreadable stopped marker: %s\n", name)
			continue
		}
		age := now - epochOf(when)
		if age > bound {
			rows = append(rows, row{age: age, slug: strings.TrimSuffix(name, ".stopped")})
		}
	}
	sort.Slice(rows, func(i, j int) bool {
		if rows[i].age != rows[j].age {
			return rows[i].age > rows[j].age
		}
		return rows[i].slug > rows[j].slug
	})
	for _, item := range rows {
		fmt.Fprintf(r.Out, "%d\t%s\n", int64(item.age), item.slug)
	}
	return 0
}

// emitLapse prints ONE emission of an owed lapse, marking a retry of an earlier
// one.
//
// ⚠️ The FIRST emission of a crossing is the firing; every later one is a RETRY
// and carries `retry=1`. `retry=1` is a TRAILING token, never a prefix: the
// sender matches the kind in field 1 and reads the subject from field 2.
func (r *Runner) emitLapse(state, subject, detail string, entry *pendingEntry) {
	entry.Emits++
	retry := ""
	if entry.Emits > 1 {
		retry = " retry=1"
	}
	fmt.Fprintf(r.Out, "%s %s %s crossing=%s%s\n", state, subject, detail, iso(entry.DetectedAt), retry)
}

// standDownAge is the age of this subject's stand-down record, from its mtime.
//
// `--stop` records the `.reset` epoch (consumed by the next `--arm`) and no
// longer writes a `.stopped` marker; a legacy marker is still read as a fallback.
// The newest record present is the stand-down instant.
func (r *Runner) standDownAge(s string, now float64) (int, bool) {
	newest, found := r.standDownAt(s)
	if !found {
		return 0, false
	}
	return int(now - newest), true
}

// clearedResetContent is what `--clear-standdown` writes into a `.reset` record
// it releases: the file stays so the next `--arm` still rebuilds the cadence
// ring from it, but it no longer reads as a stand-down.
const clearedResetContent = "cleared\n"

// standDownAt is the mtime of the subject's newest stand-down record, or false
// when it carries none. A legacy `.stopped` marker is one; a `.reset` epoch is
// one until `--clear-standdown` marks it cleared.
func (r *Runner) standDownAt(s string) (float64, bool) {
	var newest float64
	found := false
	marker, _ := r.stateResolve(s, "stopped")
	if modified, ok := r.stateScan().mtime(marker); ok {
		newest, found = modified, true
	}
	reset, _ := r.stateResolve(s, "reset")
	if modified, ok := r.stateScan().mtime(reset); ok && r.stateResetIsStandDown(reset) {
		if !found || modified > newest {
			newest, found = modified, true
		}
	}
	return newest, found
}

// stateResetIsStandDown is resetIsStandDown against the invocation's state
// listing: the same check, with the file's contents served from the cache.
func (r *Runner) stateResetIsStandDown(path string) bool {
	raw, err := r.stateScan().read(path)
	if err != nil {
		return false
	}
	_, err = strconv.ParseFloat(strings.TrimSpace(string(raw)), 64)
	return err == nil
}

// resetIsStandDown reports whether the `.reset` record still records a stop: its
// content is the epoch `--stop` wrote. A file `--clear-standdown` rewrote holds
// the cleared marker and is not a stand-down.
func (r *Runner) resetIsStandDown(path string) bool {
	raw, err := os.ReadFile(path)
	if err != nil {
		return false
	}
	_, err = strconv.ParseFloat(strings.TrimSpace(string(raw)), 64)
	return err == nil
}

// stoodDown reports whether the subject carries a stand-down record in the state
// dir. `--check` reads no pages, so this record is the only deliberate-stop
// signal it has — a subject stopped on its page must not read STALE/LAPSED here.
func (r *Runner) stoodDown(s string) bool {
	_, found := r.standDownAt(s)
	return found
}

// check reports every subject that TURNED stale (or recovered) since the last
// poll and exits ExitStale if any turned stale.
//
// ⚠️ A lapse is re-emitted on EVERY poll until a delivery is ACKED
// (`--delivered`): the transport is a network call that fails routinely, so
// marking the lapse reported at detection time left nothing behind when a send
// died. The set of owed reports lives in liveness-pending.json; the delivered set
// lives in liveness-notified.json and is written ONLY by the ack.
func (r *Runner) check(ctx context.Context, now float64) (int, error) {
	names := r.cadenceNames()
	sort.Strings(names)
	// A pre-split record is superseded the moment its prefixed twin exists.
	prefixed := map[string]bool{}
	for _, name := range names {
		if _, after, found := strings.Cut(name, "--"); found {
			prefixed[after] = true
		}
	}
	kept := names[:0:0]
	for _, name := range names {
		if strings.Contains(name, "--") || !prefixed[name] {
			kept = append(kept, name)
		}
	}
	names = kept
	notified := r.readNotified()
	before := make(map[string]float64, len(notified))
	for key, value := range notified {
		before[key] = value
	}
	pending := r.readPending()
	beforePending := clonePending(pending)

	turnedStale := false
	still := map[string]bool{}
	for _, s := range names {
		state, detail := r.classify(ctx, s, now, nil, false)
		// `--check` reads no pages, so the stand-down record (`.reset` epoch or
		// legacy `.stopped` marker) is the deliberate-stop signal it honours: a
		// stood-down manager must never read as a lapse here.
		if state != "SLEEPING" && state != "INVALID" && r.stoodDown(s) {
			state, detail = "STOPPED", "stand-down record present"
		}
		switch {
		case state == "STALE" || state == "INVALID" || state == "LAPSED":
			still[s] = true
			// A pending entry recorded BEFORE the subject's last re-arm describes a
			// lapse the manager has already come back from; the newer one supersedes.
			if entry, ok := pending[s]; ok && entry.DetectedAt < r.lastArm(s) {
				delete(pending, s)
			}
			if _, ok := pending[s]; !ok {
				if reported, seen := notified[s]; !seen || reported < r.lastArm(s) {
					pending[s] = &pendingEntry{DetectedAt: now, Detail: detail}
				}
			}
			if entry, ok := pending[s]; ok {
				// Re-emitted on EVERY poll until a delivery is acked: this is the retry.
				r.emitLapse(state, s, detail, entry)
				turnedStale = true
			}
		case state == "STOPPED":
			inStill, emitted := r.checkStoppedSubject(ctx, s, detail, now, pending, notified)
			if inStill {
				still[s] = true
			}
			if emitted {
				turnedStale = true
			}
		default:
			if entry, ok := pending[s]; ok {
				if entry.isStopped() {
					// A stand-down that ended is not a recovered lapse.
					delete(pending, s)
				} else {
					// The manager came back before anyone was told: the report stays
					// owed, but saying STALE would be a lie.
					r.emitLapse("RECOVERED-PENDING", s, detail, entry)
					turnedStale = true
				}
			} else if _, ok := notified[s]; ok {
				fmt.Fprintf(r.Out, "RECOVERED %s %s %s\n", s, state, detail)
				delete(notified, s)
			}
		}
	}
	trimmed := make(map[string]float64, len(notified))
	for key, value := range notified {
		if still[key] {
			trimmed[key] = value
		}
	}
	notified = trimmed
	if !sameNotified(notified, before) {
		if err := r.writeNotified(ctx, notified); err != nil {
			return 0, err
		}
	}
	if !samePending(pending, beforePending) {
		if err := r.writePending(ctx, pending); err != nil {
			return 0, err
		}
	}
	if turnedStale {
		return ExitStale, nil
	}
	return 0, nil
}

// cadenceNames lists the state slugs that carry a cadence file: from the
// invocation's state listing, or from a direct directory read when the listing
// could not be trusted.
func (r *Runner) cadenceNames() []string {
	scan := r.stateScan()
	if !scan.failed {
		return scan.names(".cadence")
	}
	var names []string
	if entries, err := os.ReadDir(r.Config.StateDir); err == nil {
		for _, entry := range entries {
			if strings.HasSuffix(entry.Name(), ".cadence") {
				names = append(names, strings.TrimSuffix(entry.Name(), ".cadence"))
			}
		}
	}
	return names
}

// checkStoppedSubject handles the STOPPED branch of check. It reports whether the
// subject stays in the still-reported set (the stand-down is past its threshold)
// and whether it emitted a stand-down line.
//
// ⚠️ A deliberate stand-down IS reported, but only past two of its own periods,
// and it is NOT a lapse: the line carries `STOPPED`, never `STALE`, and the
// pending entry carries `kind="stopped"` so a resume that ends the episode is
// dropped rather than re-emitted as `RECOVERED-PENDING`.
func (r *Runner) checkStoppedSubject(
	ctx context.Context,
	s, detail string,
	now float64,
	pending map[string]*pendingEntry,
	notified map[string]float64,
) (bool, bool) {
	age, hasAge := r.standDownAge(s, now)
	period, hasPeriod := r.observedPeriod(ctx, s)
	hasPeriod = hasPeriod && period != 0
	if !hasPeriod {
		if declared, ok := r.declaredInterval(s); ok && declared != 0 {
			period, hasPeriod = float64(declared), true
		}
	}
	threshold := 2 * period
	if hasAge && hasPeriod && float64(age) > threshold {
		// Always NORMALISE to a stopped episode — never reuse an owed LAPSE entry.
		if entry, ok := pending[s]; ok && !entry.isStopped() {
			delete(pending, s)
		}
		if _, ok := pending[s]; !ok {
			if reported, seen := notified[s]; !seen || reported < r.lastArm(s) {
				pending[s] = &pendingEntry{DetectedAt: now, Detail: detail, Kind: "stopped", KindSet: true}
			}
		}
		if entry, ok := pending[s]; ok {
			r.emitLapse("STOPPED", s,
				fmt.Sprintf("%s age=%ds threshold=%ds", detail, age, int(threshold)), entry)
			return true, true
		}
		return true, false
	}
	// Drop only an UN-EMITTED stopped episode that is no longer reportable.
	if entry, ok := pending[s]; ok && entry.isStopped() && entry.Emits == 0 {
		delete(pending, s)
	}
	return false, false
}

// parseInt is `int(text)` as argparse's `type=int` applies it.
func parseInt(text string) (int, bool) {
	value, err := strconv.Atoi(strings.TrimSpace(strings.TrimPrefix(text, "+")))
	if err != nil {
		return 0, false
	}
	return value, true
}
