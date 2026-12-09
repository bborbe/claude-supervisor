// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"fmt"
	"os"
	"sort"
	"strconv"
	"strings"
	"time"
)

// This file ports `manager-liveness.py`'s `--check`: the sweep over every armed
// subject, the lapse ledger, and the emission rules.
//
// The ledger's whole design exists to fix one defect: a lapse used to be marked
// reported at DETECTION time, so a send that failed was never retried. Measured
// 2026-11-07 — 43 failed sends sat in the ledger and none was retried. Every rule
// below follows from that: `detected_at` is the CROSSING time (not the poll), a
// failed delivery is never consumed, and only `--delivered` stops the re-emit.
const (
	// CheckExitStale is what `--check` returns when at least one lapse is owed.
	CheckExitStale = 10
	// stoppedGracePeriods is how many of its own observed periods a stand-down must
	// stand before it is reported.
	stoppedGracePeriods = 2
	// lapseKindStopped marks a stand-down episode, so a later resume drops it rather
	// than re-emitting it as RECOVERED-PENDING.
	lapseKindStopped = "stopped"
)

// CheckConfig is one `--check` run.
type CheckConfig struct {
	// StateDir holds the subjects' records and the ledger.
	StateDir string
	// GateLoopStateDir is the detached sweep gate's heartbeat root.
	GateLoopStateDir string
	// ProjectsDir holds the Claude Code transcripts.
	ProjectsDir string
	// Now is the instant every age is measured against.
	Now time.Time
	// Registry is the identity-registry probe.
	Registry RegistryProbe
}

// CheckResult is one `--check` run's answer.
type CheckResult struct {
	// Lines are the stdout lines, in the order the sweep emitted them.
	Lines []string
	// ExitCode is CheckExitStale when at least one lapse is owed, 0 otherwise.
	ExitCode int
}

// Stdout renders the lines the way `print()` does.
func (r CheckResult) Stdout() string {
	if len(r.Lines) == 0 {
		return ""
	}
	return strings.Join(r.Lines, "\n") + "\n"
}

// NewLivenessCheckConfig resolves the three directories the sweep reads, from the
// environment overrides the Python honoured. The clock is filled per call by
// `NewLapseCheck`.
func NewLivenessCheckConfig() CheckConfig {
	home, _ := os.UserHomeDir()
	return CheckConfig{
		StateDir:         LivenessStateDir(os.Getenv, home),
		GateLoopStateDir: LivenessGateLoopStateDir(os.Getenv, home),
		ProjectsDir:      LivenessProjectsDir(os.Getenv, home),
	}
}

// Check sweeps every armed subject and reports the lapses owed.
func Check(cfg CheckConfig) (CheckResult, error) {
	nowEpoch := float64(cfg.Now.UnixNano()) / 1e9
	names, err := armedSubjects(cfg.StateDir)
	if err != nil {
		return CheckResult{}, err
	}
	notified, err := readNotifiedLedger(cfg.StateDir)
	if err != nil {
		return CheckResult{}, err
	}
	pending, err := readPendingLedger(cfg.StateDir)
	if err != nil {
		return CheckResult{}, err
	}
	notifiedBefore := copyFloatLedger(notified)
	pendingBefore := copyAnyLedger(pending)

	result := CheckResult{Lines: []string{}}
	turnedStale := false
	still := map[string]bool{}

	for _, slug := range names {
		state, detail := Classify(ClassifyConfig{
			StateDir:         cfg.StateDir,
			GateLoopStateDir: cfg.GateLoopStateDir,
			ProjectsDir:      cfg.ProjectsDir,
			Now:              cfg.Now,
			Registry:         cfg.Registry,
		}, slug)
		lastArm := lastArmEpoch(cfg.StateDir, slug)

		switch state {
		case ManagerLivenessStale, ManagerLivenessInvalid:
			still[slug] = true
			// ⚠️ A pending entry recorded BEFORE the subject's last re-arm describes a
			// lapse the manager has already come back from; the newer lapse supersedes
			// it. Without this, a subject that armed while its report was owed keeps
			// re-announcing the old crossing.
			if entry, found := pending[slug]; found && pendingFloat(entry, "detected_at") < lastArm {
				delete(pending, slug)
			}
			if _, found := pending[slug]; !found {
				notifiedAt, known := notified[slug]
				if !known || notifiedAt < lastArm {
					pending[slug] = map[string]any{
						"detected_at": nowEpoch,
						"detail":      detail,
						"attempts":    0,
						"last_error":  nil,
						"emits":       0,
					}
				}
			}
			if entry, found := pending[slug]; found {
				// ⚠️ Re-emitted on EVERY poll until a delivery is acked. This IS the
				// retry: the transport is a network call that fails routinely.
				result.Lines = append(result.Lines, emitLapse(state, slug, detail, entry))
				turnedStale = true
			}

		case ManagerLivenessStopped:
			// ⚠️ A deliberate stand-down IS reported, but only past two of its own
			// periods. Reporting at once would fire on every ordinary stand-down; the
			// grace lets the operator's own decision stand before the fleet is told.
			age, hasAge := stoodDownAge(cfg.StateDir, slug, nowEpoch)
			period, hasPeriod := ObservedPeriod(cfg.StateDir, slug)
			if !hasPeriod {
				if declared, known := DeclaredInterval(cfg.StateDir, slug); known {
					period, hasPeriod = float64(declared), true
				}
			}
			if hasPeriod {
				threshold := stoppedGracePeriods * period
				if hasAge && float64(age) > threshold {
					still[slug] = true
					// ⚠️ Always NORMALISE to a stopped episode — never reuse an owed
					// LAPSE entry. Reusing it would print the stand-down with the lapse's
					// `crossing=` and leave kind unset, so a later resume would emit
					// RECOVERED-PENDING — the "a stand-down is not a lapse" invariant.
					if entry, found := pending[slug]; found && pendingKind(entry) != lapseKindStopped {
						delete(pending, slug)
					}
					if _, found := pending[slug]; !found {
						notifiedAt, known := notified[slug]
						if !known || notifiedAt < lastArm {
							pending[slug] = map[string]any{
								"detected_at": nowEpoch,
								"detail":      detail,
								"attempts":    0,
								"last_error":  nil,
								"emits":       0,
								"kind":        lapseKindStopped,
							}
						}
					}
					if entry, found := pending[slug]; found {
						result.Lines = append(result.Lines, emitLapse(
							ManagerLivenessStopped, slug,
							fmt.Sprintf("%s age=%ds threshold=%ds", detail, age, int(threshold)),
							entry))
						turnedStale = true
					}
				} else if entry, found := pending[slug]; found &&
					pendingKind(entry) == lapseKindStopped && pendingInt(entry, "emits") == 0 {
					// Drop only an UN-EMITTED stopped episode that is no longer
					// reportable. An episode already emitted and still awaiting ack is
					// kept, so a marker mtime reset (a repeated `--stop` rewrites the
					// file) cannot silence a delivery still owed — it resumes as a
					// `retry=1`, not a new crossing.
					delete(pending, slug)
				}
			}

		default:
			entry, found := pending[slug]
			switch {
			case found && pendingKind(entry) == lapseKindStopped:
				// A stand-down that ended is not a recovered lapse: the operator withdrew
				// a deliberate stop, so there is nothing to recover and nothing owed.
				delete(pending, slug)
			case found:
				// The manager came back before anyone was told. The lapse still happened
				// and the operator is still owed the report, so it stays owed — but
				// saying STALE would be a lie, so it is named for what it is.
				result.Lines = append(result.Lines, emitLapse(
					ManagerLivenessRecoveredPending, slug, detail, entry))
				turnedStale = true
			default:
				if _, known := notified[slug]; known {
					result.Lines = append(result.Lines,
						fmt.Sprintf("RECOVERED %s %s %s", slug, state, detail))
					delete(notified, slug)
				}
			}
		}
	}

	// Prune the reported set to the subjects still lapsed.
	for slug := range notified {
		if !still[slug] {
			delete(notified, slug)
		}
	}
	if !floatLedgersEqual(notified, notifiedBefore) {
		if err := writeNotifiedLedger(cfg.StateDir, notified); err != nil {
			return result, err
		}
	}
	if !anyLedgersEqual(pending, pendingBefore) {
		if err := writePendingLedger(cfg.StateDir, pending); err != nil {
			return result, err
		}
	}
	if turnedStale {
		result.ExitCode = CheckExitStale
	}
	return result, nil
}

// ManagerLivenessRecoveredPending is the word a lapse is re-emitted under when the
// manager came back before its report was delivered.
//
// ⚠️ It is NOT a state `classify` returns: it names an owed delivery whose subject
// has recovered. The line's other tokens are unchanged, so the sender's field-1 kind
// match keeps working.
const ManagerLivenessRecoveredPending ManagerLivenessState = "RECOVERED-PENDING"

// emitLapse renders ONE emission of an owed lapse and increments its emit count.
//
// ⚠️ The FIRST emission of a crossing is the firing; every later one is a RETRY of
// that same firing and carries `retry=1`. Both exit 10 — the sender must keep
// retrying — but a consumer counting FIRINGS gets one per episode instead of one per
// poll, which is the whole difference between a failure rate and a poll count.
//
// ⚠️ `retry=1` is a TRAILING token, never a prefix: the Go consumer matches the kind
// in field 1 and the subject in field 2, so a `RETRY STALE …` spelling would satisfy
// every test here and silently drop every retry from delivery.
func emitLapse(
	state ManagerLivenessState,
	subject, detail string,
	entry map[string]any,
) string {
	emits := pendingInt(entry, "emits") + 1
	entry["emits"] = emits
	retry := ""
	if emits > 1 {
		retry = " retry=1"
	}
	return fmt.Sprintf("%s %s %s crossing=%s%s",
		state, subject, detail, isoUTC(pendingFloat(entry, "detected_at")), retry)
}

// armedSubjects lists the armed slugs, dropping a legacy flat record whose prefixed
// twin exists.
//
// ⚠️ Without the drop, every manager that migrated leaves its old flat record behind
// and `--check` reports it STALE forever while the manager is healthy.
func armedSubjects(stateDir string) ([]string, error) {
	entries, err := os.ReadDir(stateDir)
	if err != nil {
		if os.IsNotExist(err) {
			return []string{}, nil
		}
		return nil, err
	}
	all := []string{}
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".cadence") {
			continue
		}
		all = append(all, strings.TrimSuffix(entry.Name(), ".cadence"))
	}
	sort.Strings(all)
	prefixedBases := map[string]bool{}
	for _, name := range all {
		if idx := strings.Index(name, "--"); idx >= 0 {
			prefixedBases[name[idx+2:]] = true
		}
	}
	names := make([]string, 0, len(all))
	for _, name := range all {
		if strings.Contains(name, "--") || !prefixedBases[name] {
			names = append(names, name)
		}
	}
	return names, nil
}

// lastArmEpoch is when the subject last armed, from its cadence file's mtime; 0 when
// unreadable.
func lastArmEpoch(stateDir, slug string) float64 {
	path, _ := ResolveRecord(stateDir, slug, "cadence")
	info, err := os.Stat(path)
	if err != nil {
		return 0
	}
	return float64(info.ModTime().UnixNano()) / 1e9
}

// stoodDownAge is how long the subject's `.stopped` marker has stood.
//
// None means the marker vanished between `classify` and here (a resume raced the
// poll), which is not evidence of an age.
func stoodDownAge(stateDir, slug string, nowEpoch float64) (int, bool) {
	path, _ := ResolveRecord(stateDir, slug, "stopped")
	info, err := os.Stat(path)
	if err != nil {
		return 0, false
	}
	return int(nowEpoch - float64(info.ModTime().UnixNano())/1e9), true
}

// pendingFloat reads a numeric field from a pending entry, defaulting to 0.
func pendingFloat(entry map[string]any, key string) float64 {
	if value, ok := entry[key].(float64); ok {
		return value
	}
	return 0
}

// pendingInt reads an integer field from a pending entry, defaulting to 0.
func pendingInt(entry map[string]any, key string) int {
	if value, ok := entry[key].(float64); ok {
		return int(value)
	}
	return 0
}

// pendingKind reads the episode kind, empty when the entry carries none.
func pendingKind(entry map[string]any) string {
	if value, ok := entry["kind"].(string); ok {
		return value
	}
	return ""
}

// copyFloatLedger is a shallow copy, for the write-if-changed comparison.
func copyFloatLedger(in map[string]float64) map[string]float64 {
	out := make(map[string]float64, len(in))
	for key, value := range in {
		out[key] = value
	}
	return out
}

// copyAnyLedger is a deep-enough copy of the pending set for the same comparison.
func copyAnyLedger(in map[string]map[string]any) map[string]map[string]any {
	out := make(map[string]map[string]any, len(in))
	for key, value := range in {
		entry := make(map[string]any, len(value))
		for field, fieldValue := range value {
			entry[field] = fieldValue
		}
		out[key] = entry
	}
	return out
}

// floatLedgersEqual reports whether two reported sets match.
func floatLedgersEqual(a, b map[string]float64) bool {
	if len(a) != len(b) {
		return false
	}
	for key, value := range a {
		if other, ok := b[key]; !ok || other != value {
			return false
		}
	}
	return true
}

// anyLedgersEqual reports whether two pending sets match field by field.
func anyLedgersEqual(a, b map[string]map[string]any) bool {
	if len(a) != len(b) {
		return false
	}
	for key, entry := range a {
		other, ok := b[key]
		if !ok || len(entry) != len(other) {
			return false
		}
		for field, value := range entry {
			if !anyEqual(other[field], value) {
				return false
			}
		}
	}
	return true
}

// anyEqual compares two decoded JSON scalars.
func anyEqual(a, b any) bool {
	if a == nil || b == nil {
		return a == nil && b == nil
	}
	return fmt.Sprintf("%v", a) == fmt.Sprintf("%v", b)
}

// parseIntText is the decimal parse the ledger uses.
func parseIntText(text string) (int, error) { return strconv.Atoi(text) }
