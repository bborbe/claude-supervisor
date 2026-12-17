// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package managerreceipt

import (
	"context"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/bborbe/errors"
)

// Tiers and branches.
var (
	Steps      = []string{"needs-you", "sweep", "readings", "drive"}
	TopicSteps = []string{"needs-you", "readings", "sweep", "drive"}
	FleetSteps = []string{"re-arm", "digest"}
	AllSteps   = append(append([]string{}, Steps...), FleetSteps...)
	Tiers      = []string{"goal", "topic"}
	Branches   = []string{"", "fleet"}
)

// stepsFor returns the steps a round of branch/tier owes.
func stepsFor(branch, tier string) []string {
	if branch == "fleet" {
		return FleetSteps
	}
	if tier == "topic" {
		return TopicSteps
	}
	return Steps
}

// contains reports whether values holds want.
func contains(values []string, want string) bool {
	for _, value := range values {
		if value == want {
			return true
		}
	}
	return false
}

// baseSlug matches the base transform used by manager-liveness and the sweep gate.
var baseSlugPattern = regexp.MustCompile(`[^a-z0-9]+`)

// baseSlug reduces a subject name to a filename-safe token.
func baseSlug(subject string) string {
	return strings.Trim(baseSlugPattern.ReplaceAllString(strings.ToLower(subject), "-"), "-")
}

// slug returns the state slug, carrying the branch exactly as manager-liveness does.
func slug(ctx context.Context, subject, branch string) (string, error) {
	if !contains(Branches, branch) {
		return "", errors.Errorf(ctx, "branch must be one of (%s), got %s",
			pyReprList(Branches), pyRepr(branch))
	}
	base := baseSlug(subject)
	if branch != "" {
		return branch + "--" + base, nil
	}
	return base, nil
}

// pyReprList renders a string list the way Python's tuple repr does.
func pyReprList(values []string) string {
	parts := make([]string, 0, len(values))
	for _, value := range values {
		parts = append(parts, pyRepr(value))
	}
	if len(parts) == 1 {
		return parts[0] + ","
	}
	return strings.Join(parts, ", ")
}

// path is the receipt file for slug s.
func (r *Runner) path(s string) string {
	return filepath.Join(r.cfg.StateDir, s+".json")
}

// debtPath is the debt file for slug s.
func (r *Runner) debtPath(s string) string {
	return filepath.Join(r.cfg.StateDir, s+".debt")
}

// abandonedPath is the abandonment record for slug s.
func (r *Runner) abandonedPath(s string) string {
	return filepath.Join(r.cfg.StateDir, s+".abandoned")
}

// gatedPath is the gate record for slug s.
func (r *Runner) gatedPath(s string) string {
	return filepath.Join(r.cfg.StateDir, s+".gated")
}

// durationsPath is the duration ring for slug s.
func (r *Runner) durationsPath(s string) string {
	return filepath.Join(r.cfg.StateDir, s+".durations")
}

// firstExisting returns primary when it exists, else legacy when it exists,
// else primary — so a missing pre-move store still yields primary's own
// IsNotExist error rather than a silent fallback.
func firstExisting(primary, legacy string) string {
	if legacy == "" || legacy == primary {
		return primary
	}
	if _, err := os.Stat(primary); err == nil {
		return primary
	}
	if _, err := os.Stat(legacy); err == nil {
		return legacy
	}
	return primary
}

// legacyFile joins a file name onto a legacy dir, or returns "" when the dir
// is unset.
func legacyFile(dir, name string) string {
	if dir == "" {
		return ""
	}
	return filepath.Join(dir, name)
}

// writeAtomic writes into the receipt state dir.
func (r *Runner) writeAtomic(p, text string) error {
	if err := os.MkdirAll(r.cfg.StateDir, 0o700); err != nil {
		return err
	}
	return r.writeAtomicAt(p, text)
}

// writeAtomicAt atomically writes to an arbitrary path.
func (r *Runner) writeAtomicAt(p, text string) error {
	if directory := filepath.Dir(p); directory != "" && directory != "." {
		if err := os.MkdirAll(directory, 0o700); err != nil {
			return err
		}
	}
	temporary := p + ".tmp"
	if err := os.WriteFile(temporary, []byte(text), 0o600); err != nil {
		return err
	}
	if err := os.Rename(temporary, p); err != nil {
		return err
	}
	stamp := r.now()
	_ = os.Chtimes(p, stamp, stamp)
	return nil
}

// readReceipt returns the receipt object for slug s, or an empty object.
func (r *Runner) readReceipt(s string) map[string]any {
	body, err := os.ReadFile(firstExisting(r.path(s), legacyFile(r.cfg.LegacyStateDir, s+".json")))
	if err != nil {
		return map[string]any{}
	}
	decoded, err := decodeJSON(string(body))
	if err != nil {
		return map[string]any{}
	}
	object := asMap(decoded)
	if object == nil {
		return map[string]any{}
	}
	return object
}

// writeReceipt writes the receipt object for slug s.
func (r *Runner) writeReceipt(s string, d map[string]any) error {
	body, err := marshalReceipt(d)
	if err != nil {
		return err
	}
	return r.writeAtomic(r.path(s), string(body)+"\n")
}

// roundStarted returns the round's start as a float, or nil when the receipt
// carries no usable one.
func roundStarted(d map[string]any) *float64 {
	value, ok := asFloat(d["round_started_at"])
	if !ok {
		return nil
	}
	return &value
}

// handbackStem is the round's id, exactly as the receipt records it.
func handbackStem(started *float64) string {
	if started == nil {
		return ""
	}
	return fmt.Sprintf("%.6f", *started)
}

// handbackPath is the round's hand-back file.
func (r *Runner) handbackPath(started *float64) string {
	stem := handbackStem(started)
	if stem == "" {
		return ""
	}
	return filepath.Join(r.cfg.HandbackDir, stem+".round")
}

// legPayloadPath is the epoch-stem form a round's payloads may carry.
func (r *Runner) legPayloadPath(started *float64, leg string) string {
	stem := handbackStem(started)
	if stem == "" {
		return ""
	}
	return filepath.Join(r.cfg.HandbackDir, stem+"."+leg)
}

// handbackPresent reports whether the round's delegate has handed back.
func (r *Runner) handbackPresent(started *float64) bool {
	p := r.handbackReadPath(started)
	if p == "" {
		return false
	}
	_, err := os.Stat(p)
	return err == nil
}

// handbackReadPath resolves the hand-back file for reading, falling back to
// the pre-move hand-back dir when the moved file does not exist.
func (r *Runner) handbackReadPath(started *float64) string {
	stem := handbackStem(started)
	if stem == "" {
		return ""
	}
	return firstExisting(
		filepath.Join(r.cfg.HandbackDir, stem+".round"),
		legacyFile(r.cfg.LegacyHandbackDir, stem+".round"),
	)
}

// legPayloadReadPath resolves the epoch-stem payload for reading, with the
// pre-move hand-back dir as fallback.
func (r *Runner) legPayloadReadPath(started *float64, leg string) string {
	stem := handbackStem(started)
	if stem == "" {
		return ""
	}
	return firstExisting(
		filepath.Join(r.cfg.HandbackDir, stem+"."+leg),
		legacyFile(r.cfg.LegacyHandbackDir, stem+"."+leg),
	)
}

// roundEndFromHandback reads the round's end as persisted in its own hand-back.
func (r *Runner) roundEndFromHandback(started *float64) *float64 {
	p := r.handbackReadPath(started)
	if p == "" {
		return nil
	}
	body, err := os.ReadFile(p)
	if err != nil {
		return nil
	}
	for _, line := range splitLines(string(body)) {
		if strings.HasPrefix(line, "ended_at=") {
			_, rest, _ := strings.Cut(line, "=")
			value, parseErr := strconv.ParseFloat(strings.TrimSpace(rest), 64)
			if parseErr != nil {
				return nil
			}
			return &value
		}
	}
	return nil
}

// mtime returns a file's mtime as epoch seconds.
func mtime(path string) (float64, bool) {
	info, err := os.Stat(path)
	if err != nil {
		return 0, false
	}
	return float64(info.ModTime().UnixNano()) / 1e9, true
}

// readDebt returns the open steps, or an empty list when there is no debt file.
// Only a missing file means no debt; every other error propagates.
func (r *Runner) readDebt(ctx context.Context, s string) ([]string, error) {
	body, err := os.ReadFile(firstExisting(r.debtPath(s), legacyFile(r.cfg.LegacyStateDir, s+".debt")))
	if err != nil {
		if os.IsNotExist(err) {
			return []string{}, nil
		}
		return nil, errors.Wrapf(ctx, err, "read debt %s", r.debtPath(s))
	}
	steps := []string{}
	for _, line := range splitLines(string(body)) {
		if trimmed := stripSpace(line); trimmed != "" {
			steps = append(steps, trimmed)
		}
	}
	return steps, nil
}

// writeDebt replaces the debt with steps; an empty set removes the file.
func (r *Runner) writeDebt(ctx context.Context, s string, steps []string) error {
	unique := []string{}
	seen := map[string]bool{}
	for _, step := range steps {
		if !seen[step] {
			seen[step] = true
			unique = append(unique, step)
		}
	}
	if len(unique) == 0 {
		_ = os.Remove(r.debtPath(s))
		if legacy := legacyFile(r.cfg.LegacyStateDir, s+".debt"); legacy != "" {
			_ = os.Remove(legacy)
		}
		return nil
	}
	return r.writeAtomic(r.debtPath(s), strings.Join(unique, "\n")+"\n")
}

// readAbandoned returns `[(epoch, step), …]`.
func (r *Runner) readAbandoned(s string) [][2]any {
	return r.readEpochSteps(r.abandonedPath(s), legacyFile(r.cfg.LegacyStateDir, s+".abandoned"))
}

// readGated returns `[(epoch, step), …]`.
func (r *Runner) readGated(s string) [][2]any {
	return r.readEpochSteps(r.gatedPath(s), legacyFile(r.cfg.LegacyStateDir, s+".gated"))
}

// readEpochSteps parses an epoch-step store with the tamper guards.
func (r *Runner) readEpochSteps(primary, legacy string) [][2]any {
	body, err := os.ReadFile(firstExisting(primary, legacy))
	if err != nil {
		return nil
	}
	out := [][2]any{}
	for _, line := range splitLines(string(body)) {
		parts := strings.Fields(line)
		if len(parts) != 2 {
			continue
		}
		ts, parseErr := strconv.ParseFloat(parts[0], 64)
		if parseErr != nil || math.IsInf(ts, 0) || math.IsNaN(ts) {
			continue
		}
		out = append(out, [2]any{ts, parts[1]})
	}
	return out
}

// readDurations returns `[(round_end_epoch, seconds), …]`, oldest first.
func (r *Runner) readDurations(s string) [][2]int {
	body, err := os.ReadFile(firstExisting(r.durationsPath(s), legacyFile(r.cfg.LegacyStateDir, s+".durations")))
	if err != nil {
		return nil
	}
	out := [][2]int{}
	for _, line := range splitLines(string(body)) {
		parts := strings.Fields(line)
		if len(parts) != 2 {
			continue
		}
		first, err1 := strconv.ParseFloat(parts[0], 64)
		second, err2 := strconv.ParseFloat(parts[1], 64)
		if err1 != nil || err2 != nil || math.IsInf(first, 0) || math.IsNaN(first) ||
			math.IsInf(second, 0) || math.IsNaN(second) {
			continue
		}
		out = append(out, [2]int{int(first), int(second)})
	}
	return out
}

// dedupedRounds returns `[(derived_start, seconds), …]`, one entry per round.
func (r *Runner) dedupedRounds(s string) [][2]int {
	rounds := [][2]int{}
	for _, entry := range r.readDurations(s) {
		start := entry[0] - entry[1]
		duplicate := false
		for _, other := range rounds {
			if absInt(start-other[0]) <= 1 {
				duplicate = true
				break
			}
		}
		if duplicate {
			continue
		}
		rounds = append(rounds, [2]int{start, entry[1]})
	}
	return rounds
}

// absInt returns the absolute value of an int.
func absInt(value int) int {
	if value < 0 {
		return -value
	}
	return value
}

// livenessPath is a liveness record path.
func (r *Runner) livenessPath(name, ext string) string {
	return filepath.Join(r.cfg.LivenessStateDir, name+"."+ext)
}

// livenessResolve returns the prefixed record, else its pre-split twin, else the
// prefixed path.
func (r *Runner) livenessResolve(name, ext string) string {
	prefixed := r.livenessPath(name, ext)
	if _, err := os.Stat(prefixed); err == nil {
		return prefixed
	}
	if _, base, found := strings.Cut(name, "--"); found {
		legacy := r.livenessPath(base, ext)
		if _, err := os.Stat(legacy); err == nil {
			return legacy
		}
	}
	legacyPrefixed := legacyFile(r.cfg.LegacyLivenessStateDir, name+"."+ext)
	if legacyPrefixed != "" {
		if _, err := os.Stat(legacyPrefixed); err == nil {
			return legacyPrefixed
		}
	}
	if _, base, found := strings.Cut(name, "--"); found {
		legacyBase := legacyFile(r.cfg.LegacyLivenessStateDir, base+"."+ext)
		if legacyBase != "" {
			if _, err := os.Stat(legacyBase); err == nil {
				return legacyBase
			}
		}
	}
	return prefixed
}

// livenessBranches are the liveness tiers in probe order.
var livenessBranches = []string{"goal", "topic", "fleet", "task"}

// livenessExists reports whether a liveness record exists under either the
// moved or the legacy liveness state dir, without resolving across the
// pre-split base twin (that twin is for the named record, not a branch probe).
func (r *Runner) livenessExists(name, ext string) bool {
	if _, err := os.Stat(r.livenessPath(name, ext)); err == nil {
		return true
	}
	if legacy := legacyFile(r.cfg.LegacyLivenessStateDir, name+"."+ext); legacy != "" {
		if _, err := os.Stat(legacy); err == nil {
			return true
		}
	}
	return false
}

// livenessSlug maps a receipt slug to the liveness record's name.
func (r *Runner) livenessSlug(s string) string {
	for _, branch := range livenessBranches {
		if strings.HasPrefix(s, branch+"--") {
			return s
		}
	}
	for _, branch := range livenessBranches {
		name := branch + "--" + s
		if r.livenessExists(name, "cadence") || r.livenessExists(name, "arms") {
			return name
		}
	}
	if r.livenessExists(s, "cadence") || r.livenessExists(s, "arms") {
		return s
	}
	return s
}

// livenessJSON runs `claude-wrapper manager-liveness --json` as an object, or nil.
func (r *Runner) livenessJSON(ctx context.Context, args []string, stateDir string) map[string]any {
	overrides := map[string]string{}
	if stateDir != "" {
		overrides["MANAGER_LIVENESS_STATE_DIR"] = stateDir
	}
	full := append([]string{"manager-liveness", "--json"}, args...)
	stdout, _, code, ran := r.runWrapper(ctx, full, "", 20*time.Second, overrides)
	if !ran || code != 0 || strings.TrimSpace(stdout) == "" {
		return nil
	}
	decoded, err := decodeJSON(stdout)
	if err != nil {
		return nil
	}
	return asMap(decoded)
}

// rearmSeconds returns the interval the manager will re-arm for.
func (r *Runner) rearmSeconds(s string) int {
	live := r.livenessSlug(s)
	body, err := os.ReadFile(r.livenessResolve(live, "cadence"))
	if err != nil {
		return 900
	}
	value, parseErr := strconv.Atoi(strings.TrimSpace(string(body)))
	if parseErr != nil {
		return 900
	}
	return value
}

// tailEpochsBeside reads a `<slug>.tail` store beside a `<slug>.arms` ring.
func tailEpochsBeside(artifact string) map[string]bool {
	out := map[string]bool{}
	if !strings.HasSuffix(artifact, ".arms") {
		return out
	}
	body, err := os.ReadFile(strings.TrimSuffix(artifact, ".arms") + ".tail")
	if err != nil {
		return out
	}
	for _, line := range splitLines(string(body)) {
		if trimmed := stripSpace(line); trimmed != "" {
			out[trimmed] = true
		}
	}
	return out
}

// transcriptFiles returns the parent transcript plus each subagent file.
func (r *Runner) transcriptFiles(session string) []string {
	entries, err := os.ReadDir(r.cfg.ProjectsRoot)
	if err != nil {
		return nil
	}
	names := make([]string, 0, len(entries))
	for _, entry := range entries {
		if strings.HasPrefix(entry.Name(), ".") {
			continue
		}
		names = append(names, entry.Name())
	}
	sort.Strings(names)
	out := []string{}
	for _, name := range names {
		project := filepath.Join(r.cfg.ProjectsRoot, name)
		parent := filepath.Join(project, session+".jsonl")
		if info, err := os.Stat(parent); err == nil && !info.IsDir() {
			out = append(out, parent)
		}
		sub := filepath.Join(project, session, "subagents")
		if info, err := os.Stat(sub); err == nil && info.IsDir() {
			subEntries, err := os.ReadDir(sub)
			if err != nil {
				continue
			}
			subNames := []string{}
			for _, entry := range subEntries {
				if strings.HasPrefix(entry.Name(), ".") {
					continue
				}
				if strings.HasSuffix(entry.Name(), ".jsonl") {
					subNames = append(subNames, entry.Name())
				}
			}
			sort.Strings(subNames)
			for _, subName := range subNames {
				out = append(out, filepath.Join(sub, subName))
			}
		}
	}
	return out
}

// payloadFile returns the sweep payload path for the tier.
func (r *Runner) payloadFile(subject, tier string) string {
	if tier == "topic" {
		return filepath.Join(r.cfg.StateDir, baseSlug(subject)+".sweep")
	}
	return filepath.Join(r.cfg.PredispatchDir, baseSlug(subject)+".table")
}

// payloadReadFile resolves the sweep payload for reading, with the pre-move
// store as fallback.
func (r *Runner) payloadReadFile(subject, tier string) string {
	if tier == "topic" {
		return firstExisting(
			filepath.Join(r.cfg.StateDir, baseSlug(subject)+".sweep"),
			legacyFile(r.cfg.LegacyStateDir, baseSlug(subject)+".sweep"),
		)
	}
	return firstExisting(
		filepath.Join(r.cfg.PredispatchDir, baseSlug(subject)+".table"),
		legacyFile(r.cfg.LegacyPredispatchDir, baseSlug(subject)+".table"),
	)
}

// prevFile returns the snapshot the counter diffs against.
func (r *Runner) prevFile(subject, tier string) string {
	return r.payloadFile(subject, tier) + ".prev"
}

// prevReadFile resolves the snapshot for reading, with the pre-move store as
// fallback.
func (r *Runner) prevReadFile(subject, tier string) string {
	legacy := legacyFile(r.cfg.LegacyPredispatchDir, baseSlug(subject)+".table.prev")
	if tier == "topic" {
		legacy = legacyFile(r.cfg.LegacyStateDir, baseSlug(subject)+".sweep.prev")
	}
	return firstExisting(r.prevFile(subject, tier), legacy)
}

// trackedPath returns the tracked set path the predispatch gate writes.
func (r *Runner) trackedPath(subject string) string {
	return filepath.Join(r.cfg.PredispatchDir, baseSlug(subject)+".tracked.txt")
}

// trackedReadPath resolves the tracked set for reading, with the pre-move
// store as fallback.
func (r *Runner) trackedReadPath(subject string) string {
	return firstExisting(
		r.trackedPath(subject),
		legacyFile(r.cfg.LegacyPredispatchDir, baseSlug(subject)+".tracked.txt"),
	)
}
