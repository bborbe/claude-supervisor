// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// This file ports `manager-liveness.py`'s `classify()` — the state machine behind
// `--check` and `--state`.
//
// Every branch carries an operator ruling tied to a measured incident, and several
// of them exist because the obvious reading was WRONG in a way that cost real
// hours. The comments below name the ones a port is most likely to "simplify"
// away; none of them may be dropped.
const (
	// DeclaredK bounds the observed period against the DECLARED cadence. Without it a
	// manager that stops rounding teaches the record its own silence: the Attention
	// Board goal declared 900 s, its gaps grew to a 51 030 s median, and its limit
	// followed them to 127 755 s, so 18 h with no round read OK (2026-11-15).
	DeclaredK = 5
	// GoalBoundK caps the goal tier against its OBSERVED period, not the declared
	// interval: the goal loop arms no wakeup, so the declared value describes the gate
	// prompt, not this manager's cadence. `DeclaredK x declared` lapsed a live goal
	// manager ~6x early (2026-11-16: limit=4680 s against observed=30105 s).
	GoalBoundK = 2
	// LivenessSlack is the tick's own runtime plus ordinary jitter.
	LivenessSlack = 180.0
	// GateAliveSeconds: the loop is alive if ANY subject heartbeat is this fresh.
	GateAliveSeconds = 1800.0
	// GateSubjectFreshSeconds: a subject's own heartbeat this old is not being ticked.
	GateSubjectFreshSeconds = 7200.0
)

// ManagerLivenessState is one word `classify()` answers.
//
// ⚠️ Named for the manager-liveness classifier on purpose: this package already
// carries `LivenessState` (the BINARY live / not-live session verdict) and `State`
// (a Claude Code session's own state). Conflating any two of them is how a reader
// ends up treating "this loop missed a round" as "this process is dead".
type ManagerLivenessState string

// The classifier's vocabulary. `UNARMED` and `INVALID` are different answers and must
// never be collapsed: INVALID means a record EXISTS and cannot be read (a probe
// failure); UNARMED means no record exists under either name, which is a fact about
// the fleet, not a failure to measure it. Measured 2026-10-20: every never-armed goal
// read INVALID, so a reader could not tell "needs a manager started" from "cannot tell".
const (
	ManagerLivenessOK       ManagerLivenessState = "OK"
	ManagerLivenessWorking  ManagerLivenessState = "WORKING"
	ManagerLivenessLapsed   ManagerLivenessState = "LAPSED"
	ManagerLivenessIdle     ManagerLivenessState = "IDLE"
	ManagerLivenessStale    ManagerLivenessState = "STALE"
	ManagerLivenessSleeping ManagerLivenessState = "SLEEPING"
	ManagerLivenessStopped  ManagerLivenessState = "STOPPED"
	ManagerLivenessUnarmed  ManagerLivenessState = "UNARMED"
	ManagerLivenessInvalid  ManagerLivenessState = "INVALID"
	ManagerLivenessExited   ManagerLivenessState = "EXITED"
)

// sessionIDShape is a conservative allow-list, not a uuid match: the id is spliced
// into a glob, so a metacharacter would widen the search past ProjectsDir and lend
// one session's age to another.
var sessionIDShape = regexp.MustCompile(`^[0-9a-zA-Z-]{1,64}$`)

// RegistryProbe answers whether the identity registry still holds a session as
// non-dead. `known` false means "could not tell", which must never read as death.
//
// ⚠️ `alive` false is not death either, on its own: Claude Code deletes the registry
// row on exit, so an absent row covers a session that died AND one spawned moments
// ago. The EXITED branch therefore requires a second signal — an idle transcript.
type RegistryProbe func(sessionID string) (alive bool, known bool)

// ClassifyConfig carries the paths and the clock the classifier reads.
type ClassifyConfig struct {
	// StateDir holds the subject's markers, ring and ledger.
	StateDir string
	// GateLoopStateDir holds the detached sweep gate's per-subject heartbeats.
	GateLoopStateDir string
	// ProjectsDir holds the Claude Code transcripts the work signal reads.
	ProjectsDir string
	// Now is the instant every age is measured against.
	Now time.Time
	// DeferDate is the page's `defer_date`, when the caller holds one. `--check` passes
	// none; `--state` does, because it is the only caller holding the page name.
	DeferDate *time.Time
	// Registry is the identity-registry probe. Nil means "cannot tell".
	Registry RegistryProbe
}

// Classify answers (state, detail) for one subject.
//
// `OK` means a round ran inside the limit, and only that. Past the limit a moving
// transcript reads WORKING and an armed manager that produced nothing reads IDLE;
// neither is a lapse and nothing restarts either. Past the hard cap a moving
// transcript reads LAPSED — the manager is alive but will not be woken again, which
// is a lapse to report and still not a restart. Only STALE and INVALID are acted on.
//
//nolint:funlen,gocognit,gocyclo,maintidx,nestif // mirrors classify() branch for branch; each branch has its own spec
func Classify(cfg ClassifyConfig, slug string) (ManagerLivenessState, string) {
	stoppedPath, stoppedLegacy := ResolveRecord(cfg.StateDir, slug, "stopped")
	stopped := fileExists(stoppedPath)

	var deferEpoch *float64
	if cfg.DeferDate != nil {
		epoch := float64(cfg.DeferDate.UnixNano()) / 1e9
		deferEpoch = &epoch
	}
	nowEpoch := float64(cfg.Now.UnixNano()) / 1e9

	// ⚠️ SLEEPING is checked BEFORE the cadence age. A date-gated subject does not
	// re-arm until its instant, so its cadence file ages far past the stale limit by
	// design — measuring it as a lapse is the false STALE this state exists to remove.
	// Once the instant has PASSED the marker stops suppressing anything and the normal
	// age arithmetic runs, so a manager that failed to wake still reads STALE.
	if until, untilText, ok := readSleep(cfg.StateDir, slug); ok && nowEpoch < until {
		return ManagerLivenessSleeping, fmt.Sprintf("until %s (%ds remaining)", untilText, int(until-nowEpoch))
	}
	// The page's `defer_date` is the SECOND date gate, and it is the one a stand-down is
	// actually set alongside: `/supervisor:stop` after `vault-cli goal set … defer_date`
	// is the documented pair, and it writes no `.sleeping` marker at all.
	if deferEpoch != nil && nowEpoch < *deferEpoch {
		return ManagerLivenessSleeping, fmt.Sprintf("defer_date until %s (%ds remaining)",
			isoUTC(*deferEpoch), int(*deferEpoch-nowEpoch))
	}

	// ⚠️ Only the `defer_date` releases a stand-down — never a `.sleeping` marker. A
	// `.sleeping` marker routinely LINGERS on subjects slept for an unrelated reason, so
	// letting it release the stand-down would resurrect a session the operator
	// deliberately stopped. Keyed on a PARSED instant, never on the marker's existence:
	// an unparseable `defer_date` is not evidence a gate passed, so it fails closed.
	gatePassed := deferEpoch != nil && nowEpoch >= *deferEpoch
	if stopped && !gatePassed {
		if stoppedLegacy {
			return ManagerLivenessStopped, "marker present (legacy record)"
		}
		return ManagerLivenessStopped, "marker present"
	}

	// ⚠️ Keyed on the FILE's existence, not the parsed instant: an unparseable
	// `.sleeping` reads as absent from readSleep, and keying on the parse would let the
	// gate-driven fallback return OK for a date-gated goal the gate cannot wake.
	sleepPath, _ := ResolveRecord(cfg.StateDir, slug, "sleeping")
	sleepPending := fileExists(sleepPath)

	cadencePath, cadenceLegacy := ResolveRecord(cfg.StateDir, slug, "cadence")
	rawCadence, readErr := os.ReadFile(cadencePath)
	if readErr != nil {
		if os.IsNotExist(readErr) {
			return ManagerLivenessUnarmed, "no cadence file under either name"
		}
		return ManagerLivenessInvalid, fmt.Sprintf("unreadable cadence file (%s)", readErr)
	}
	interval, convErr := parseInt(strings.TrimSpace(string(rawCadence)))
	if convErr != nil {
		return ManagerLivenessInvalid, fmt.Sprintf("unreadable cadence file (%s)", convErr)
	}
	cadenceMtime, statErr := os.Stat(cadencePath)
	if statErr != nil {
		return ManagerLivenessInvalid, fmt.Sprintf("unreadable cadence file (%s)", statErr)
	}
	age := int(nowEpoch - float64(cadenceMtime.ModTime().UnixNano())/1e9)

	// Measure against the manager's OBSERVED period, never the delay it reports: a tick
	// costs real time on top of the delay, so a limit built from the delay alone sits
	// below the true period and fires on a live manager every cycle.
	period, hasPeriod := ObservedPeriod(cfg.StateDir, slug)
	var bound, limit float64
	var basis string
	if strings.HasPrefix(slug, "goal--") && hasPeriod {
		// The goal tier's cadence IS the observed period: the detached sweep gate is its
		// sole wake source, so an ageing `.cadence` between gate wakes is expected.
		bound = GoalBoundK * period
		limit = period + LivenessSlack
		basis = fmt.Sprintf("period=%ds(goal-tier observed) bound=%ds(%dx observed)",
			int(period), int(bound), GoalBoundK)
	} else {
		bound = float64(DeclaredK * interval)
		switch {
		case hasPeriod && period > bound:
			// `period=` carries the BOUNDED value: answer-path-check sizes its reach
			// window from that field, so the unbounded observation goes in its own.
			limit = bound + LivenessSlack
			basis = fmt.Sprintf("period=%ds(bounded %dx declared) observed=%ds",
				int(bound), DeclaredK, int(period))
		case hasPeriod:
			limit = period + LivenessSlack
			basis = fmt.Sprintf("period=%ds(observed)", int(period))
		default:
			limit = float64(interval) + LivenessSlack
			basis = fmt.Sprintf("period=%ds(reported)", interval)
		}
	}
	if cadenceLegacy {
		// A pre-split record is a manager that has not re-armed since the split, and the
		// age is measured against a file nothing will refresh.
		basis += " legacy-record"
	}
	work, hasWork := workAge(cfg.StateDir, cfg.ProjectsDir, slug, nowEpoch)
	workField := " work=none"
	if hasWork {
		workField = fmt.Sprintf(" work=%ds", work)
	}
	detail := fmt.Sprintf("age=%ds limit=%ds %s%s", age, int(limit), basis, workField)

	// ⚠️ EXITED covers the FRESH-cadence case only, and `age <= limit` is load-bearing.
	// A `.cadence` file is written by `--arm` and nothing deletes it when the session
	// exits, so a manager that died minutes ago keeps a FRESH record and read OK — that
	// masking is the defect. Measured 2026-11-18: five flagged managers had exited while
	// `--state` reported OK.
	//
	// ⚠️ A STALE cadence must keep reading STALE: every consumer acts on STALE/INVALID
	// only, so claiming this population for EXITED would drop the very managers that
	// need restarting out of both the alert set and the restart set.
	sessionID, hasSession := readSessionMarker(cfg.StateDir, slug)
	// Compared as float64, not int(limit): Python compares `age <= limit` with age an
	// int and limit a float, so truncating here would make the EXITED window stricter
	// than the reference for a fractional limit.
	if float64(age) <= limit && hasSession && hasWork && float64(work) > limit {
		// ⚠️ A gate-watched goal manager is never EXITED: the gate holds the subject
		// between wakes, so an unregistered `.session` id and a still transcript are the
		// NORMAL state, not death. Called LAZILY, only for a subject that could
		// otherwise be EXITED — it costs a directory walk per subject.
		gateHeld := false
		if strings.HasPrefix(slug, "goal--") {
			if subjectAge, loopAlive, ok := gateWatched(cfg.GateLoopStateDir, slug, nowEpoch); ok {
				gateHeld = loopAlive && float64(subjectAge) <= GateSubjectFreshSeconds
			}
		}
		alive, known := false, false
		if cfg.Registry != nil {
			alive, known = cfg.Registry(sessionID)
		}
		if !gateHeld && known && !alive {
			return ManagerLivenessExited, fmt.Sprintf(
				"%s exited (fresh cadence, no NON-DEAD registry entry for %s; transcript idle %ds)",
				detail, cutRunes(sessionID, 8), work)
		}
	}

	if float64(age) > limit {
		// A ROUND did not happen inside the limit — but a round is not the only thing a
		// manager does. `work` is the transcript age, refreshed by ANY turn, so this is
		// the direction the record used to miss: a session working without a round read
		// STALE and could be restarted mid-work.
		//
		// ⚠️ WORKING, never OK. The work signal proves the session is alive and busy, so
		// nothing may restart it mid-turn — but it is not running its loop, and OK said
		// it was.
		if hasWork && float64(work) <= limit {
			if float64(age) > bound {
				// ⚠️ LAPSED, never WORKING, once past the hard cap. The work signal
				// proves the session is ALIVE; it does not prove it will ever round
				// again. Measured 2026-11-15: seven goal-manager loops sat dead for up to
				// 15 h while every keep-alive round counted a fresh `work=` as healthy.
				return ManagerLivenessLapsed, fmt.Sprintf(
					"%s lapsed (no round past the cap; work %ds ago)", detail, work)
			}
			return ManagerLivenessWorking, fmt.Sprintf("%s working (no round; work %ds ago)", detail, work)
		}
		// Goal tier only: the detached sweep gate is its sole wake source. A fresh gate
		// heartbeat means the manager is watched; without it, STALE stands. An EXPIRED
		// sleep marker is the exception — it stays STALE so the keepalive recovers it.
		if strings.HasPrefix(slug, "goal--") && !sleepPending {
			if subjectAge, loopAlive, ok := gateWatched(cfg.GateLoopStateDir, slug, nowEpoch); ok {
				if loopAlive && float64(subjectAge) <= GateSubjectFreshSeconds {
					// ⚠️ IDLE, never OK. A gate tick proves the TIMER works and that this
					// manager will be woken; it proves nothing about whether the manager
					// produced anything.
					return ManagerLivenessIdle, fmt.Sprintf(
						"%s gate-driven (gate tick %ds ago; no round, no work)", detail, subjectAge)
				}
				if !loopAlive {
					// The gate is down: restarting the manager will not help, and reporting
					// STALE here turns one dead gate into an uncapped restart storm.
					return ManagerLivenessIdle, detail + " gate-down (no gate tick in the window; no round, no work)"
				}
			}
		}
		return ManagerLivenessStale, detail
	}
	return ManagerLivenessOK, detail
}

// readSleep reads `<slug>.sleeping` as (epoch, text). An unreadable or empty marker
// reads as ABSENT, never as a future instant: a lapsed manager hidden behind a
// corrupt file is exactly the loss the liveness layer exists to catch.
func readSleep(stateDir, slug string) (float64, string, bool) {
	path, _ := ResolveRecord(stateDir, slug, "sleeping")
	raw, err := os.ReadFile(path)
	if err != nil {
		return 0, "", false
	}
	text := strings.TrimSpace(string(raw))
	if text == "" {
		return 0, "", false
	}
	parsed, parseErr := parseISOInstant(text)
	if parseErr != nil {
		return 0, "", false
	}
	return float64(parsed.UnixNano()) / 1e9, text, true
}

// parseISOInstant accepts RFC3339 and a bare local timestamp, matching Python's
// `datetime.fromisoformat` after its `Z` substitution.
func parseISOInstant(text string) (time.Time, error) {
	if parsed, err := time.Parse(time.RFC3339, text); err == nil {
		return parsed, nil
	}
	return time.ParseInLocation("2006-01-02T15:04:05", text, time.Local)
}

// readSessionMarker is the session id the subject's arm record names.
func readSessionMarker(stateDir, slug string) (string, bool) {
	path, _ := ResolveRecord(stateDir, slug, "session")
	raw, err := os.ReadFile(path)
	if err != nil {
		return "", false
	}
	sid := strings.TrimSpace(string(raw))
	if sid == "" || !sessionIDShape.MatchString(sid) {
		return "", false
	}
	return sid, true
}

// workAge is seconds since the manager session last did anything, or (0, false) when
// it cannot be read.
//
// ⚠️ The transcript, not a marker, and not the gate heartbeat. A marker would be an
// instruction the fleet has to follow, and the gate heartbeat proves the timer works,
// never that the manager did anything. The transcript is the artifact the session
// writes by existing, so it needs no cooperation.
func workAge(stateDir, projectsDir, slug string, nowEpoch float64) (int, bool) {
	sid, ok := readSessionMarker(stateDir, slug)
	if !ok {
		return 0, false
	}
	//nolint:gosec // G703: sid is validated by sessionIDShape above, so no separator or traversal
	matches, globErr := filepath.Glob(filepath.Join(projectsDir, "*", sid+".jsonl"))
	if globErr != nil || len(matches) == 0 {
		return 0, false
	}
	newest := time.Time{}
	for _, match := range matches {
		info, statErr := os.Stat(match)
		if statErr != nil {
			continue
		}
		if info.ModTime().After(newest) {
			newest = info.ModTime()
		}
	}
	if newest.IsZero() {
		return 0, false
	}
	return int(nowEpoch - float64(newest.UnixNano())/1e9), true
}

// gateWatched reads the detached gate's heartbeats.
//
// `loopAlive` says whether ANY subject was ticked within GateAliveSeconds (a dead
// loop), and `subjectAge` says how long ago THIS subject was ticked (a subject
// dropped from enumeration, whose old heartbeat would otherwise read as watched
// forever). The two are separate so the caller can tell "the gate is down" from "the
// gate is up but not watching this subject": the first must not restart-storm the
// tier, the second is a real lapse.
//
// ⚠️ Known limitation: the match is by bare filename across every vault directory.
// The namespace is deliberately flat and the classifier has no vault to scope by, so
// a same-named goal in another vault can keep this heartbeat fresh for up to
// GateSubjectFreshSeconds. Bounded, not new.
//
//nolint:gocognit // mirrors gate_watched's two-signal read; the spec pins both
func gateWatched(gateLoopStateDir, slug string, nowEpoch float64) (int, bool, bool) {
	base := slug
	if idx := strings.Index(slug, "--"); idx >= 0 {
		base = slug[idx+2:]
	}
	vaults, err := os.ReadDir(gateLoopStateDir)
	if err != nil {
		return 0, false, false
	}
	var subjectMtime, newestMtime time.Time
	for _, vault := range vaults {
		if !vault.IsDir() {
			continue
		}
		files, readErr := os.ReadDir(filepath.Join(gateLoopStateDir, vault.Name()))
		if readErr != nil {
			continue
		}
		for _, file := range files {
			if !strings.HasSuffix(file.Name(), ".heartbeat") {
				continue
			}
			info, statErr := file.Info()
			if statErr != nil {
				continue
			}
			if info.ModTime().After(newestMtime) {
				newestMtime = info.ModTime()
			}
			if file.Name() == base+".heartbeat" && info.ModTime().After(subjectMtime) {
				subjectMtime = info.ModTime()
			}
		}
	}
	if subjectMtime.IsZero() || newestMtime.IsZero() {
		return 0, false, false
	}
	subjectAge := int(nowEpoch - float64(subjectMtime.UnixNano())/1e9)
	loopAlive := nowEpoch-float64(newestMtime.UnixNano())/1e9 <= GateAliveSeconds
	return subjectAge, loopAlive, true
}

// isoUTC renders an epoch as the UTC ISO-8601 second the ledger and the sender speak.
func isoUTC(epoch float64) string {
	seconds := int64(epoch)
	nanos := int64((epoch - float64(seconds)) * 1e9)
	return time.Unix(seconds, nanos).UTC().Format("2006-01-02T15:04:05Z")
}

// fileExists reports whether a path is present.
func fileExists(path string) bool {
	_, err := os.Stat(path) //nolint:gosec // G703: stateDir is this package's own state directory
	return err == nil
}

// parseInt parses a trimmed decimal integer.
func parseInt(text string) (int, error) {
	return strconv.Atoi(text)
}
