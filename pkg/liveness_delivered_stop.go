// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/bborbe/errors"
)

// This file ports `manager-liveness.py --delivered <slug>` and `--stop`, the two
// verbs that WRITE the liveness state. The predicates live in
// `liveness_stood_down.go` and (later) the classifier; these two only mutate the
// ledger and the stand-down markers.
//
// ⚠️ **No second writer.** `.stopped`, `.reset`, `.sleeping` and `.arms` are the
// reference's files. A caller that re-derived a marker path would be the silent
// drift the reference's own docstring warns about, so the path builders below are
// the single home for these names.
const (
	// NotifiedFile records which lapses the operator has been told about.
	NotifiedFile = "liveness-notified.json"
	// PendingFile records which lapses are still owed a report.
	PendingFile = "liveness-pending.json"
	// standDownBranch* are the branches a slug may carry.
	standDownBranchGoal  = "goal"
	standDownBranchTopic = "topic"
	standDownBranchFleet = "fleet"
	standDownBranchTask  = "task"
	// stopRefusedLiveWorkersExit is what `--stop` returns when the caller still has
	// live spawned workers. The marker is NOT written.
	stopRefusedLiveWorkersExit = 1
)

// standDownBranches is the reference's BRANCHES tuple.
var standDownBranches = []string{
	standDownBranchGoal, standDownBranchTopic, standDownBranchFleet, standDownBranchTask,
}

// legacyExts is the reference's LEGACY_EXTS — the pre-split records retired once a
// prefixed twin exists. ⚠️ `.stopped` is deliberately absent: it is RENAMED, never
// removed, because deleting it would destroy a stand-down still in force.
var legacyExts = []string{"cadence", "arms", "reset"}

// nonSlugRun matches every run of characters the base transform collapses.
var nonSlugRun = regexp.MustCompile(`[^a-z0-9]+`)

// BaseSlug is `base_slug`: lowercase, every non-alphanumeric run to one dash,
// leading and trailing dashes trimmed.
func BaseSlug(subject string) string {
	return strings.Trim(nonSlugRun.ReplaceAllString(strings.ToLower(subject), "-"), "-")
}

// Slug is `slug(subject, branch)` — `<branch>--<base>`.
//
// ⚠️ The prefix is not decoration. A topic and a goal may share a name, so a flat
// slug lets one subject's record overwrite the other's in the one flat directory.
func Slug(subject, branch string) (string, error) {
	for _, known := range standDownBranches {
		if branch == known {
			return branch + "--" + BaseSlug(subject), nil
		}
	}
	return "", fmt.Errorf("branch must be one of %v, got %q", standDownBranches, branch)
}

// DeliveredResult is one `--delivered` run.
type DeliveredResult struct {
	// Message is the single stdout line: `delivered <slug>` or `not-pending <slug>`.
	Message string
	// ExitCode is always 0 — the ack is idempotent by design.
	ExitCode int
}

// Delivered acks ONE lapse, moving it from owed to reported.
//
// The ack is the one event that proves the transport carried the report, so it is
// the only thing allowed to stop `--check` re-emitting the lapse. It stores the
// CROSSING time rather than now: a manager that re-armed while the report was owed
// has a newer arm than the crossing, so `notified[s] < last_arm(s)` still starts a
// new lapse.
//
// A slug with no pending entry is not an error — the sender acks every slug it was
// told about, and one can be superseded between the check and the ack.
func Delivered(ctx context.Context, stateDir, slug string) (DeliveredResult, error) {
	pending, err := readPendingLedger(stateDir)
	if err != nil {
		return DeliveredResult{}, errors.Wrap(ctx, err, "read pending ledger failed")
	}
	entry, found := pending[slug]
	if !found {
		return DeliveredResult{Message: "not-pending " + slug}, nil
	}
	delete(pending, slug)

	notified, err := readNotifiedLedger(stateDir)
	if err != nil {
		return DeliveredResult{}, errors.Wrap(ctx, err, "read notified ledger failed")
	}
	// A missing or non-numeric crossing cannot start a new lapse, so 0 is the
	// reference's own fallback and keeps the ack from wedging.
	notified[slug] = crossingOf(entry)

	if err := writePendingLedger(stateDir, pending); err != nil {
		return DeliveredResult{}, errors.Wrap(ctx, err, "write pending ledger failed")
	}
	if err := writeNotifiedLedger(stateDir, notified); err != nil {
		return DeliveredResult{}, errors.Wrap(ctx, err, "write notified ledger failed")
	}
	return DeliveredResult{Message: "delivered " + slug}, nil
}

// crossingOf reads an entry's `detected_at`, defaulting to 0.
func crossingOf(entry map[string]any) float64 {
	if value, ok := entry["detected_at"].(float64); ok {
		return value
	}
	return 0
}

// LiveWorkerProbe answers which of a session's spawned workers are still live.
//
// ⚠️ A **nil** slice means UNKNOWN — the join could not read its sources — and is
// NOT the same as an empty one. The reference distinguishes them: a non-empty list
// refuses the stand-down, an unknown one writes the marker and warns, and an empty
// one writes it silently.
type LiveWorkerProbe func(ctx context.Context, sessionID string) ([]string, error)

// StopResult is one `--stop` run.
type StopResult struct {
	// Slug is the marker name written, empty when the stand-down was refused.
	Slug string
	// Message is the stdout line: `stopped <slug>`, or empty on a refusal.
	Message string
	// Warnings are the stderr lines, in the order the reference emits them.
	Warnings []string
	// ExitCode is 0 on a stand-down, stopRefusedLiveWorkersExit on a refusal.
	ExitCode int
}

// Stop stands one subject down: the `.stopped` marker, the `.reset` epoch beside
// it, and the legacy-record migration.
//
// `callerSessionID` is the reference's `CLAUDE_CODE_SESSION_ID` /
// `CLAUDE_SESSION_ID` lookup, passed in so a test controls it. An empty caller
// skips the guard entirely — a script or a test has no manager to protect.
func Stop(
	ctx context.Context,
	stateDir, subject, branch, callerSessionID string,
	now time.Time,
	liveWorkers LiveWorkerProbe,
) (StopResult, error) {
	result := StopResult{Warnings: []string{}}
	slug, err := Slug(subject, branch)
	if err != nil {
		return result, errors.Wrapf(ctx, err, "slug %q/%q failed", subject, branch)
	}

	if callerSessionID != "" && liveWorkers != nil {
		workers, probeErr := liveWorkers(ctx, callerSessionID)
		switch {
		case probeErr != nil:
			// Unreadable is UNKNOWN, never "none live" — standing down on no
			// evidence is the failure this guard exists to prevent.
			result.Warnings = append(result.Warnings, fmt.Sprintf(
				"warning: liveness-unknown — %s's live workers could not be counted; "+
					"writing the stand-down marker unverified", callerSessionID))
		case workers == nil:
			result.Warnings = append(result.Warnings, fmt.Sprintf(
				"warning: liveness-unknown — %s's live workers could not be counted; "+
					"writing the stand-down marker unverified", callerSessionID))
		case len(workers) > 0:
			// Positive evidence of live workers: refuse. Their permission prompts
			// park with this manager, and only it can release them.
			short := make([]string, 0, len(workers))
			for _, worker := range workers {
				short = append(short, cutRunes(worker, 8))
			}
			result.Warnings = append(result.Warnings, fmt.Sprintf(
				"refused: live-workers %s — %s still has %d live worker(s); a "+
					"stand-down would leave them without an answer path",
				strings.Join(short, ", "), callerSessionID, len(workers)))
			result.ExitCode = stopRefusedLiveWorkersExit
			return result, nil
		}
	}

	migrated, err := writeStandDownMarker(ctx, stateDir, subject, branch, slug, now)
	if err != nil {
		return result, errors.Wrap(ctx, err, "write stand-down marker failed")
	}
	result.Warnings = append(result.Warnings, migrated...)
	result.Slug = slug
	result.Message = "stopped " + slug
	return result, nil
}

// writeStandDownMarker performs the reference's three writes and returns the
// stderr lines the legacy migration emitted.
func writeStandDownMarker(
	ctx context.Context,
	stateDir, subject, branch, slug string,
	now time.Time,
) ([]string, error) {
	// The marker's format is the one `--stood-down-past` parses. Writing a
	// different one here would make the two verbs disagree about the same file.
	if err := writeAtomic(stateDir, slug+".stopped",
		now.Format(markerTimeLayout)+"\n"); err != nil {
		return nil, err
	}
	// The epoch an arm consumes to start a fresh cadence sample. Written here
	// rather than derived from the marker's mtime because the marker outlives the
	// arm: "when did this subject stop" and "has the history been reset" are two
	// questions, and the second must be answered once, not once per arm.
	if err := writeAtomic(stateDir, slug+".reset",
		fmt.Sprintf("%d\n", now.Unix())); err != nil {
		return nil, err
	}
	return migrateLegacy(stateDir, subject, slug), nil
}

// migrateLegacy retires a pre-split unprefixed record once its prefixed twin is
// written, and RENAMES a legacy `.stopped` rather than removing it.
//
// ⚠️ Without this, `--check` keeps reading the flat `<base>.cadence` the old
// release wrote, and every manager that re-arms under the new name leaves it to
// age into a false STALE — measured 2026-10-20: 55 unprefixed records against 0
// prefixed, so the first `--check` after the split would have reported every live
// manager as lapsed.
func migrateLegacy(stateDir, subject, slug string) []string {
	base := BaseSlug(subject)
	warnings := []string{}
	removed := []string{}
	for _, ext := range legacyExts {
		legacy := filepath.Join(stateDir, base+"."+ext)
		if _, statErr := os.Stat(legacy); statErr != nil {
			continue
		}
		if rmErr := os.Remove(legacy); rmErr == nil {
			removed = append(removed, ext)
		}
	}
	if len(removed) > 0 {
		warnings = append(warnings, fmt.Sprintf(
			"migrated legacy %s (%s)", base, strings.Join(removed, ", ")))
	}
	legacyStop := filepath.Join(stateDir, base+".stopped")
	if _, statErr := os.Stat(legacyStop); statErr != nil {
		return warnings
	}
	prefixedStop := filepath.Join(stateDir, slug+".stopped")
	if _, statErr := os.Stat(prefixedStop); statErr == nil {
		_ = os.Remove(legacyStop)
	} else if renameErr := os.Rename(legacyStop, prefixedStop); renameErr != nil {
		return warnings
	}
	return append(warnings, fmt.Sprintf(
		"migrated legacy %s.stopped -> %s.stopped", base, slug))
}

// readPendingLedger reads the owed set. An unreadable or malformed file reads as
// empty, which is the reference's own behaviour — the alternative is a tick that
// cannot ack anything at all.
func readPendingLedger(stateDir string) (map[string]map[string]any, error) {
	raw, err := os.ReadFile(filepath.Join(stateDir, PendingFile))
	if err != nil {
		return map[string]map[string]any{}, nil
	}
	out := map[string]map[string]any{}
	if unmarshalErr := json.Unmarshal(raw, &out); unmarshalErr != nil {
		return map[string]map[string]any{}, nil
	}
	return out, nil
}

// readNotifiedLedger reads the reported set.
func readNotifiedLedger(stateDir string) (map[string]float64, error) {
	raw, err := os.ReadFile(filepath.Join(stateDir, NotifiedFile))
	if err != nil {
		return map[string]float64{}, nil
	}
	out := map[string]float64{}
	if unmarshalErr := json.Unmarshal(raw, &out); unmarshalErr != nil {
		return map[string]float64{}, nil
	}
	return out, nil
}

// writePendingLedger writes the owed set with sorted keys, as the reference does.
func writePendingLedger(stateDir string, pending map[string]map[string]any) error {
	encoded, err := json.Marshal(sortedAnyMap(pending))
	if err != nil {
		return err
	}
	return writeAtomic(stateDir, PendingFile, string(encoded)+"\n")
}

// writeNotifiedLedger writes the reported set with sorted keys.
func writeNotifiedLedger(stateDir string, notified map[string]float64) error {
	encoded, err := json.Marshal(sortedFloatMap(notified))
	if err != nil {
		return err
	}
	return writeAtomic(stateDir, NotifiedFile, string(encoded)+"\n")
}

// sortedAnyMap returns a JSON encoder that emits keys in sorted order. Go's
// encoding/json already sorts map keys, so this is the identity — kept as a named
// step so the ordering contract is visible rather than incidental.
func sortedAnyMap(in map[string]map[string]any) map[string]map[string]any { return in }

// sortedFloatMap is sortedAnyMap's counterpart for the reported set.
func sortedFloatMap(in map[string]float64) map[string]float64 { return in }

// writeAtomic writes a file by rename, so a reader never sees a half-written one.
func writeAtomic(stateDir, name, text string) error {
	if err := os.MkdirAll(stateDir, 0o755); err != nil {
		return err
	}
	path := filepath.Join(stateDir, name)
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, []byte(text), 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

// cutRunes shortens a string to at most n runes with NO ellipsis, because the
// reference's refusal prints `c[:8]` verbatim. The package's `truncateRunes`
// appends "…" and is the wrong tool here.
func cutRunes(value string, n int) string {
	runes := []rune(value)
	if len(runes) <= n {
		return value
	}
	return string(runes[:n])
}
