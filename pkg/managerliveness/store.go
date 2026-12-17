// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package managerliveness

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

var nonSlug = regexp.MustCompile(`[^a-z0-9]+`)

// baseSlug is `base_slug`: the same transform `sweep-gate.py` and `stop-probe.py`
// use, so the files sit side by side. (`pkg.baseSlug` is the same one-liner but
// unexported in a package this one must not import.)
func baseSlug(subject string) string {
	return strings.Trim(nonSlug.ReplaceAllString(strings.ToLower(subject), "-"), "-")
}

// slug is the state slug, carrying the BRANCH.
func slug(subject, branch string) string { return branch + "--" + baseSlug(subject) }

func (r *Runner) path(name, ext string) string {
	return filepath.Join(r.Config.StateDir, name+"."+ext)
}

// StanddownMarkerPath is where this subject's legacy deliberate-end marker lives.
// The stop path no longer writes it — it is read as a fallback and removed by
// `--clear` / `--clear-standdown`.
func StanddownMarkerPath(stateDir, subject, branch string) string {
	return filepath.Join(stateDir, slug(subject, branch)+".stopped")
}

// ResetEpochPath is where the stop path records the `.reset` epoch the next arm
// consumes to start a fresh cadence sample.
//
// Exported so a caller that only REPORTS the path — `claude-wrapper
// task-standdown --dry-run` — derives it the same way the write does. A second
// copy of the slug rule is how a dry-run starts naming a file the real write
// never touches, which would make the dry-run evidence worth nothing.
func ResetEpochPath(stateDir, subject, branch string) string {
	return filepath.Join(stateDir, slug(subject, branch)+".reset")
}

// SubjectStopped reports whether this subject's stand-down marker is present —
// the `stopped` field `--json` emits, and the one read the subject tier of the
// open queue makes. The branch-prefixed marker wins; the pre-split twin is
// honoured so a stand-down written before the split still stands.
func SubjectStopped(stateDir, subject, branch string) bool {
	if exists(filepath.Join(stateDir, slug(subject, branch)+".stopped")) {
		return true
	}
	return exists(filepath.Join(stateDir, baseSlug(subject)+".stopped"))
}

// legacyBase is the unprefixed base of a branch-prefixed slug, or "" with none.
func legacyBase(s string) string {
	if _, base, ok := strings.Cut(s, "--"); ok {
		return base
	}
	return ""
}

func exists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

// resolve is `resolve()`: the prefixed record, else its pre-split twin, else the
// prefixed path (so a read can tell "no record" from "unreadable").
func (r *Runner) resolve(s, ext string) (string, bool) {
	prefixed := r.path(s, ext)
	if exists(prefixed) {
		return prefixed, false
	}
	if base := legacyBase(s); base != "" {
		legacy := r.path(base, ext)
		if exists(legacy) {
			return legacy, true
		}
	}
	return prefixed, false
}

// writeAtomic writes through a fixed `<path>.tmp` and a rename.
func (r *Runner) writeAtomic(ctx context.Context, path, text string) error {
	if err := os.MkdirAll(r.Config.StateDir, 0o755); err != nil {
		return errors.Wrapf(ctx, err, "create %s failed", r.Config.StateDir)
	}
	temp := path + ".tmp"
	if err := os.WriteFile(temp, []byte(text), 0o644); err != nil {
		return errors.Wrapf(ctx, err, "write %s failed", temp)
	}
	if err := os.Rename(temp, path); err != nil {
		return errors.Wrapf(ctx, err, "rename %s failed", temp)
	}
	return nil
}

func mtime(path string) (float64, bool) {
	info, err := os.Stat(path)
	if err != nil {
		return 0, false
	}
	modified := info.ModTime()
	return float64(modified.Unix()) + float64(modified.Nanosecond())*1e-9, true
}

// ---- the arm ring ----

type armLine struct {
	epoch    float64
	interval *int
	tail     bool
}

// parseArmLines reads the three on-disk ring formats: the original single
// column, `<epoch> <interval>`, and the legacy `<epoch> <interval> tail`. A line
// with no interval reads as nil rather than a guess.
func parseArmLines(text string) []armLine {
	var out []armLine
	for _, line := range strings.Split(text, "\n") {
		parts := strings.Fields(line)
		if len(parts) == 0 {
			continue
		}
		epoch, err := strconv.ParseFloat(parts[0], 64)
		if err != nil {
			continue
		}
		var interval *int
		if len(parts) > 1 {
			if value, perr := strconv.ParseFloat(parts[1], 64); perr == nil &&
				!math.IsNaN(value) && !math.IsInf(value, 0) {
				truncated := int(value)
				interval = &truncated
			}
		}
		out = append(out, armLine{epoch: epoch, interval: interval, tail: len(parts) > 2 && parts[2] == "tail"})
	}
	return out
}

func (r *Runner) readTailEpochs(s string) map[string]bool {
	raw, err := os.ReadFile(r.path(s, "tail"))
	if err != nil {
		return map[string]bool{}
	}
	out := map[string]bool{}
	for _, line := range strings.Split(string(raw), "\n") {
		if trimmed := strings.TrimSpace(line); trimmed != "" {
			out[trimmed] = true
		}
	}
	return out
}

// writeTailEpochs rewrites the store; an empty set removes the file.
func (r *Runner) writeTailEpochs(ctx context.Context, s string, epochs map[string]bool) error {
	target := r.path(s, "tail")
	if len(epochs) == 0 {
		_ = os.Remove(target)
		return nil
	}
	keys := make([]string, 0, len(epochs))
	for key := range epochs {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	var text strings.Builder
	for _, key := range keys {
		text.WriteString(key + "\n")
	}
	return r.writeAtomic(ctx, target, text.String())
}

// readArmPairs is the ring with each beat's tail marker taken from its own
// store, with a legacy third column still honoured.
func (r *Runner) readArmPairs(s string) []armLine {
	target, _ := r.resolve(s, "arms")
	raw, err := os.ReadFile(target)
	if err != nil {
		return nil
	}
	stored := r.readTailEpochs(s)
	lines := parseArmLines(string(raw))
	for index := range lines {
		lines[index].tail = lines[index].tail || stored[fmt.Sprintf("%.0f", lines[index].epoch)]
	}
	return lines
}

func (r *Runner) declaredInterval(s string) (int, bool) {
	target, _ := r.resolve(s, "cadence")
	raw, err := os.ReadFile(target)
	if err != nil {
		return 0, false
	}
	value, ok := pyInt(string(raw))
	return value, ok
}

// pyInt is `int(text.strip())` for the shapes a cadence file holds.
func pyInt(text string) (int, bool) {
	trimmed := strings.TrimSpace(text)
	cleaned := strings.ReplaceAll(trimmed, "_", "")
	if cleaned != trimmed && (strings.HasPrefix(trimmed, "_") || strings.HasSuffix(trimmed, "_") ||
		strings.Contains(trimmed, "__")) {
		return 0, false
	}
	value, err := strconv.ParseInt(cleaned, 10, 64)
	if err != nil {
		return 0, false
	}
	return int(value), true
}

// ---- the high-water mark ----

// readHighWater is the persisted mark, or 0 when unusable. There is deliberately
// NO expiry timer: decay is the `2 x median` cap applied on every read.
func (r *Runner) readHighWater(s string) float64 {
	raw, err := os.ReadFile(r.path(s, "hwm"))
	if err != nil {
		return 0
	}
	value, err := strconv.ParseFloat(strings.TrimSpace(string(raw)), 64)
	if err != nil || math.IsNaN(value) || math.IsInf(value, 0) || value <= 0 {
		return 0
	}
	return value
}

// writeHighWater persists a mark beside the arm ring. A failure is swallowed
// deliberately: an unwritable state dir must degrade, never break a read.
func (r *Runner) writeHighWater(ctx context.Context, s string, seconds float64) {
	_ = r.writeAtomic(ctx, r.path(s, "hwm"), fmt.Sprintf("%d\n", int64(seconds)))
}

// ---- the two ledgers ----

// pendingEntry is one lapse owed a report. The key set it writes mirrors the
// Python dict exactly: a freshly detected entry carries five keys, a normalised
// (re-read) one all eight, so a rewrite is byte-identical.
type pendingEntry struct {
	DetectedAt float64
	Detail     string
	Attempts   int
	LastError  any
	Emits      int
	Kind       any
	Pid        any
	RowTS      any
	// Normalized: the entry came through read_pending, so kind/pid/row_ts are
	// written even when null.
	Normalized bool
	// KindSet: a fresh entry that carries `kind` (a stand-down episode).
	KindSet bool
}

func (e *pendingEntry) isStopped() bool {
	kind, ok := e.Kind.(string)
	return ok && kind == "stopped"
}

func (e *pendingEntry) encode() string {
	parts := []string{
		`"detected_at": ` + pyFloat(e.DetectedAt),
		`"detail": ` + pyJSONString(e.Detail),
		`"attempts": ` + strconv.Itoa(e.Attempts),
		`"last_error": ` + pyJSONValue(e.LastError),
		`"emits": ` + strconv.Itoa(e.Emits),
	}
	if e.Normalized || e.KindSet {
		parts = append(parts, `"kind": `+pyJSONValue(e.Kind))
	}
	if e.Normalized {
		parts = append(parts, `"pid": `+pyJSONValue(e.Pid), `"row_ts": `+pyJSONValue(e.RowTS))
	}
	return "{" + strings.Join(parts, ", ") + "}"
}

func sortedKeys[V any](m map[string]V) []string {
	keys := make([]string, 0, len(m))
	for key := range m {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	return keys
}

// readNotified is slug -> the epoch at which that lapse was reported. A legacy
// list loads at the file's own mtime, so the upgrade reports no subject twice.
func (r *Runner) readNotified() map[string]float64 {
	target := filepath.Join(r.Config.StateDir, notifiedFile)
	raw, err := os.ReadFile(target)
	if err != nil {
		return map[string]float64{}
	}
	var decoded any
	if err := decodeJSON(raw, &decoded); err != nil {
		return map[string]float64{}
	}
	switch typed := decoded.(type) {
	case map[string]any:
		out := make(map[string]float64, len(typed))
		for key, value := range typed {
			out[key] = toFloat(value)
		}
		return out
	case []any:
		legacy, _ := mtime(target)
		out := make(map[string]float64, len(typed))
		for _, key := range typed {
			out[fmt.Sprint(key)] = legacy
		}
		return out
	default:
		return map[string]float64{}
	}
}

// toFloat is `float(value)` with a 0.0 fallback.
func toFloat(value any) float64 {
	switch typed := value.(type) {
	case float64:
		return typed
	case int:
		return float64(typed)
	case bool:
		if typed {
			return 1
		}
		return 0
	case string:
		parsed, err := strconv.ParseFloat(strings.TrimSpace(typed), 64)
		if err != nil {
			return 0
		}
		return parsed
	case interface{ Float64() (float64, error) }:
		parsed, err := typed.Float64()
		if err != nil {
			return 0
		}
		return parsed
	default:
		return 0
	}
}

// toInt is `int(value or 0)` with a 0 fallback.
func toInt(value any) int {
	switch typed := value.(type) {
	case nil:
		return 0
	case bool:
		if typed {
			return 1
		}
		return 0
	case string:
		parsed, ok := pyInt(typed)
		if !ok {
			return 0
		}
		return parsed
	default:
		return int(toFloat(value))
	}
}

func (r *Runner) writeNotified(ctx context.Context, notified map[string]float64) error {
	parts := make([]string, 0, len(notified))
	for _, key := range sortedKeys(notified) {
		parts = append(parts, pyJSONString(key)+": "+pyFloat(notified[key]))
	}
	return r.writeAtomic(
		ctx, filepath.Join(r.Config.StateDir, notifiedFile), "{"+strings.Join(parts, ", ")+"}\n",
	)
}

// readPending is slug -> the lapse owed a report.
//
// ⚠️ `detected_at` is the CROSSING time, not a poll time, and `emits` counts how
// many times the crossing was PRINTED (not `attempts`, which counts failed
// DELIVERIES).
func (r *Runner) readPending() map[string]*pendingEntry {
	raw, err := os.ReadFile(filepath.Join(r.Config.StateDir, pendingFile))
	if err != nil {
		return map[string]*pendingEntry{}
	}
	var decoded map[string]any
	if err := decodeJSON(raw, &decoded); err != nil {
		return map[string]*pendingEntry{}
	}
	out := make(map[string]*pendingEntry, len(decoded))
	for key, value := range decoded {
		record, ok := value.(map[string]any)
		if !ok {
			continue
		}
		detail := ""
		if text, has := record["detail"]; has {
			detail = pyStr(text)
		}
		out[key] = &pendingEntry{
			DetectedAt: toFloat(record["detected_at"]),
			Detail:     detail,
			Attempts:   toInt(record["attempts"]),
			LastError:  record["last_error"],
			Emits:      toInt(record["emits"]),
			Kind:       record["kind"],
			Pid:        record["pid"],
			RowTS:      record["row_ts"],
			Normalized: true,
		}
	}
	return out
}

// pyStr is `str(value)` for a decoded JSON scalar.
func pyStr(value any) string {
	switch typed := value.(type) {
	case nil:
		return "None"
	case string:
		return typed
	case bool:
		if typed {
			return "True"
		}
		return "False"
	default:
		return fmt.Sprint(typed)
	}
}

func (r *Runner) writePending(ctx context.Context, pending map[string]*pendingEntry) error {
	parts := make([]string, 0, len(pending))
	for _, key := range sortedKeys(pending) {
		parts = append(parts, pyJSONString(key)+": "+pending[key].encode())
	}
	return r.writeAtomic(
		ctx, filepath.Join(r.Config.StateDir, pendingFile), "{"+strings.Join(parts, ", ")+"}\n",
	)
}

func clonePending(pending map[string]*pendingEntry) map[string]string {
	out := make(map[string]string, len(pending))
	for key, entry := range pending {
		out[key] = entry.encode()
	}
	return out
}

func samePending(pending map[string]*pendingEntry, before map[string]string) bool {
	if len(pending) != len(before) {
		return false
	}
	for key, entry := range pending {
		if previous, ok := before[key]; !ok || previous != entry.encode() {
			return false
		}
	}
	return true
}

func sameNotified(a, b map[string]float64) bool {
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

// iso renders an epoch as the UTC ISO-8601 second the ledger and sender speak.
func iso(epoch float64) string {
	return time.Unix(int64(math.Floor(epoch)), 0).UTC().Format("2006-01-02T15:04:05Z")
}
