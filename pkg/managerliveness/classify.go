// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package managerliveness

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"
)

var sessionIDShape = regexp.MustCompile(`^[0-9a-zA-Z-]{1,64}$`)

// gateWatched is `(subject_age, loop_alive)` from the detached gate's per-subject
// heartbeats. ok is false for `(None, None)`.
//
// `loopAlive` says whether ANY subject was ticked within GateAlive (a dead
// loop); `subjectAge` says how long ago THIS subject was ticked. The two are
// separate so "the gate is down" (never restart-storm) is told apart from "the
// gate is up but not watching this subject" (a real lapse).
//
// ⚠️ The match is by bare filename across every vault directory, so a
// same-named goal in another vault can keep this subject's heartbeat fresh for
// up to GateSubjectFresh. Bounded, not new.
//
// ⚠️ The directory walk lives in gateScan (scan_cache.go): one pass per
// invocation answers every `goal--` subject, where the previous per-subject scan
// re-read the whole gate tree each time.
func (r *Runner) gateWatched(s string, now float64) (subjectAge int, loopAlive bool, ok bool) {
	base := s
	if _, after, found := strings.Cut(s, "--"); found {
		base = after
	}
	scan := r.gateScan()
	if scan.failed || !scan.haveNewest {
		return 0, false, false
	}
	subjectHB, haveSubject := scan.newestByBase[base+".heartbeat"]
	if !haveSubject {
		return 0, false, false
	}
	return int(now - subjectHB), now-scan.newest <= GateAlive, true
}

// readSessionMarker is the session id this subject's arm record names, or "".
func (r *Runner) readSessionMarker(s string) (string, bool) {
	marker, _ := r.resolve(s, "session")
	raw, err := os.ReadFile(marker)
	if err != nil {
		return "", false
	}
	sid := strings.TrimSpace(string(raw))
	if sid == "" || !sessionIDShape.MatchString(sid) {
		return "", false
	}
	return sid, true
}

// workAge is the WORK SIGNAL: seconds since the manager session's transcript last
// moved, or ok=false when it cannot be read.
//
// ⚠️ It is the transcript, not a marker and not the gate heartbeat: the transcript
// is the artifact the session writes by existing. "cannot tell" is never "idle" —
// the caller prints `work=none`, not a large age.
//
// ⚠️ The directory walk lives in transcriptScan (scan_cache.go): the walk runs
// once per invocation, and this function stays per subject, answering from the
// index instead of globbing the whole projects tree each time.
func (r *Runner) workAge(s string, now float64) (int, bool) {
	sid, ok := r.readSessionMarker(s)
	if !ok {
		return 0, false
	}
	return r.transcriptAge(sid, now)
}

// readSleep is `(epoch, text)` for `<slug>.sleeping`.
//
// ⚠️ An unreadable or empty marker reads as ABSENT, never as a future instant:
// an unreadable sleep must not suppress a real STALE report.
func (r *Runner) readSleep(s string) (float64, string, bool) {
	target, _ := r.resolve(s, "sleeping")
	raw, err := os.ReadFile(target)
	if err != nil {
		return 0, "", false
	}
	text := strings.TrimSpace(string(raw))
	if text == "" {
		return 0, "", false
	}
	instant, ok := parseSleepInstant(text)
	if !ok {
		return 0, "", false
	}
	return epochOf(instant), text, true
}

func epochOf(instant time.Time) float64 {
	return float64(instant.Unix()) + float64(instant.Nanosecond())*1e-9
}

// classify returns (state, detail) for one subject: OK, WORKING, LAPSED, IDLE,
// STALE, STOPPED, SLEEPING, UNARMED, INVALID or EXITED. `deferEpoch` is the
// page's `defer_date` as an epoch, nil when there is none (the `--check` sweep).
//
// `OK` means a round ran inside the limit, and only that. Past the limit a moving
// transcript reads WORKING and an armed manager that produced nothing reads
// IDLE; past the HARD CAP a moving transcript reads LAPSED. Only STALE / INVALID
// are acted on by a restart path.
//
// ⚠️ UNARMED and INVALID are different answers and must never be collapsed:
// INVALID means a record EXISTS and cannot be read; UNARMED means no record
// exists under either name.
//
// The order of the branches is the contract; each has a recorded false positive
// behind its placement in the Python reference.
func (r *Runner) classify(ctx context.Context, s string, now float64, deferEpoch *float64) (string, string) {
	stoppedPath, stoppedLegacy := r.resolve(s, "stopped")
	stopped := exists(stoppedPath)
	// SLEEPING is checked BEFORE the cadence age: a date-gated subject does not
	// re-arm until its instant, so its cadence ages past the limit by design.
	if until, untilText, ok := r.readSleep(s); ok && now < until {
		return "SLEEPING", fmt.Sprintf("until %s (%ds remaining)", untilText, int(until-now))
	}
	// The page's `defer_date` is the SECOND date gate, the one a stand-down is set
	// alongside.
	if deferEpoch != nil && now < *deferEpoch {
		return "SLEEPING", fmt.Sprintf("defer_date until %s (%ds remaining)",
			iso(*deferEpoch), int(*deferEpoch-now))
	}
	// ⚠️ Only the `defer_date` releases a stand-down — never a `.sleeping` marker,
	// and the marker is NOT removed here. An unparseable defer_date leaves the
	// stand-down standing (fail closed).
	gatePassed := deferEpoch != nil && now >= *deferEpoch
	if stopped && !gatePassed {
		if stoppedLegacy {
			return "STOPPED", "marker present (legacy record)"
		}
		return "STOPPED", "marker present"
	}
	// An EXPIRED sleep marker must stay STALE (keyed on the FILE's existence, not
	// the parsed instant), or a date-gated goal manager sleeps for ever.
	sleepPath, _ := r.resolve(s, "sleeping")
	sleepPending := exists(sleepPath)
	cadencePath, legacy := r.resolve(s, "cadence")
	raw, err := os.ReadFile(cadencePath)
	if err != nil {
		if os.IsNotExist(err) {
			return "UNARMED", "no cadence file under either name"
		}
		return "INVALID", fmt.Sprintf("unreadable cadence file (%s)", pyOSError(err, cadencePath))
	}
	interval, ok := pyInt(string(raw))
	if !ok {
		return "INVALID", fmt.Sprintf(
			"unreadable cadence file (invalid literal for int() with base 10: %s)",
			pyRepr(strings.TrimSpace(string(raw))))
	}
	modified, readable := mtime(cadencePath)
	if !readable {
		return "UNARMED", "no cadence file under either name"
	}
	age := int(now - modified)

	// Measure against the manager's OBSERVED period, never the delay it reports,
	// BOUNDED: the observation may only ever lower the limit.
	period, hasPeriod := r.observedPeriod(ctx, s)
	hasPeriod = hasPeriod && period != 0
	var bound, limit float64
	var basis string
	if strings.HasPrefix(s, "goal--") && hasPeriod {
		bound = GoalBoundK * period
		limit = period + Slack
		basis = fmt.Sprintf("period=%ds(goal-tier observed) bound=%ds(%dx observed)",
			int(period), int(bound), GoalBoundK)
	} else {
		bound = float64(DeclaredK * interval)
		switch {
		case hasPeriod && period > bound:
			limit = bound + Slack
			basis = fmt.Sprintf("period=%ds(bounded %dx declared) observed=%ds",
				int(bound), DeclaredK, int(period))
		case hasPeriod:
			limit = period + Slack
			basis = fmt.Sprintf("period=%ds(observed)", int(period))
		default:
			limit = float64(interval + Slack)
			basis = fmt.Sprintf("period=%ds(reported)", interval)
		}
	}
	if legacy {
		basis += " legacy-record"
	}
	work, hasWork := r.workAge(s, now)
	workField := " work=none"
	if hasWork {
		workField = fmt.Sprintf(" work=%ds", work)
	}
	detail := fmt.Sprintf("age=%ds limit=%ds %s%s", age, int(limit), basis, workField)

	// EXITED covers the FRESH-cadence case only (`age <= limit` is load-bearing),
	// needs agreement of two signals, and never applies to a gate-watched goal.
	if sessionID, hasSession := r.readSessionMarker(s); float64(age) <= limit &&
		hasSession && hasWork && float64(work) > limit {
		gateHeld := false
		if strings.HasPrefix(s, "goal--") {
			if subjectAge, loopAlive, watched := r.gateWatched(s, now); watched {
				gateHeld = loopAlive && subjectAge <= GateSubjectFresh
			}
		}
		if held := r.Registry.Holds(sessionID); !gateHeld && held != nil && !*held {
			shortID := sessionID
			if len(shortID) > 8 {
				shortID = shortID[:8]
			}
			return "EXITED", detail + fmt.Sprintf(
				" exited (fresh cadence, no NON-DEAD registry entry for %s; transcript idle %ds)",
				shortID, work)
		}
	}
	if float64(age) > limit {
		// WORKING, never OK: the work signal proves the session is alive and busy.
		if hasWork && float64(work) <= limit {
			if float64(age) > bound {
				return "LAPSED", detail + fmt.Sprintf(" lapsed (no round past the cap; work %ds ago)", work)
			}
			return "WORKING", detail + fmt.Sprintf(" working (no round; work %ds ago)", work)
		}
		// Goal tier only: the detached sweep gate is its sole wake source.
		if strings.HasPrefix(s, "goal--") && !sleepPending {
			subjectAge, loopAlive, watched := r.gateWatched(s, now)
			if watched && loopAlive && subjectAge <= GateSubjectFresh {
				return "IDLE", detail + fmt.Sprintf(
					" gate-driven (gate tick %ds ago; no round, no work)", subjectAge)
			}
			if watched && !loopAlive {
				return "IDLE", detail + " gate-down (no gate tick in the window; no round, no work)"
			}
		}
		return "STALE", detail
	}
	return "OK", detail
}

// pyOSError renders an OSError the way Python's `str(exc)` does for the cases a
// state file can hit.
func pyOSError(err error, path string) string {
	switch {
	case os.IsPermission(err):
		return fmt.Sprintf("[Errno 13] Permission denied: %s", pyRepr(path))
	case os.IsNotExist(err):
		return fmt.Sprintf("[Errno 2] No such file or directory: %s", pyRepr(path))
	case strings.Contains(err.Error(), "is a directory"):
		return fmt.Sprintf("[Errno 21] Is a directory: %s", pyRepr(path))
	case strings.Contains(err.Error(), "not a directory"):
		return fmt.Sprintf("[Errno 20] Not a directory: %s", pyRepr(path))
	default:
		return err.Error()
	}
}

// ---- subject resolution ----

type pageDir struct{ kind, folder string }

// pageDirs are the page folders `--state` accepts as proof a subject exists.
var pageDirs = []pageDir{
	{"goal", "24 Goals"},
	{"goal", "23 Goals"},
	{"topic", "23 Topics"},
	{"task", "25 Tasks"},
	{"task", "24 Tasks"},
	{"task", "tasks"},
}

// taskDirs are the task folders detectBranch probes.
var taskDirs = []string{"25 Tasks", "24 Tasks", "tasks"}

// recordExts are what counts as "a record exists on this branch".
var recordExts = []string{"cadence", "stopped", "sleeping"}

func (r *Runner) recordBranches(subject string) []string {
	base := baseSlug(subject)
	var out []string
	for _, branch := range Branches {
		for _, ext := range recordExts {
			if exists(r.path(branch+"--"+base, ext)) {
				out = append(out, branch)
				break
			}
		}
	}
	return out
}

func absPath(path string) string {
	abs, err := filepath.Abs(expandUser(path))
	if err != nil {
		return filepath.Clean(path)
	}
	return abs
}

func dirHas(dir, want string) (string, bool) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return "", false
	}
	for _, entry := range entries {
		if strings.ToLower(entry.Name()) == want {
			return entry.Name(), true
		}
	}
	return "", false
}

// pageKinds is EVERY tier with a `<vault>/<page dir>/<subject>.md` (exact name,
// any case) — a SET, not the first match.
func pageKinds(subject, vault string) map[string]bool {
	root := absPath(vault)
	want := strings.ToLower(subject) + ".md"
	found := map[string]bool{}
	for _, dir := range pageDirs {
		if _, ok := dirHas(filepath.Join(root, dir.folder), want); ok {
			found[dir.kind] = true
		}
	}
	return found
}

// pagePath is the page for the subject's OWN tier only: a goal-first scan would
// let a same-named topic read that goal's `defer_date`.
func pagePath(subject, vault, kind string) (string, bool) {
	root := absPath(vault)
	want := strings.ToLower(subject) + ".md"
	for _, dir := range pageDirs {
		if dir.kind != kind {
			continue
		}
		directory := filepath.Join(root, dir.folder)
		if name, ok := dirHas(directory, want); ok {
			return filepath.Join(directory, name), true
		}
	}
	return "", false
}

// subjectDeferDate is the page's `defer_date` instant plus a reason when a value
// exists and cannot be parsed. The caller reads a reason as "no gate", which
// leaves a stand-down standing — fail closed.
func subjectDeferDate(subject, vault, kind string) (*float64, string) {
	page, ok := pagePath(subject, vault, kind)
	if !ok {
		return nil, ""
	}
	raw, err := os.ReadFile(page)
	if err != nil {
		return nil, ""
	}
	value, present := frontmatterValue(string(raw), "defer_date")
	if !present || value == "" {
		return nil, ""
	}
	instant, parsed, reason := parseDeferDate(value)
	if !parsed {
		return nil, reason
	}
	epoch := epochOf(instant)
	return &epoch, ""
}

// state is `--state`: print `<STATE>\t<slug>\t<detail>` and exit 0, or refuse
// with ExitUnresolved.
//
// UNARMED is a claim about a SUBJECT, so it is printed only once the subject is
// known to exist: a record on another branch reads WRONG-BRANCH (the page's own
// tier settles it), and no record anywhere with no page is a refusal on stderr
// with nothing on stdout. `--branch fleet` skips the page test.
func (r *Runner) state(ctx context.Context, subject, branch, vault string, now float64) int {
	if branch == "" {
		branch = r.detectBranch(subject, vault)
	}
	s := slug(subject, branch)
	deferEpoch, deferReason := subjectDeferDate(subject, vault, branch)
	if deferReason != "" {
		fmt.Fprintf(r.Err, "manager-liveness: --state: %s — treating as no defer_date "+
			"(a stand-down stays standing on a read error)\n", deferReason)
	}
	st, detail := r.classify(ctx, s, now, deferEpoch)
	// A marker-only read calls a page-stopped subject OK: the `.stopped` marker is
	// gone but the page still says `stopped: true`, and every running-preferring
	// reader honours the page. Report STOPPED (the vocabulary `--state` already
	// answers, and what `scripts/owner.py` reads) with a detail that names the
	// disagreement, instead of OK over a page that still says stopped. Exit stays 0:
	// `--state` exits 0 for every state it can answer, and a non-zero code is the
	// caller's signal that the child died.
	// The page-stopped override applies to any answer where the marker is absent and
	// the page reads stood down — OK and a stale cadence alike — but never rewrites
	// SLEEPING, INVALID or an already-STOPPED answer.
	if branch != "fleet" && st != "SLEEPING" && st != "INVALID" && st != "STOPPED" {
		if stoppedPath, _ := r.resolve(s, "stopped"); !exists(stoppedPath) {
			if stopped, stopDate, ok, readErr := subjectPageStopped(subject, vault, branch); readErr == nil && ok && stopped {
				st = "STOPPED"
				detail = "page says stopped (no marker)"
				if stopDate != "" {
					detail += " (stop_date " + stopDate + ")"
				}
			}
		}
	}
	if st == "UNARMED" && branch != "fleet" {
		kinds := pageKinds(subject, vault)
		var elsewhere []string
		for _, other := range r.recordBranches(subject) {
			if other != branch {
				elsewhere = append(elsewhere, other)
			}
		}
		// A page ON THE PROBED BRANCH settles it: another tier holding a
		// same-named page AND a record is a DIFFERENT subject.
		if kinds[branch] {
			elsewhere = nil
		}
		var candidates []string
		for kind := range kinds {
			if kind != branch {
				candidates = append(candidates, kind)
			}
		}
		sort.Strings(candidates)
		tier := ""
		switch {
		case len(candidates) > 0:
			tier = candidates[0]
		case len(elsewhere) > 0:
			tier = elsewhere[0]
		}
		if len(elsewhere) > 0 && contains(elsewhere, tier) {
			var also []string
			for _, other := range elsewhere {
				if other != tier {
					also = append(also, other)
				}
			}
			st, detail = "WRONG-BRANCH", "record is on branch "+tier
			if len(elsewhere) > 1 {
				detail += " (also " + strings.Join(also, ", ") + ")"
			}
		} else if len(kinds) == 0 && len(elsewhere) == 0 {
			fmt.Fprintf(r.Err, "manager-liveness: --state refused: %s resolves no record under any "+
				"branch and no page under %s ('24 Goals/', '23 Goals/', '23 Topics/', "+
				"'25 Tasks/', '24 Tasks/') — an "+
				"abbreviated or mistyped subject is not an unarmed one; pass the full page name "+
				"and --vault <vault root>\n", pyRepr(subject), absPath(vault))
			return ExitUnresolved
		}
	}
	fmt.Fprintf(r.Out, "%s\t%s\t%s\n", st, s, detail)
	return 0
}

func contains(values []string, want string) bool {
	for _, value := range values {
		if value == want {
			return true
		}
	}
	return false
}

// detectBranch is the branch for `subject`, or `goal` when nothing resolves:
// an existing prefixed record, then the vault's pages (goal, topic, task), then
// `goal` announced on stderr so a wrong guess is visible.
//
// ⚠️ The order is goal -> topic -> fleet -> task, so a goal or topic literally
// named "Fleet Manager" shadows the fleet record. Kept as the reference has it.
func (r *Runner) detectBranch(subject, vault string) string {
	base := baseSlug(subject)
	for _, branch := range Branches {
		prefix := branch + "--" + base
		if exists(r.path(prefix, "cadence")) || exists(r.path(prefix, "stopped")) {
			return branch
		}
	}
	root := absPath(vault)
	if info, err := os.Stat(filepath.Join(root, "24 Goals", subject+".md")); err == nil && info.Mode().IsRegular() {
		return "goal"
	}
	want := strings.ToLower(subject) + ".md"
	if _, ok := dirHas(filepath.Join(root, "23 Topics"), want); ok {
		return "topic"
	}
	for _, dir := range taskDirs {
		if _, ok := dirHas(filepath.Join(root, dir), want); ok {
			return "task"
		}
	}
	fmt.Fprintf(r.Err, "branch=goal (defaulted — no page resolved for %s)\n", pyRepr(subject))
	return "goal"
}
