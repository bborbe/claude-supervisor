// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

// Package askedledger is the shared asked-ledger: which blocked session (or
// session-less row) has already been batched to the operator, by which layer.
//
// Storage is ONE file, `~/.claude/state/asked-ledger.json` (override
// SUPERVISOR_ASKED_LEDGER), keyed on the SUBJECT — the blocked session's id, or
// for a candidate that carries no blocked session the row's own key — never on
// the asker and never on the question text.
//
// Why it exists: the fleet loop drops an entry whose owning manager is live, and
// the goal loop batches its own topic's set. Both are correct alone, and together
// they still let the operator receive the SAME question twice. This ledger is the
// mark they were missing: a session claimed here is asked exactly once, and `list`
// renders every open claim across all layers as ONE consolidated list.
//
// Pruning is by AGE and LIVENESS, never by sweep-absence — "absent from my sweep"
// is a claim about the sweep's own partial view, so a shared ledger pruned that
// way would let the fleet's sweep delete a manager's marks. `prune` drops a
// resolved entry past --max-age-hours, and an open entry past that age only once
// its subject session is gone from ~/.claude/sessions/. A ROW-keyed claim has no
// liveness signal, so it prunes by AGE ALONE.
//
// Locking: flock on a sidecar lock, then atomic tmp+rename — two layers write this
// file concurrently, and a read-modify-write without the lock loses one of them.
//
// Ported from `scripts/asked-ledger.py`; the subcommands, stdout and exit codes
// are identical. `claim` is the gate the callers act on: exit 0 means this asker
// owns the ask and includes the subject in its batch; exit 3 means another asker
// already holds an open claim, so the caller DROPS it from the batch (it still
// appears in `list`).
package askedledger

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"syscall"
	"time"
)

// HeldExit is the exit code meaning another asker holds an open claim.
const HeldExit = 3

// layers are the two valid --layer values.
var layers = []string{"fleet", "worker"}

// Store is one asked-ledger, resolved to concrete paths and a clock.
type Store struct {
	// Path is the ledger file.
	Path string
	// RegistryDir is the live-session registry prune reads.
	RegistryDir string
	// Now supplies the clock; UTC seconds are written.
	Now func() time.Time
	// Out and Err are the command's streams.
	Out io.Writer
	Err io.Writer
}

// NewStore builds a store from the environment, defaulting the paths and the
// clock, writing to stdout and stderr.
func NewStore() *Store {
	path := os.Getenv("SUPERVISOR_ASKED_LEDGER")
	if path == "" {
		path = expandHome("~/.claude/state/asked-ledger.json")
	}
	return &Store{
		Path:        path,
		RegistryDir: expandHome("~/.claude/sessions"),
		Now:         func() time.Time { return time.Now().UTC() },
		Out:         os.Stdout,
		Err:         os.Stderr,
	}
}

func (s *Store) lockPath() string { return s.Path + ".lock" }

func (s *Store) now() string { return s.Now().UTC().Format("2006-01-02T15:04:05Z") }

// Run dispatches one subcommand and returns its exit code.
func (s *Store) Run(args []string) int {
	if len(args) == 0 {
		fmt.Fprintln(s.Err, "asked-ledger: a subcommand is required (claim | resolve | list | prune)")
		return 2
	}
	switch args[0] {
	case "claim":
		return s.claim(args[1:])
	case "resolve":
		return s.resolve(args[1:])
	case "list":
		return s.list(args[1:])
	case "prune":
		return s.prune(args[1:])
	default:
		fmt.Fprintf(s.Err, "asked-ledger: unknown subcommand %q\n", args[0])
		return 2
	}
}

// claim handles `claim --session X | --row Y --layer L [--asker A] [--text T]`.
func (s *Store) claim(args []string) int {
	opts, code := s.parseFlags(args, flagSpec{
		valueFlags: map[string]bool{"session": true, "row": true, "layer": true, "asker": true, "text": true},
		required:   []string{"layer"},
	})
	if code != 0 {
		return code
	}
	session, row := opts["session"], opts["row"]
	if (session == "") == (row == "") {
		fmt.Fprintln(s.Err, "asked-ledger claim: exactly one of --session / --row is required")
		return 2
	}
	if !containsString(layers, opts["layer"]) {
		fmt.Fprintf(s.Err, "asked-ledger claim: --layer must be one of %v\n", layers)
		return 2
	}
	asker := s.askerID(opts["asker"])
	if asker == "" {
		fmt.Fprintln(s.Err, noAskerMessage)
		return 1
	}
	subject := normalise(firstNonEmpty(session, row))
	if subject == "" {
		fmt.Fprintln(s.Err, emptySubjectMessage)
		return 1
	}
	lock, err := s.acquire()
	if err != nil {
		fmt.Fprintf(s.Err, "asked-ledger claim: lock: %v\n", err)
		return 1
	}
	defer lock.release()
	data := s.read()
	entries := data["entries"].(map[string]any)
	entry, ok := entries[subject].(map[string]any)
	if ok && asString(entry["state"]) == "open" {
		if asString(entry["asker"]) == asker {
			if text := normalise(opts["text"]); text != "" {
				entry["text"] = text
			}
			entry["asked_at"] = s.now()
			if err := s.write(data); err != nil {
				fmt.Fprintf(s.Err, "asked-ledger claim: write: %v\n", err)
				return 1
			}
			fmt.Fprintf(s.Out, "reclaimed %s (layer %s)\n", subject, opts["layer"])
			return 0
		}
		fmt.Fprintf(s.Out, "held by %s (layer %s) since %s\n",
			firstNonEmpty(asString(entry["asker"]), "?"),
			firstNonEmpty(asString(entry["layer"]), "?"),
			firstNonEmpty(asString(entry["asked_at"]), "?"))
		return HeldExit
	}
	reopened := ok
	entries[subject] = map[string]any{
		"session":     subject,
		"asker":       asker,
		"layer":       opts["layer"],
		"text":        normalise(opts["text"]),
		"asked_at":    s.now(),
		"state":       "open",
		"resolved_at": nil,
	}
	if err := s.write(data); err != nil {
		fmt.Fprintf(s.Err, "asked-ledger claim: write: %v\n", err)
		return 1
	}
	verb := "claimed"
	if reopened {
		verb = "reopened"
	}
	fmt.Fprintf(s.Out, "%s %s (layer %s)\n", verb, subject, opts["layer"])
	return 0
}

// resolve handles `resolve --session X | --row Y [--asker A]`.
func (s *Store) resolve(args []string) int {
	opts, code := s.parseFlags(args, flagSpec{
		valueFlags: map[string]bool{"session": true, "row": true, "asker": true},
	})
	if code != 0 {
		return code
	}
	session, row := opts["session"], opts["row"]
	if (session == "") == (row == "") {
		fmt.Fprintln(s.Err, "asked-ledger resolve: exactly one of --session / --row is required")
		return 2
	}
	asker := opts["asker"]
	if asker == "" {
		asker = firstNonEmpty(os.Getenv("CLAUDE_CODE_SESSION_ID"), os.Getenv("CLAUDE_SESSION_ID"))
	}
	subject := normalise(firstNonEmpty(session, row))
	if subject == "" {
		fmt.Fprintln(s.Err, emptySubjectMessage)
		return 1
	}
	lock, err := s.acquire()
	if err != nil {
		fmt.Fprintf(s.Err, "asked-ledger resolve: lock: %v\n", err)
		return 1
	}
	defer lock.release()
	data := s.read()
	entries := data["entries"].(map[string]any)
	entry, ok := entries[subject].(map[string]any)
	if !ok {
		fmt.Fprintf(s.Out, "no entry for %s\n", subject)
		return 0
	}
	if asString(entry["state"]) != "open" {
		fmt.Fprintf(s.Out, "already resolved %s\n", subject)
		return 0
	}
	// A resolver that is not the asker is recorded, not refused: the operator may
	// answer a session the fleet raised, and the mark is about the subject.
	entry["state"] = "resolved"
	entry["resolved_at"] = s.now()
	if asker != "" && asker != asString(entry["asker"]) {
		entry["resolved_by"] = asker
	}
	if err := s.write(data); err != nil {
		fmt.Fprintf(s.Err, "asked-ledger resolve: write: %v\n", err)
		return 1
	}
	fmt.Fprintf(s.Out, "resolved %s\n", subject)
	return 0
}

// list handles `list`.
func (s *Store) list(args []string) int {
	if len(args) != 0 {
		fmt.Fprintln(s.Err, "asked-ledger list: takes no arguments")
		return 2
	}
	data := s.read()
	entries := data["entries"].(map[string]any)
	open := make([]map[string]any, 0, len(entries))
	for _, raw := range entries {
		entry, ok := raw.(map[string]any)
		if ok && asString(entry["state"]) == "open" {
			open = append(open, entry)
		}
	}
	sort.SliceStable(open, func(i, j int) bool {
		li, lj := asString(open[i]["layer"]), asString(open[j]["layer"])
		if li != lj {
			return li < lj
		}
		return asString(open[i]["asked_at"]) < asString(open[j]["asked_at"])
	})
	if len(open) == 0 {
		fmt.Fprintln(s.Out, "asked-ledger: no open claims")
		return 0
	}
	fmt.Fprintf(s.Out, "asked-ledger: %d open claim(s), one consolidated list\n", len(open))
	for _, entry := range open {
		text := asString(entry["text"])
		if text == "" {
			text = "(no text recorded)"
		}
		fmt.Fprintf(s.Out, "  %s · %s · asked by %s · %s ago · %s\n",
			firstNonEmpty(asString(entry["session"]), "?"),
			firstNonEmpty(asString(entry["layer"]), "?"),
			firstNonEmpty(asString(entry["asker"]), "?"),
			s.age(asString(entry["asked_at"])),
			text)
	}
	return 0
}

// prune handles `prune [--max-age-hours F] [--no-liveness]`.
func (s *Store) prune(args []string) int {
	opts, code := s.parseFlags(args, flagSpec{
		valueFlags: map[string]bool{"max-age-hours": true},
		boolFlags:  map[string]bool{"no-liveness": true},
	})
	if code != 0 {
		return code
	}
	maxAge := 24.0
	if raw := opts["max-age-hours"]; raw != "" {
		parsed, err := strconv.ParseFloat(raw, 64)
		if err != nil {
			fmt.Fprintf(s.Err, "asked-ledger prune: --max-age-hours: %v\n", err)
			return 2
		}
		maxAge = parsed
	}
	cutoff := s.Now().UTC().Add(-time.Duration(maxAge * float64(time.Hour)))
	var live map[string]bool
	if opts["no-liveness"] != "true" {
		live = s.liveSessions()
	}
	lock, err := s.acquire()
	if err != nil {
		fmt.Fprintf(s.Err, "asked-ledger prune: lock: %v\n", err)
		return 1
	}
	defer lock.release()
	data := s.read()
	entries := data["entries"].(map[string]any)
	kept := make(map[string]any, len(entries))
	dropped := make([]string, 0, len(entries))
	for sid, raw := range entries {
		entry, ok := raw.(map[string]any)
		started, parsed := parseTS(asString(entry["asked_at"]))
		tooOld := !ok || !parsed || started.Before(cutoff)
		if !tooOld {
			kept[sid] = raw
			continue
		}
		// Age alone never drops an OPEN claim on a session that is still live: a
		// long-blocked session is exactly the one that must not be re-asked.
		if ok && asString(entry["state"]) == "open" && live != nil && live[sid] {
			kept[sid] = raw
			continue
		}
		dropped = append(dropped, sid)
	}
	sort.Strings(dropped)
	data["entries"] = kept
	if err := s.write(data); err != nil {
		fmt.Fprintf(s.Err, "asked-ledger prune: write: %v\n", err)
		return 1
	}
	fmt.Fprintf(s.Out, "pruned %d entry(ies), kept %d\n", len(dropped), len(kept))
	for _, sid := range dropped {
		fmt.Fprintf(s.Out, "  - %s\n", sid)
	}
	return 0
}

// --- storage -------------------------------------------------------------------

// read returns the ledger, or a fresh empty one when it is absent or unreadable.
func (s *Store) read() map[string]any {
	empty := map[string]any{"version": 1, "entries": map[string]any{}}
	raw, err := os.ReadFile(s.Path)
	if err != nil {
		return empty
	}
	var data map[string]any
	if err := json.Unmarshal(raw, &data); err != nil {
		return empty
	}
	entries, ok := data["entries"].(map[string]any)
	if data == nil || !ok {
		return empty
	}
	data["entries"] = entries
	if _, ok := data["version"]; !ok {
		data["version"] = 1
	}
	return data
}

// write persists the ledger atomically: temp file in the same directory, then
// rename, so no reader ever sees a partial write.
//
// It returns any error rather than swallowing it: a claim that printed "claimed"
// while the ledger was never persisted would defeat the exactly-once guarantee
// this store exists to protect, and the retired Python raised and exited non-zero
// on the same failure.
func (s *Store) write(data map[string]any) error {
	if parent := filepath.Dir(s.Path); parent != "" {
		if err := os.MkdirAll(parent, 0o700); err != nil {
			return err
		}
	}
	encoded, err := json.MarshalIndent(data, "", "  ")
	if err != nil {
		return err
	}
	tmp := s.Path + ".tmp." + strconv.Itoa(os.Getpid())
	if err := os.WriteFile(tmp, append(encoded, '\n'), 0o600); err != nil {
		return err
	}
	if err := os.Rename(tmp, s.Path); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return nil
}

// fileLock is the sidecar flock held across a read-modify-write.
type fileLock struct{ file *os.File }

func (l *fileLock) release() {
	if l.file == nil {
		return
	}
	_ = syscall.Flock(int(l.file.Fd()), syscall.LOCK_UN)
	_ = l.file.Close()
}

// acquire opens the sidecar lock and takes an exclusive flock.
func (s *Store) acquire() (*fileLock, error) {
	if parent := filepath.Dir(s.lockPath()); parent != "" {
		_ = os.MkdirAll(parent, 0o700)
	}
	file, err := os.OpenFile(s.lockPath(), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	if err := syscall.Flock(int(file.Fd()), syscall.LOCK_EX); err != nil {
		_ = file.Close()
		return nil, err
	}
	return &fileLock{file: file}, nil
}

// liveSessions returns the session ids the registry currently holds. Read by
// prune, never by claim.
func (s *Store) liveSessions() map[string]bool {
	paths, err := filepath.Glob(filepath.Join(s.RegistryDir, "*.json"))
	if err != nil {
		return map[string]bool{}
	}
	out := make(map[string]bool, len(paths))
	for _, path := range paths {
		raw, err := os.ReadFile(path)
		if err != nil {
			continue
		}
		var data map[string]any
		if err := json.Unmarshal(raw, &data); err != nil {
			continue
		}
		sid := firstNonEmpty(asString(data["sessionId"]), asString(data["session_id"]))
		if sid != "" {
			out[sid] = true
		}
	}
	return out
}

// --- helpers -------------------------------------------------------------------

// age renders a claim's age as `?`, `<n>m`, `<n>h` or `<n>d`.
func (s *Store) age(askedAt string) string {
	started, ok := parseTS(askedAt)
	if !ok {
		return "?"
	}
	seconds := int(s.Now().UTC().Sub(started).Seconds())
	if seconds < 0 {
		seconds = 0
	}
	if seconds < 3600 {
		return fmt.Sprintf("%dm", seconds/60)
	}
	if seconds < 86400 {
		return fmt.Sprintf("%dh", seconds/3600)
	}
	return fmt.Sprintf("%dd", seconds/86400)
}

// parseTS parses the store's timestamp format as UTC.
func parseTS(value string) (time.Time, bool) {
	parsed, err := time.ParseInLocation("2006-01-02T15:04:05Z", value, time.UTC)
	if err != nil {
		return time.Time{}, false
	}
	return parsed, true
}

// askerID resolves the asker: --asker, then CLAUDE_CODE_SESSION_ID, then
// CLAUDE_SESSION_ID.
func (s *Store) askerID(flagValue string) string {
	return firstNonEmpty(flagValue,
		os.Getenv("CLAUDE_CODE_SESSION_ID"),
		os.Getenv("CLAUDE_SESSION_ID"))
}

// flagSpec describes one subcommand's flags.
type flagSpec struct {
	valueFlags map[string]bool
	boolFlags  map[string]bool
	required   []string
}

// parseFlags is a small argparse-shaped parser: `--flag value` and `--flag=value`.
// It returns the parsed values and a non-zero exit code on a usage error.
func (s *Store) parseFlags(args []string, spec flagSpec) (map[string]string, int) {
	out := make(map[string]string, len(spec.valueFlags)+len(spec.boolFlags))
	for index := 0; index < len(args); index++ {
		arg := args[index]
		if !strings.HasPrefix(arg, "--") {
			fmt.Fprintf(s.Err, "asked-ledger: unexpected argument %q\n", arg)
			return nil, 2
		}
		name := strings.TrimPrefix(arg, "--")
		value := ""
		if eq := strings.IndexByte(name, '='); eq >= 0 {
			value = name[eq+1:]
			name = name[:eq]
		}
		switch {
		case spec.boolFlags[name]:
			if value != "" {
				fmt.Fprintf(s.Err, "asked-ledger: --%s takes no value\n", name)
				return nil, 2
			}
			out[name] = "true"
		case spec.valueFlags[name]:
			if value == "" {
				if index+1 >= len(args) {
					fmt.Fprintf(s.Err, "asked-ledger: --%s expects a value\n", name)
					return nil, 2
				}
				index++
				value = args[index]
			}
			out[name] = value
		default:
			fmt.Fprintf(s.Err, "asked-ledger: unknown option --%s\n", name)
			return nil, 2
		}
	}
	for _, name := range spec.required {
		if out[name] == "" {
			fmt.Fprintf(s.Err, "asked-ledger: --%s is required\n", name)
			return nil, 2
		}
	}
	return out, 0
}

// normalise collapses every whitespace run to one space and trims.
func normalise(text string) string {
	return strings.Join(strings.Fields(text), " ")
}

// firstNonEmpty returns the first non-empty string.
func firstNonEmpty(values ...string) string {
	for _, value := range values {
		if value != "" {
			return value
		}
	}
	return ""
}

// asString returns v as a string, or "".
func asString(value any) string {
	if s, ok := value.(string); ok {
		return s
	}
	return ""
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

// expandHome replaces a leading ~ with the user's home directory.
func expandHome(path string) string {
	if strings.HasPrefix(path, "~/") {
		if home, err := os.UserHomeDir(); err == nil {
			return filepath.Join(home, path[2:])
		}
	}
	return path
}

const noAskerMessage = `error: no asker session id. Pass --asker <your-session-id>.
note: Claude Code exports it as CLAUDE_CODE_SESSION_ID, so this default fires
      for any Bash a session runs. Both vars are empty in a spawned child, which
      is deliberately stripped of them -- there, pass --asker explicitly from the
      session's own transcript path ~/.claude/projects/<project>/<session-id>.jsonl.`

const emptySubjectMessage = `error: the subject key is empty. --session and --row each take a
      non-empty value; an empty key is written into the shared ledger
      and can never be matched by a later claim or resolve.`
