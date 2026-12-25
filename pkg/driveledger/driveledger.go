// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

// Package driveledger reads and merges the fleet-drive ledger: which session was
// nudged, reaped, or found unverifiable.
//
// The merge used to be a hand-written jq expression in `agents/fleet-drive.md` step 7.
// A precedence bug in one round collapsed 376 entries to 1 and the suppression history
// went with it — the prose said "Merge, never replace" and had said it for months.
//
// ⚠️ **A corrupt ledger is REFUSED, not read as empty.** A false "empty" is the exact
// regression that lost 37 entries on 2026-09-23, so `read` exits 2 on a file it cannot
// parse and `merge` refuses to overwrite one. The `.bak` is the forensic copy.
//
// ⚠️ **The lock is a sidecar flock held across the read-modify-write**, and the tmp file
// is pid-suffixed: a by-hand `/supervisor:fleet-drive` can overlap the loop's round, and
// two writers sharing one fixed tmp path is part of what made the wipe silent.
package driveledger

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
	"syscall"

	"github.com/bborbe/claude-supervisor/pkg/statehome"
)

// Refused is the exit code for a ledger this tool will not touch: unparseable on disk,
// or a round payload that is not usable. Distinct from 1 so a caller can tell "refused"
// from "crashed" — a refused round wrote nothing.
const Refused = 2

// Verdicts is the allowlist of verdict classes.
var Verdicts = []string{
	"revive", "blocked", "unverifiable", "finished", "closed",
	"wrote-nothing", "stuck", "asleep-until", "lapsed",
}

// QualifiedVerdicts are the classes that carry a `:<qualifier>` tail.
var QualifiedVerdicts = []string{"asleep-until"}

// UnverifiableActions is what the 2-round rule did about a row, or "" when it has not
// acted. The marker makes the action fire ONCE per silence rather than every round.
var UnverifiableActions = []string{"", "nudge", "escalation"}

// UnverifiableObservations is the third outcome, in its own field so `drive-share.py`
// does not count a pane-less observation as an action taken.
var UnverifiableObservations = []string{"", "observation"}

// Nudges is the allowlist of nudge values.
var Nudges = []string{"drafted", "none"}

// Reserved are top-level keys that are not themselves session entries.
var Reserved = []string{"round", "entries"}

// Corrupt means the ledger exists but cannot be parsed. Never treated as an empty ledger.
type Corrupt struct {
	Reason string
}

func (c Corrupt) Error() string { return c.Reason }

// LedgerPath is the ledger file, from SUPERVISOR_DRIVE_LEDGER or the default path.
//
// The default is this service's own state root — `$XDG_STATE_HOME/claude-supervisor/fleet-drive/ledger.json`,
// else `~/.local/state/claude-supervisor/fleet-drive/ledger.json` — the same path
// `agents/fleet-drive.md` names, rather than the shared `~/.claude/state` tree.
func LedgerPath() string {
	if value := os.Getenv("SUPERVISOR_DRIVE_LEDGER"); value != "" {
		return value
	}
	dir := serviceStateDir("fleet-drive")
	if dir == "" {
		return ""
	}
	return filepath.Join(dir, "ledger.json")
}

// serviceStateDir is this service's own state root for name, honouring XDG_STATE_HOME
// exactly as the Python scripts do.
func serviceStateDir(name string) string {
	return statehome.ServiceStateDir(name)
}

func lockPath(ledger string) string { return ledger + ".lock" }
func bakPath(ledger string) string  { return ledger + ".bak" }

// verdictClass returns the class word inside a verdict, dropping a `:<qualifier>` tail.
// The split is confined to QualifiedVerdicts: an unconditional split would accept
// `revive:junk` and silently widen the allowlist.
func verdictClass(verdict any) any {
	text, ok := verdict.(string)
	if !ok {
		return verdict
	}
	head, _, found := strings.Cut(text, ":")
	if found && contains(QualifiedVerdicts, head) {
		return head
	}
	return verdict
}

func contains(list []string, value string) bool {
	return slices.Contains(list, value)
}

// orDefault mirrors Python's `raw.get(key) or fallback`.
func orDefault(raw map[string]any, key string, fallback any) any {
	value, present := raw[key]
	if !present || isFalsy(value) {
		return fallback
	}
	return value
}

func isFalsy(value any) bool {
	switch typed := value.(type) {
	case nil:
		return true
	case string:
		return typed == ""
	case bool:
		return !typed
	case json.Number:
		f, err := typed.Float64()
		return err == nil && f == 0
	case float64:
		return typed == 0
	}
	return false
}

func get(raw map[string]any, key string, fallback any) any {
	if value, present := raw[key]; present {
		return value
	}
	return fallback
}

// streakOf is the consecutive-unverifiable count as a non-negative int. `bool` is an
// int in Python, so a hand-edited `true` would otherwise read as 1.
func streakOf(value any) int {
	number, ok := value.(json.Number)
	if !ok {
		return 0
	}
	parsed, err := strconv.Atoi(number.String())
	if err != nil || parsed < 0 {
		return 0
	}
	return parsed
}

// optionalEntryFields are the retained-row change-signal fields added for the
// change-signal gate. They are preserved only when present and non-falsy, so a
// legacy entry's canonical shape — and every captured parity fixture — stays
// byte-identical.
var optionalEntryFields = []string{"probe_inputs", "probe_round", "unchanged_since"}

// canonical returns one entry in the canonical shape, all fifteen fields present.
// `open_boxes` is deliberately NOT defaulted to 0: a legacy row never carried it, and
// 0 means "verified finished" while null means "never counted".
func canonical(sid string, raw map[string]any) map[string]any {
	if raw == nil {
		raw = map[string]any{}
	}
	row := map[string]any{
		"session_id":               sid,
		"name":                     orDefault(raw, "name", ""),
		"verdict":                  orDefault(raw, "verdict", "unverifiable"),
		"open_boxes":               get(raw, "open_boxes", nil),
		"probe":                    orDefault(raw, "probe", ""),
		"nudge":                    orDefault(raw, "nudge", "none"),
		"suppression":              orDefault(raw, "suppression", "none"),
		"task_file":                orDefault(raw, "task_file", ""),
		"reprobe_verdict":          orDefault(raw, "reprobe_verdict", ""),
		"reprobe_probe":            orDefault(raw, "reprobe_probe", ""),
		"unverifiable_streak":      streakOf(get(raw, "unverifiable_streak", nil)),
		"unverifiable_round":       orDefault(raw, "unverifiable_round", ""),
		"unverifiable_action":      orDefault(raw, "unverifiable_action", ""),
		"unverifiable_observation": orDefault(raw, "unverifiable_observation", ""),
		"transcript_mtime":         get(raw, "transcript_mtime", ""),
	}
	for _, key := range optionalEntryFields {
		if value, present := raw[key]; present && !isFalsy(value) {
			row[key] = value
		}
	}
	return row
}

// collect returns every session in the ledger, normalised, keyed on session id.
// Precedence: a canonical `entries` row WINS over a legacy flat row for the same sid.
func collect(data map[string]any) map[string]map[string]any {
	out := map[string]map[string]any{}
	if data == nil {
		return out
	}
	for key, raw := range data {
		if contains(Reserved, key) {
			continue
		}
		row, _ := raw.(map[string]any)
		out[key] = canonical(key, row)
	}
	if rows, ok := data["entries"].([]any); ok {
		for _, item := range rows {
			row, ok := item.(map[string]any)
			if !ok {
				continue
			}
			sid := orDefault(row, "session_id", orDefault(row, "sid", ""))
			text, _ := sid.(string)
			if text != "" {
				out[text] = canonical(text, row)
			}
		}
	}
	return out
}

// ordered is a stable order, so a merge that changes nothing still writes identical bytes.
func ordered(entries map[string]map[string]any) []map[string]any {
	sids := make([]string, 0, len(entries))
	for sid := range entries {
		sids = append(sids, sid)
	}
	sort.Strings(sids)
	rows := make([]map[string]any, 0, len(sids))
	for _, sid := range sids {
		rows = append(rows, entries[sid])
	}
	return rows
}

// load returns (data, exists). A Corrupt error means the file exists but cannot be read.
func load(ledger string) (map[string]any, bool, error) {
	if _, err := os.Stat(ledger); err != nil {
		return map[string]any{}, false, nil
	}
	body, err := os.ReadFile(ledger)
	if err != nil {
		return nil, true, Corrupt{Reason: osErrorMessage(err)}
	}
	decoder := json.NewDecoder(strings.NewReader(string(body)))
	decoder.UseNumber()
	var data any
	if err := decoder.Decode(&data); err != nil {
		return nil, true, Corrupt{Reason: err.Error()}
	}
	// Python's `json.load` refuses a file with trailing data ("Extra data"); a decoder
	// that stops at the first value would read `{}{"entries": [...]}` as the first
	// object and silently drop the rest.
	var trailing any
	if err := decoder.Decode(&trailing); err != io.EOF {
		return nil, true, Corrupt{Reason: "extra data after the top-level value"}
	}
	object, ok := data.(map[string]any)
	if !ok {
		return nil, true, Corrupt{Reason: fmt.Sprintf("top level is %s, not an object", pyTypeName(data))}
	}
	return object, true, nil
}

// pyTypeName is Python's type(x).__name__ for the JSON values.
func pyTypeName(value any) string {
	switch typed := value.(type) {
	case nil:
		return "NoneType"
	case bool:
		return "bool"
	case json.Number:
		if strings.ContainsAny(typed.String(), ".eE") {
			return "float"
		}
		return "int"
	case string:
		return "str"
	case []any:
		return "list"
	case map[string]any:
		return "dict"
	}
	return "object"
}

// osErrorMessage renders an I/O error the way Python's OSError does.
func osErrorMessage(err error) string {
	var pathErr *os.PathError
	if errors.As(err, &pathErr) {
		var errno syscall.Errno
		if errors.As(pathErr.Err, &errno) {
			text := errno.Error()
			if text != "" {
				text = strings.ToUpper(text[:1]) + text[1:]
			}
			return fmt.Sprintf("[Errno %d] %s: '%s'", int(errno), text, pathErr.Path)
		}
	}
	return err.Error()
}

// write is makedirs -> pid-suffixed tmp -> replace, tmp unlinked on any failure.
func write(ledger string, data map[string]any) error {
	parent := filepath.Dir(ledger)
	if parent != "" {
		if err := os.MkdirAll(parent, 0o700); err != nil {
			return err
		}
	}
	tmp := fmt.Sprintf("%s.tmp.%d", ledger, os.Getpid())
	body, err := json.MarshalIndent(data, "", "  ")
	if err != nil {
		return err
	}
	body = append(body, '\n')
	if err := os.WriteFile(tmp, body, 0o600); err != nil {
		return err
	}
	if err := os.Rename(tmp, ledger); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return nil
}

// snapshot copies the PRE-merge file aside. False when there is nothing to lose yet.
// A byte copy, not a re-serialisation: the `.bak` has to be the file as it stood.
// ⚠️ A failed write is an ERROR, never a silent `bak: yes` — the Python's
// `shutil.copyfile` raised and the merge never wrote the ledger, and reporting a
// backup that is not there is worse than refusing.
func snapshot(ledger string) (bool, error) {
	if _, err := os.Stat(ledger); err != nil {
		return false, nil
	}
	body, err := os.ReadFile(ledger)
	if err != nil {
		return false, err
	}
	if err := os.WriteFile(bakPath(ledger), body, 0o600); err != nil {
		return false, err
	}
	return true, nil
}

// lock holds the sidecar flock across the read-modify-write.
type lock struct {
	file *os.File
}

func acquire(ledger string) (*lock, error) {
	path := lockPath(ledger)
	if parent := filepath.Dir(path); parent != "" {
		_ = os.MkdirAll(parent, 0o700)
	}
	file, err := os.OpenFile(path, os.O_RDWR|os.O_CREATE|os.O_APPEND, 0o600)
	if err != nil {
		return nil, err
	}
	if err := syscall.Flock(int(file.Fd()), syscall.LOCK_EX); err != nil {
		_ = file.Close()
		return nil, err
	}
	return &lock{file: file}, nil
}

func (l *lock) release() {
	_ = syscall.Flock(int(l.file.Fd()), syscall.LOCK_UN)
	_ = l.file.Close()
}

// check returns "" when the row is usable, else the reason it is not.
func check(row map[string]any, sid string) string {
	verdict := row["verdict"]
	if class, ok := verdictClass(verdict).(string); !ok || !contains(Verdicts, class) {
		return fmt.Sprintf("session %s carries verdict %s, not one of %s",
			sid, pyRepr(verdict), strings.Join(Verdicts, "|"))
	}
	nudge := orDefault(row, "nudge", "none")
	if text, ok := nudge.(string); !ok || !contains(Nudges, text) {
		return fmt.Sprintf("session %s carries nudge %s, not one of %s",
			sid, pyRepr(nudge), strings.Join(Nudges, "|"))
	}
	streak := get(row, "unverifiable_streak", json.Number("0"))
	if number, ok := streak.(json.Number); !ok || !isNonNegativeInt(number.String()) {
		return fmt.Sprintf("session %s carries unverifiable_streak %s, not a non-negative int",
			sid, pyRepr(streak))
	}
	action := get(row, "unverifiable_action", "")
	if text, ok := action.(string); !ok || !contains(UnverifiableActions, text) {
		return fmt.Sprintf("session %s carries unverifiable_action %s, not one of %s",
			sid, pyRepr(action), pyReprTuple(UnverifiableActions))
	}
	observation := get(row, "unverifiable_observation", "")
	if text, ok := observation.(string); !ok || !contains(UnverifiableObservations, text) {
		return fmt.Sprintf("session %s carries unverifiable_observation %s, not one of %s",
			sid, pyRepr(observation), pyReprTuple(UnverifiableObservations))
	}
	return ""
}

func isNonNegativeInt(text string) bool {
	if strings.ContainsAny(text, ".eE") {
		return false
	}
	value, err := strconv.Atoi(text)
	return err == nil && value >= 0
}

// incoming validates the whole payload first: (entries, "") or (nil, reason).
func incoming(payload map[string]any) (map[string]map[string]any, string) {
	rows, ok := payload["entries"].([]any)
	if !ok {
		return nil, "round payload carries no `entries` list"
	}
	out := map[string]map[string]any{}
	for _, item := range rows {
		row, ok := item.(map[string]any)
		if !ok {
			return nil, fmt.Sprintf("a round entry is %s, not an object", pyTypeName(item))
		}
		sidValue := orDefault(row, "session_id", orDefault(row, "sid", ""))
		sid, _ := sidValue.(string)
		if sid == "" {
			return nil, "a round entry carries no session_id"
		}
		if _, exists := out[sid]; exists {
			return nil, fmt.Sprintf("session %s appears twice in one payload", sid)
		}
		if reason := check(row, sid); reason != "" {
			return nil, reason
		}
		out[sid] = canonical(sid, row)
	}
	return out, ""
}

func refuse(errOut io.Writer, message string) int {
	fmt.Fprintf(errOut, "drive-ledger: %s\n", message)
	return Refused
}

// CmdRead prints the ledger normalised to one canonical shape.
func CmdRead(out, errOut io.Writer) int {
	ledger := LedgerPath()
	data, _, err := load(ledger)
	if err != nil {
		return refuse(errOut, fmt.Sprintf(
			"%s exists but cannot be parsed (%s) -- refusing to read it as an empty "+
				"ledger; an empty read is the regression this guard exists for",
			ledger, err.Error()))
	}
	payload := map[string]any{
		"round":   data["round"],
		"entries": ordered(collect(data)),
	}
	body, encodeErr := json.MarshalIndent(payload, "", "  ")
	if encodeErr != nil {
		return refuse(errOut, encodeErr.Error())
	}
	fmt.Fprintln(out, string(body))
	return 0
}

// CmdMerge merges this round's entries from stdin. The script owns the merge, never the
// caller: the caller supplies only what THIS round saw, and every prior entry it does
// not name is kept verbatim.
func CmdMerge(stdin io.Reader, out, errOut io.Writer) int {
	raw, _ := io.ReadAll(stdin)
	decoder := json.NewDecoder(strings.NewReader(string(raw)))
	decoder.UseNumber()
	var payloadValue any
	if err := decoder.Decode(&payloadValue); err != nil {
		return refuse(errOut, fmt.Sprintf("round payload is not JSON: %s", err.Error()))
	}
	payload, ok := payloadValue.(map[string]any)
	if !ok {
		return refuse(errOut, fmt.Sprintf("round payload is %s, not an object", pyTypeName(payloadValue)))
	}

	fresh, reason := incoming(payload)
	if reason != "" {
		return refuse(errOut, fmt.Sprintf("%s -- nothing written", reason))
	}

	ledger := LedgerPath()
	held, lockErr := acquire(ledger)
	if lockErr != nil {
		return refuse(errOut, lockErr.Error())
	}
	defer held.release()

	data, _, err := load(ledger)
	if err != nil {
		return refuse(errOut, fmt.Sprintf(
			"%s exists but cannot be parsed (%s) -- refusing to overwrite it; the "+
				".bak is the forensic copy", ledger, err.Error()))
	}
	merged := collect(data)
	maps.Copy(merged, fresh)
	hadBak, bakErr := snapshot(ledger)
	if bakErr != nil {
		return refuse(errOut, fmt.Sprintf("cannot write the .bak: %s -- nothing written", bakErr))
	}
	if writeErr := write(ledger, map[string]any{
		"round":   payload["round"],
		"entries": ordered(merged),
	}); writeErr != nil {
		return refuse(errOut, writeErr.Error())
	}

	round := payload["round"]
	if isFalsy(round) || round == nil {
		round = "—"
	}
	bak := "no"
	if hadBak {
		bak = "yes"
	}
	fmt.Fprintf(out, "ledger written: %d entries · %v · bak: %s\n", len(merged), round, bak)
	return 0
}
