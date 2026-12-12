// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

// Package driveledger is the fleet-drive ledger: which session was nudged,
// reaped, or found unverifiable, one entry per session keyed on session_id.
//
// Storage: `~/.claude/state/fleet-drive/ledger.json` — ONE file, written by this
// command and by nothing else (`SUPERVISOR_DRIVE_LEDGER` overrides the path,
// which is also what lets the tests exercise merge against a tmp file).
//
// Ported from `scripts/drive-ledger.py`. Arguments, stdout and exit codes are
// identical; `pkg/driveledger/testdata/parity.jsonl` is the fixture captured
// from the Python before it was deleted, and the test replays every case
// against it.
//
// ⚠️ TWO SHAPES, and the live file has carried both at once. The canonical shape
// is `{"round": "<ts>", "entries": [...]}`, one entry per session keyed on
// session_id. A LEGACY shape puts entries at the TOP LEVEL keyed by an 8-char
// sid, carrying a `sid` field equal to its own key, never `suppression`, and
// `open_boxes` on only SOME rows. Measured 2026-10-12 14:13: 16 flat sid keys —
// 3 of them also carrying `open_boxes` — AND 5 `entries` rows, 3 sids present in
// both, 18 distinct sessions. Normalisation therefore assumes no fixed field set
// on either side; `read` normalises all of it to the canonical shape and `merge`
// writes only the canonical shape.
//
// ⚠️ A corrupt ledger is REFUSED, not read as empty — the one place this file
// deliberately diverges from its sibling `asked-ledger`, which degrades to an
// empty ledger on an unreadable file. Here a false "empty" is the exact
// regression that lost 37 entries on 2026-09-23, so `read` exits 2 on a file it
// cannot parse and `merge` refuses to overwrite one. The `.bak` is the forensic
// copy for whoever has to look.
//
// Locking: an exclusive flock on a sidecar lock held across the read-modify-
// write, then a pid-suffixed tmp and a rename. A by-hand `/supervisor:fleet-drive`
// can overlap the loop's round, and two writers sharing one fixed tmp path is
// part of what made an earlier wipe silent — hence the pid suffix.
package driveledger

import (
	"context"
	"encoding/json"
	stderrors "errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"syscall"

	"github.com/bborbe/errors"
)

// Refused is the exit code for a ledger this command will not touch:
// unparseable on disk, or a round payload that is not usable. Distinct from 1 so
// a caller can tell "refused" from "crashed" — a refused round wrote nothing, a
// crashed one may not have.
const Refused = 2

// defaultLedger is where the live ledger lives when the env override is unset.
const defaultLedger = "~/.claude/state/fleet-drive/ledger.json"

// Reserved are the top-level keys that are not themselves session entries.
var Reserved = []string{"round", "entries"}

// Verdicts is the closed allowlist of entry verdicts.
//
// `closed` is the drive leg's idle-after-nudge outcome; `wrote-nothing` is the
// never-wrote outcome; `stuck` is the idle-with-no-wait outcome. Each is a
// verdict rather than a `nudge` value because each leaves the candidate set — a
// later round that finds the session gone reads a recorded outcome rather than
// an unexplained absence.
var Verdicts = []string{
	"revive", "blocked", "unverifiable", "finished", "closed",
	"wrote-nothing", "stuck", "asleep-until", "lapsed",
}

// QualifiedVerdicts are the verdicts that carry a `:<qualifier>` tail, e.g.
// `asleep-until:<instant>`. The split is confined to this set: an unconditional
// split would accept `revive:junk`, silently widening the allowlist to every
// string whose prefix is a known verdict.
var QualifiedVerdicts = []string{"asleep-until"}

// UnverifiableActions is what the 2-round rule did about a row, or "" when it
// has not acted. The marker is what makes the action fire ONCE per silence
// rather than on every round at or past the threshold.
var UnverifiableActions = []string{"", "nudge", "escalation"}

// UnverifiableObservations is the third outcome, kept in its OWN field on
// purpose: `drive-share` counts any non-empty `unverifiable_action` as an action
// taken, so a pane-less observation recorded there would inflate the
// detected-to-verified numerator.
var UnverifiableObservations = []string{"", "observation"}

// Nudges is the closed allowlist of nudge values.
var Nudges = []string{"drafted", "none"}

// LedgerPath resolves the ledger file: the `SUPERVISOR_DRIVE_LEDGER` override,
// else the default path with `~` expanded.
func LedgerPath() string {
	if override := os.Getenv("SUPERVISOR_DRIVE_LEDGER"); override != "" {
		return override
	}
	return expandHome(defaultLedger)
}

// expandHome resolves a leading `~/`.
func expandHome(path string) string {
	if !strings.HasPrefix(path, "~/") {
		return path
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return path
	}
	return filepath.Join(home, strings.TrimPrefix(path, "~/"))
}

// Run is the CLI entry point for `claude-wrapper drive-ledger <read|merge>`.
//
// It returns the process exit code: 0 on success, 2 on a refusal or a usage
// error. `merge` reads this round's entries from stdin.
func Run(argv []string, stdin io.Reader, out, errOut io.Writer) int {
	// The process boundary is the one legitimate home for a fresh context: every
	// helper below threads it rather than reaching for context.Background itself.
	ctx := context.Background()
	if len(argv) < 1 {
		fmt.Fprintln(errOut, "usage: drive-ledger {read,merge}")
		return Refused
	}
	switch argv[0] {
	case "read":
		if len(argv) > 1 {
			fmt.Fprintf(errOut, "drive-ledger: unrecognized arguments: %s\n",
				strings.Join(argv[1:], " "))
			return Refused
		}
		return cmdRead(ctx, out, errOut)
	case "merge":
		if len(argv) > 1 {
			fmt.Fprintf(errOut, "drive-ledger: unrecognized arguments: %s\n",
				strings.Join(argv[1:], " "))
			return Refused
		}
		return cmdMerge(ctx, stdin, out, errOut)
	default:
		fmt.Fprintf(errOut, "drive-ledger: invalid choice: %q (choose from 'read', 'merge')\n", argv[0])
		return Refused
	}
}

// cmdRead prints the ledger normalised to one canonical shape.
func cmdRead(ctx context.Context, out, errOut io.Writer) int {
	path := LedgerPath()
	data, err := load(ctx, path)
	if err != nil {
		return refuse(errOut, "%s exists but cannot be parsed (%s) -- refusing to read it "+
			"as an empty ledger; an empty read is the regression this guard exists for",
			path, err)
	}
	_, err = out.Write(encodeLedger(map[string]any{
		"round":   data["round"],
		"entries": ordered(collect(data)),
	}))
	if err != nil {
		return refuse(errOut, "write output: %s", err)
	}
	return 0
}

// cmdMerge merges this round's entries from stdin. The command owns the merge,
// never the caller: the caller supplies only what THIS round saw, and every
// prior entry it does not name is kept verbatim — so a round can never shrink
// the file by omission.
func cmdMerge(ctx context.Context, stdin io.Reader, out, errOut io.Writer) int {
	path := LedgerPath()
	raw, err := io.ReadAll(stdin)
	if err != nil {
		return refuse(errOut, "round payload is not JSON: %s", err)
	}
	var payload any
	if err := decodeJSON(raw, &payload); err != nil {
		return refuse(errOut, "round payload is not JSON: %s", err)
	}
	object, ok := payload.(map[string]any)
	if !ok {
		return refuse(errOut, "round payload is %s, not an object", pyTypeName(payload))
	}

	fresh, reason := incoming(object)
	if reason != "" {
		return refuse(errOut, "%s -- nothing written", reason)
	}

	lock, err := acquire(ctx, path+".lock")
	if err != nil {
		return refuse(errOut, "lock %s: %s", path+".lock", err)
	}
	defer lock.release()

	data, err := load(ctx, path)
	if err != nil {
		return refuse(errOut, "%s exists but cannot be parsed (%s) -- refusing to overwrite "+
			"it; the .bak is the forensic copy", path, err)
	}
	merged := collect(data)
	for sid, entry := range fresh {
		merged[sid] = entry
	}
	hadBak := snapshot(path)
	if err := writeLedger(ctx, path, map[string]any{
		"round":   object["round"],
		"entries": ordered(merged),
	}); err != nil {
		return refuse(errOut, "write %s: %s", path, err)
	}

	round := "—"
	if text, ok := object["round"].(string); ok && text != "" {
		round = text
	}
	bak := "no"
	if hadBak {
		bak = "yes"
	}
	fmt.Fprintf(out, "ledger written: %d entries · %s · bak: %s\n", len(merged), round, bak)
	return 0
}

// canonical renders one entry in the canonical shape, every field present.
//
// `open_boxes` is deliberately NOT defaulted to 0. A legacy row never carried the
// field, and 0 means "verified finished" while null means "never counted" — the
// suppression rule compares this value across rounds, so conflating them would
// let a legacy row read as a verified-finished one.
//
// `task_file` defaults to "" for the same reason `name` does: an entry written
// before the field existed must still read as a complete entry, and "" is the
// honest value — it says "no path recorded".
func canonical(sid string, raw any) map[string]any {
	row, ok := raw.(map[string]any)
	if !ok {
		row = map[string]any{}
	}
	return map[string]any{
		"session_id":               sid,
		"name":                     orString(row["name"]),
		"verdict":                  orStringDefault(row["verdict"], "unverifiable"),
		"open_boxes":               row["open_boxes"],
		"probe":                    orString(row["probe"]),
		"nudge":                    orStringDefault(row["nudge"], "none"),
		"suppression":              orStringDefault(row["suppression"], "none"),
		"task_file":                orString(row["task_file"]),
		"reprobe_verdict":          orString(row["reprobe_verdict"]),
		"reprobe_probe":            orString(row["reprobe_probe"]),
		"unverifiable_streak":      streakOf(row["unverifiable_streak"]),
		"unverifiable_round":       orString(row["unverifiable_round"]),
		"unverifiable_action":      orString(row["unverifiable_action"]),
		"unverifiable_observation": orString(row["unverifiable_observation"]),
		// Kept as the caller wrote it — an epoch int, or "" when the probe did not
		// run. Coercing it here would turn "no reading" into a number the next
		// round compares.
		"transcript_mtime": rawOr(row, "transcript_mtime", ""),
	}
}

// streakOf is the consecutive-unverifiable count, as a non-negative int.
//
// A bool is an int in Python, so a hand-edited `true` would otherwise read as 1
// — a plausible-looking count nobody computed. Anything unparseable is 0, and
// the asymmetry is deliberate: the count becomes actionable at >= 2, so a
// corrupt value read as 0 stays silent, while a corrupt value read as 2 makes a
// row actionable on no evidence.
func streakOf(value any) int {
	switch typed := value.(type) {
	case json.Number:
		parsed, err := strconv.Atoi(typed.String())
		if err != nil || parsed < 0 {
			return 0
		}
		return parsed
	case int:
		if typed < 0 {
			return 0
		}
		return typed
	default:
		return 0
	}
}

// collect returns every session in the ledger, normalised, keyed on session id.
//
// Precedence: a canonical `entries` row WINS over a legacy flat row for the same
// sid. The flat row is the older write; the `entries` list is the shape the doc
// prescribes, so it is applied second.
func collect(data map[string]any) map[string]map[string]any {
	out := make(map[string]map[string]any, len(data))
	if data == nil {
		return out
	}
	for key, raw := range data {
		if containsString(Reserved, key) {
			continue
		}
		out[key] = canonical(key, raw)
	}
	if rows, ok := data["entries"].([]any); ok {
		for _, raw := range rows {
			row, ok := raw.(map[string]any)
			if !ok {
				continue
			}
			sid := sidOf(row)
			if sid == "" {
				continue
			}
			out[sid] = canonical(sid, row)
		}
	}
	return out
}

// ordered is a stable order, so a merge that changes nothing still writes
// identical bytes.
func ordered(entries map[string]map[string]any) []map[string]any {
	sids := make([]string, 0, len(entries))
	for sid := range entries {
		sids = append(sids, sid)
	}
	sort.Strings(sids)
	out := make([]map[string]any, 0, len(sids))
	for _, sid := range sids {
		out = append(out, entries[sid])
	}
	return out
}

// load returns the ledger. A file that exists and cannot be read returns an
// error; an absent file returns (nil, nil). The two must never be conflated —
// that conflation is the 2026-09-23 regression.
func load(ctx context.Context, path string) (map[string]any, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		if stderrors.Is(err, os.ErrNotExist) {
			return nil, nil
		}
		return nil, errors.Wrapf(ctx, err, "read ledger %s", path)
	}
	var data any
	if err := decodeJSON(raw, &data); err != nil {
		return nil, errors.Wrapf(ctx, err, "parse ledger %s", path)
	}
	object, ok := data.(map[string]any)
	if !ok {
		return nil, errors.Errorf(ctx, "ledger %s: top level is %s, not an object", path, pyTypeName(data))
	}
	return object, nil
}

// writeLedger persists the ledger atomically: makedirs, a pid-suffixed tmp in
// the same directory, then rename, so no reader ever sees a partial write. The
// tmp is unlinked on any failure.
func writeLedger(ctx context.Context, path string, data map[string]any) error {
	if parent := filepath.Dir(path); parent != "" {
		if err := os.MkdirAll(parent, 0o700); err != nil {
			return errors.Wrapf(ctx, err, "create %s", parent)
		}
	}
	tmp := path + ".tmp." + strconv.Itoa(os.Getpid())
	if err := os.WriteFile(tmp, encodeLedger(data), 0o600); err != nil {
		return errors.Wrapf(ctx, err, "write %s", tmp)
	}
	if err := os.Rename(tmp, path); err != nil {
		_ = os.Remove(tmp)
		return errors.Wrapf(ctx, err, "rename %s", path)
	}
	return nil
}

// snapshot copies the PRE-merge file aside and reports whether there was one.
// Byte copy, not a re-serialisation: the `.bak` has to be the file as it stood,
// so it can be restored verbatim.
func snapshot(path string) bool {
	raw, err := os.ReadFile(path)
	if err != nil {
		return false
	}
	//nolint:gosec // the path is the ledger the operator configured (env or the
	// documented default); a `..` in it is a deliberate choice, not untrusted input.
	return os.WriteFile(path+".bak", raw, 0o600) == nil
}

// incoming validates the whole round payload and returns its entries by sid, or
// the reason it is unusable.
func incoming(payload map[string]any) (map[string]map[string]any, string) {
	rows, ok := payload["entries"].([]any)
	if !ok {
		return nil, "round payload carries no `entries` list"
	}
	out := make(map[string]map[string]any, len(rows))
	for _, raw := range rows {
		row, ok := raw.(map[string]any)
		if !ok {
			return nil, "a round entry is " + pyTypeName(raw) + ", not an object"
		}
		sid := sidOf(row)
		if sid == "" {
			return nil, "a round entry carries no session_id"
		}
		if _, duplicate := out[sid]; duplicate {
			return nil, "session " + sid + " appears twice in one payload"
		}
		if reason := check(row, sid); reason != "" {
			return nil, reason
		}
		out[sid] = canonical(sid, row)
	}
	return out, ""
}

// check returns "" when the row is usable, else the reason it is not.
func check(row map[string]any, sid string) string {
	verdict, _ := row["verdict"].(string)
	if !containsString(Verdicts, verdictClass(verdict)) {
		return fmt.Sprintf("session %s carries verdict %s, not one of %s",
			sid, pyRepr(row["verdict"]), strings.Join(Verdicts, "|"))
	}
	nudge := orStringDefault(row["nudge"], "none")
	if !containsString(Nudges, nudge) {
		return fmt.Sprintf("session %s carries nudge %s, not one of %s",
			sid, pyRepr(row["nudge"]), strings.Join(Nudges, "|"))
	}
	// A key that is present must hold a non-negative integer. Present-and-null is
	// a refusal, exactly as Python's `isinstance(None, int)` refuses it; only an
	// ABSENT key defaults to 0.
	if streak, present := row["unverifiable_streak"]; present {
		number, isNumber := streak.(json.Number)
		if !isNumber {
			return fmt.Sprintf("session %s carries unverifiable_streak %s, not a non-negative int",
				sid, pyRepr(streak))
		}
		if parsed, err := strconv.Atoi(number.String()); err != nil || parsed < 0 {
			return fmt.Sprintf("session %s carries unverifiable_streak %s, not a non-negative int",
				sid, pyRepr(streak))
		}
	}
	action := orString(row["unverifiable_action"])
	if !containsString(UnverifiableActions, action) {
		return fmt.Sprintf("session %s carries unverifiable_action %s, not one of %s",
			sid, pyRepr(row["unverifiable_action"]), pyReprList(UnverifiableActions))
	}
	observation := orString(row["unverifiable_observation"])
	if !containsString(UnverifiableObservations, observation) {
		return fmt.Sprintf("session %s carries unverifiable_observation %s, not one of %s",
			sid, pyRepr(row["unverifiable_observation"]), pyReprList(UnverifiableObservations))
	}
	return ""
}

// verdictClass is the class word inside a verdict, dropping a `:<qualifier>`
// tail. A verdict whose head is NOT a qualified class is returned whole, so it
// fails the membership test exactly as before.
func verdictClass(verdict string) string {
	head, _, found := strings.Cut(verdict, ":")
	if found && containsString(QualifiedVerdicts, head) {
		return head
	}
	return verdict
}

// refuse prints the refusal to stderr and returns the refusal exit code.
func refuse(errOut io.Writer, format string, args ...any) int {
	fmt.Fprintf(errOut, "drive-ledger: "+format+"\n", args...)
	return Refused
}

// fileLock is the sidecar flock held across a read-modify-write.
type fileLock struct{ file *os.File }

// release drops the lock and closes the handle.
func (l *fileLock) release() {
	_ = syscall.Flock(int(l.file.Fd()), syscall.LOCK_UN)
	_ = l.file.Close()
}

// acquire opens the sidecar lock and takes an exclusive flock. Overlapping
// rounds race here, which is why it is held for the whole read-modify-write.
func acquire(ctx context.Context, path string) (*fileLock, error) {
	if parent := filepath.Dir(path); parent != "" {
		if err := os.MkdirAll(parent, 0o700); err != nil {
			return nil, errors.Wrapf(ctx, err, "create %s", parent)
		}
	}
	file, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR|os.O_APPEND, 0o600)
	if err != nil {
		return nil, errors.Wrapf(ctx, err, "open %s", path)
	}
	if err := syscall.Flock(int(file.Fd()), syscall.LOCK_EX); err != nil {
		_ = file.Close()
		return nil, errors.Wrapf(ctx, err, "lock %s", path)
	}
	return &fileLock{file: file}, nil
}

// errTrailingJSON reports data after the first JSON value.
var errTrailingJSON = stderrors.New("trailing data after JSON value")

// decodeJSON decodes one JSON value with numbers preserved, so an integer is
// written back as an integer. Trailing data is an error, as Python's json.loads
// makes it.
func decodeJSON(raw []byte, into any) error {
	decoder := json.NewDecoder(strings.NewReader(string(raw)))
	decoder.UseNumber()
	if err := decoder.Decode(into); err != nil {
		return err //nolint:wrapcheck // the caller reports the decode error verbatim
	}
	if _, err := decoder.Token(); err == nil {
		return errTrailingJSON
	}
	return nil
}

// sidOf reads an entry's session id: `session_id` first, then the legacy `sid`.
func sidOf(row map[string]any) string {
	if sid := orString(row["session_id"]); sid != "" {
		return sid
	}
	if number, ok := row["session_id"].(json.Number); ok {
		return number.String()
	}
	if sid := orString(row["sid"]); sid != "" {
		return sid
	}
	if number, ok := row["sid"].(json.Number); ok {
		return number.String()
	}
	return ""
}

// orString returns the value when it is a non-empty string, else "".
//
// Python writes `raw.get(key) or ""`, which would pass a truthy NON-string value
// through unchanged; every field this is used for is a string in every caller,
// and coercing a number here would put a type error in the ledger's shape.
func orString(value any) string {
	text, ok := value.(string)
	if !ok {
		return ""
	}
	return text
}

// orStringDefault returns the value when it is a non-empty string, else fallback.
func orStringDefault(value any, fallback string) string {
	if text := orString(value); text != "" {
		return text
	}
	return fallback
}

// rawOr returns the raw value when the key is present, else fallback.
func rawOr(row map[string]any, key string, fallback any) any {
	if value, ok := row[key]; ok {
		return value
	}
	return fallback
}

// containsString reports whether values holds target.
func containsString(values []string, target string) bool {
	for _, value := range values {
		if value == target {
			return true
		}
	}
	return false
}

// pyTypeName is Python's `type(value).__name__`, for the refusal messages.
func pyTypeName(value any) string {
	switch value.(type) {
	case nil:
		return "NoneType"
	case bool:
		return "bool"
	case string:
		return "str"
	case json.Number:
		return "int"
	case []any:
		return "list"
	case map[string]any:
		return "dict"
	default:
		return fmt.Sprintf("%T", value)
	}
}

// pyRepr renders a value the way Python's `%r` does in the refusal messages.
func pyRepr(value any) string {
	switch typed := value.(type) {
	case nil:
		return "None"
	case bool:
		if typed {
			return "True"
		}
		return "False"
	case string:
		return "'" + strings.ReplaceAll(typed, "'", "\\'") + "'"
	case json.Number:
		return typed.String()
	default:
		return fmt.Sprint(typed)
	}
}

// pyReprList renders a string tuple the way Python's `%r` does, e.g.
// `(”, 'nudge', 'escalation')`.
func pyReprList(values []string) string {
	parts := make([]string, 0, len(values))
	for _, value := range values {
		parts = append(parts, pyRepr(value))
	}
	return "(" + strings.Join(parts, ", ") + ")"
}
