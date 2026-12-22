// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

// Package ownershipclaim is the Go port of `scripts/ownership-claim.py`: the
// manager-facing CLI over the ownership-claim store — which manager has taken
// a gated session off the fleet.
//
// Storage: `$XDG_STATE_HOME/claude-supervisor/ownership-claims.json` (else
// `~/.local/state/claude-supervisor/ownership-claims.json`), overridable with
// `SUPERVISOR_OWNERSHIP_CLAIMS`, written under a sidecar flock with an atomic
// tmp+rename. The pre-move `~/.claude/state/ownership-claims.json` is read as a
// fallback when the moved store does not exist yet; writes always land at the
// moved path. The store is shared with `pkg.FileClaimStore`; both write the
// same shape (`json.dump(indent=2, sort_keys=True)` plus one newline).
//
// Subcommands: claim | release | list. Exit codes: 0 ok, 3 held by a live
// manager (or an unreadable registry), 2 usage error, 1 no manager session id.
package ownershipclaim

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"os"
	"os/user"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/bborbe/errors"

	"github.com/bborbe/claude-supervisor/pkg/statehome"
)

// Exit codes of the reference script. HELD is a verdict, not an error.
const (
	// ExitOK is success.
	ExitOK = 0
	// ExitError is a runtime failure — the store could not be read or written.
	ExitError = 1
	// ExitUsage is an argv error.
	ExitUsage = 2
	// ExitHeld is the verdict that a live manager (or an unreadable registry) holds the claim.
	ExitHeld = 3
)

// Deps carries every input the CLI reads from the process environment, so a
// test can pin the store, the registry, the clock and the manager id.
type Deps struct {
	// ClaimsPath is the store; empty resolves SUPERVISOR_OWNERSHIP_CLAIMS or
	// $XDG_STATE_HOME/claude-supervisor/ownership-claims.json.
	ClaimsPath string
	// RegistryDir is Claude Code's session registry; empty resolves ~/.claude/sessions.
	RegistryDir string
	// Getenv reads the environment for the manager id (CLAUDE_CODE_SESSION_ID,
	// CLAUDE_SESSION_ID); nil reads the real process environment.
	Getenv func(string) string
	// Now supplies `claimed_at`; nil uses the wall clock.
	Now func() time.Time
	// Stdout receives the command's stdout lines.
	Stdout io.Writer
	// Stderr receives usage and error lines.
	Stderr io.Writer
}

// defaultClaimsPath is the moved store's path, matching `scripts/ownership-claim.py`'s
// `_DEFAULT_CLAIMS`: `$XDG_STATE_HOME/claude-supervisor/ownership-claims.json`,
// else `~/.local/state/claude-supervisor/ownership-claims.json`.
func defaultClaimsPath() string {
	if dir := statehome.ServiceStateDir("ownership-claims.json"); dir != "" {
		return dir
	}
	return filepath.Join(homeDir(), ".local", "state", "claude-supervisor", "ownership-claims.json")
}

// legacyClaimsPath is the pre-move store, read as a fallback when the moved
// store does not exist yet. Writes always land at the moved path.
func legacyClaimsPath() string {
	return filepath.Join(homeDir(), ".claude", "state", "ownership-claims.json")
}

// resolveClaimsPath is the env override, else the moved default.
func resolveClaimsPath(getenv func(string) string) string {
	if claims := getenv("SUPERVISOR_OWNERSHIP_CLAIMS"); claims != "" {
		return claims
	}
	return defaultClaimsPath()
}

// DefaultDeps resolves the paths the Python script resolves.
func DefaultDeps(stdout, stderr io.Writer) Deps {
	return Deps{
		ClaimsPath:  resolveClaimsPath(os.Getenv),
		RegistryDir: filepath.Join(homeDir(), ".claude", "sessions"),
		Getenv:      os.Getenv,
		Now:         time.Now,
		Stdout:      stdout,
		Stderr:      stderr,
	}
}

// Run executes `ownership-claim <claim|release|list> ...` and returns the exit code.
func Run(ctx context.Context, argv []string, deps Deps) int {
	if deps.Getenv == nil {
		deps.Getenv = os.Getenv
	}
	if deps.Now == nil {
		deps.Now = time.Now
	}
	if deps.Stdout == nil {
		deps.Stdout = io.Discard
	}
	if deps.Stderr == nil {
		deps.Stderr = io.Discard
	}
	if deps.ClaimsPath == "" {
		deps.ClaimsPath = resolveClaimsPath(deps.Getenv)
	}
	if deps.RegistryDir == "" {
		deps.RegistryDir = filepath.Join(homeDir(), ".claude", "sessions")
	}
	if len(argv) == 0 {
		usage(deps)
		return ExitUsage
	}
	switch argv[0] {
	case "claim":
		return cmdClaim(ctx, argv[1:], deps)
	case "release":
		return cmdRelease(ctx, argv[1:], deps)
	case "list":
		if len(argv) > 1 {
			usage(deps)
			return ExitUsage
		}
		return cmdList(deps)
	default:
		usage(deps)
		return ExitUsage
	}
}

func usage(deps Deps) {
	fmt.Fprintln(deps.Stderr, "usage: ownership-claim {claim,release,list} [flags]")
}

// cmdClaim is `ownership-claim claim --session <id> [--manager <id>] [--note <text>]`.
func cmdClaim(ctx context.Context, args []string, deps Deps) int {
	flags, err := parseFlags(ctx, args, "session", "manager", "note")
	if err != nil || flags["session"] == "" {
		fmt.Fprintln(deps.Stderr,
			"usage: ownership-claim claim --session <id> [--manager <id>] [--note <text>]")
		return ExitUsage
	}
	session := flags["session"]
	manager, ok := managerID(flags["manager"], deps)
	if !ok {
		return ExitError
	}
	unlock, err := lockStore(ctx, deps.ClaimsPath)
	if err != nil {
		fmt.Fprintf(deps.Stderr, "ownership-claim: %v\n", err)
		return ExitError
	}
	defer unlock()
	data := readStore(deps.ClaimsPath)
	claims := claimsOf(data)
	entry, entryTruthy := claimEntry(claims[session])
	if entryTruthy {
		holderVal := entry["manager"]
		holderStr, holderIsString := holderVal.(string)
		if holderIsString && holderStr == manager {
			noteVal := any(normalise(flags["note"]))
			if s, _ := noteVal.(string); s == "" {
				if existing, ok := entry["note"]; ok {
					noteVal = existing
				} else {
					noteVal = ""
				}
			}
			entry["note"] = noteVal
			entry["claimed_at"] = nowString(deps)
			if err := writeStore(ctx, deps, data); err != nil {
				fmt.Fprintf(deps.Stderr, "ownership-claim: %v\n", err)
				return ExitError
			}
			fmt.Fprintf(deps.Stdout, "reclaimed %s\n", session)
			return ExitOK
		}
		live, liveOK := liveSessions(deps.RegistryDir)
		if !liveOK {
			fmt.Fprintf(deps.Stdout,
				"held by %s since %s (registry unreadable -- liveness unknown, not taking over)\n",
				orQuestion(holderVal), claimSince(entry))
			return ExitHeld
		}
		if holderIsString && live[holderStr] {
			fmt.Fprintf(deps.Stdout, "held by %s since %s\n",
				orQuestion(holderVal), claimSince(entry))
			return ExitHeld
		}
		fmt.Fprintf(deps.Stdout, "took over %s (previous holder %s is gone)\n",
			session, pyStr(holderVal))
	}
	claims[session] = map[string]any{
		"session":    session,
		"manager":    manager,
		"note":       normalise(flags["note"]),
		"claimed_at": nowString(deps),
	}
	if err := writeStore(ctx, deps, data); err != nil {
		fmt.Fprintf(deps.Stderr, "ownership-claim: %v\n", err)
		return ExitError
	}
	if !entryTruthy {
		fmt.Fprintf(deps.Stdout, "claimed %s\n", session)
	}
	return ExitOK
}

// cmdRelease is `ownership-claim release --session <id>`.
func cmdRelease(ctx context.Context, args []string, deps Deps) int {
	flags, err := parseFlags(ctx, args, "session")
	if err != nil || flags["session"] == "" {
		fmt.Fprintln(deps.Stderr, "usage: ownership-claim release --session <id>")
		return ExitUsage
	}
	session := flags["session"]
	unlock, err := lockStore(ctx, deps.ClaimsPath)
	if err != nil {
		fmt.Fprintf(deps.Stderr, "ownership-claim: %v\n", err)
		return ExitError
	}
	defer unlock()
	data := readStore(deps.ClaimsPath)
	claims := claimsOf(data)
	raw, ok := claims[session]
	if !ok || raw == nil {
		fmt.Fprintf(deps.Stdout, "no claim for %s\n", session)
		return ExitOK
	}
	delete(claims, session)
	if err := writeStore(ctx, deps, data); err != nil {
		fmt.Fprintf(deps.Stderr, "ownership-claim: %v\n", err)
		return ExitError
	}
	holder := "?"
	if entry, isDict := raw.(map[string]any); isDict {
		if v, ok := entry["manager"]; ok {
			holder = pyStr(v)
		}
	}
	fmt.Fprintf(deps.Stdout, "released %s (was held by %s)\n", session, holder)
	return ExitOK
}

// cmdList is `ownership-claim list`.
func cmdList(deps Deps) int {
	data := readStore(deps.ClaimsPath)
	claims := claimsOf(data)
	if len(claims) == 0 {
		fmt.Fprintln(deps.Stdout, "ownership-claims: no open claims")
		return ExitOK
	}
	live, liveOK := liveSessions(deps.RegistryDir)
	fmt.Fprintf(deps.Stdout, "ownership-claims: %d claim(s)\n", len(claims))
	sessions := make([]string, 0, len(claims))
	for sid := range claims {
		sessions = append(sessions, sid)
	}
	sort.Strings(sessions)
	for _, sid := range sessions {
		entry, isDict := claims[sid].(map[string]any)
		if !isDict {
			fmt.Fprintf(deps.Stdout, "  %-36s  (malformed entry)\n", sid)
			continue
		}
		holderVal := entry["manager"]
		holder := orQuestion(holderVal)
		state := "unknown"
		if liveOK {
			state = "GONE"
			if hs, ok := holderVal.(string); ok && live[hs] {
				state = "live"
			}
		}
		since := "?"
		if v, ok := entry["claimed_at"]; ok {
			since = pyStr(v)
		}
		note := ""
		if v, ok := entry["note"]; ok && truthy(v) {
			note = pyStr(v)
		}
		short := holder
		if r := []rune(short); len(r) > 8 {
			short = string(r[:8])
		}
		fmt.Fprintf(deps.Stdout, "  %-36s  holder=%s (%s)  since=%s  %s\n",
			sid, short, state, since, note)
	}
	return ExitOK
}

// managerID is the claiming manager's session id: --manager, else the env var
// Claude Code exports into every Bash a session runs.
func managerID(flagValue string, deps Deps) (string, bool) {
	sid := flagValue
	if sid == "" {
		sid = deps.Getenv("CLAUDE_CODE_SESSION_ID")
	}
	if sid == "" {
		sid = deps.Getenv("CLAUDE_SESSION_ID")
	}
	if sid == "" {
		fmt.Fprint(deps.Stderr,
			"error: no manager session id. Pass --manager <your-session-id>.\n"+
				"note: Claude Code exports it as CLAUDE_CODE_SESSION_ID, so this default\n"+
				"      fires for any Bash a session runs.\n")
		return "", false
	}
	return sid, true
}

// liveSessions reads the session ids the registry currently holds. ok is false
// when the registry directory is absent — unknown, not "nothing is live".
func liveSessions(registryDir string) (map[string]bool, bool) {
	info, err := os.Stat(registryDir)
	if err != nil || !info.IsDir() {
		return nil, false
	}
	ids := map[string]bool{}
	paths, _ := filepath.Glob(filepath.Join(registryDir, "*.json"))
	for _, path := range paths {
		raw, err := os.ReadFile(path)
		if err != nil {
			continue
		}
		var data any
		if !decodeJSON(raw, &data) {
			continue
		}
		obj, ok := data.(map[string]any)
		if !ok {
			continue
		}
		sid := firstString(obj["sessionId"], obj["session_id"])
		if sid != "" {
			ids[sid] = true
		}
	}
	return ids, true
}

// decodeJSON decodes keeping numbers as json.Number, so a stored number keeps
// its Python type (`1` stays an int, `1.0` stays a float) through pyStr. It
// reports false on malformed input, including trailing data after the value —
// Python's json.load rejects that too.
func decodeJSON(raw []byte, out any) bool {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	if err := dec.Decode(out); err != nil {
		return false
	}
	var extra any
	return dec.Decode(&extra) == io.EOF
}

// claimsOf returns the store's claims map, repairing a missing or non-map one
// the way the Python's `data["claims"]` would only ever see a dict.
func claimsOf(data map[string]any) map[string]any {
	claims, ok := data["claims"].(map[string]any)
	if !ok {
		claims = map[string]any{}
		data["claims"] = claims
	}
	return claims
}

// firstString is the Python `data.get("sessionId") or data.get("session_id")`.
func firstString(values ...any) string {
	for _, v := range values {
		if s, ok := v.(string); ok && s != "" {
			return s
		}
	}
	return ""
}

// claimEntry is `entry = claims.get(session); if not isinstance(entry, dict):
// entry = None; if entry:` — a non-dict or an empty dict is falsy.
func claimEntry(raw any) (map[string]any, bool) {
	entry, ok := raw.(map[string]any)
	if !ok || len(entry) == 0 {
		return nil, false
	}
	return entry, true
}

// claimSince is `entry.get("claimed_at", "?")`.
func claimSince(entry map[string]any) string {
	if v, ok := entry["claimed_at"]; ok {
		return pyStr(v)
	}
	return "?"
}

// orQuestion is Python's `value or "?"`.
func orQuestion(v any) string {
	if !truthy(v) {
		return "?"
	}
	return pyStr(v)
}

// truthy is Python's truthiness for a JSON-decoded value.
func truthy(v any) bool {
	switch t := v.(type) {
	case nil:
		return false
	case bool:
		return t
	case string:
		return t != ""
	case json.Number:
		raw := t.String()
		if !strings.ContainsAny(raw, ".eE") {
			return raw != "0" && raw != "-0"
		}
		f, err := strconv.ParseFloat(raw, 64)
		if err != nil {
			return raw != ""
		}
		return f != 0
	case float64:
		return t != 0
	case map[string]any:
		return len(t) > 0
	case []any:
		return len(t) > 0
	default:
		return true
	}
}

// pyStr is Python's `"%s" % value` for the JSON-decoded shapes the store holds.
func pyStr(v any) string {
	switch t := v.(type) {
	case nil:
		return "None"
	case string:
		return t
	case bool:
		if t {
			return "True"
		}
		return "False"
	case json.Number:
		return pyNumber(t.String())
	case float64:
		return pyFloat(t)
	default:
		return fmt.Sprint(v)
	}
}

// pyNumber renders a JSON number the way Python's `%s` does: an integer literal
// stays an int (`1` → `1`), anything with a fraction or exponent is a float
// (`1.0` → `1.0`, `1.5` → `1.5`).
func pyNumber(raw string) string {
	if !strings.ContainsAny(raw, ".eE") {
		return raw
	}
	f, err := strconv.ParseFloat(raw, 64)
	if err != nil {
		return raw
	}
	return pyFloat(f)
}

// pyFloat is Python's str() of a float: exponent form below 1e-4 or from 1e16,
// otherwise a decimal form that always carries a decimal point.
func pyFloat(f float64) string {
	if math.IsNaN(f) || math.IsInf(f, 0) {
		return strconv.FormatFloat(f, 'g', -1, 64)
	}
	abs := math.Abs(f)
	if f != 0 && (abs < 1e-4 || abs >= 1e16) {
		return strconv.FormatFloat(f, 'g', -1, 64)
	}
	out := strconv.FormatFloat(f, 'f', -1, 64)
	if !strings.Contains(out, ".") {
		out += ".0"
	}
	return out
}

// normalise is `" ".join((text or "").split())`.
func normalise(text string) string {
	return strings.Join(strings.Fields(text), " ")
}

func nowString(deps Deps) string {
	return deps.Now().UTC().Format("2006-01-02T15:04:05Z")
}

// parseFlags accepts `--name value` and `--name=value` for the allowed names.
func parseFlags(ctx context.Context, args []string, allowed ...string) (map[string]string, error) {
	allowedSet := map[string]bool{}
	for _, name := range allowed {
		allowedSet[name] = true
	}
	out := map[string]string{}
	for i := 0; i < len(args); i++ {
		a := args[i]
		if !strings.HasPrefix(a, "--") {
			return nil, errors.Errorf(ctx, "unrecognized argument: %s", a)
		}
		name := strings.TrimPrefix(a, "--")
		value := ""
		if eq := strings.Index(name, "="); eq >= 0 {
			value = name[eq+1:]
			name = name[:eq]
		} else {
			if i+1 >= len(args) || strings.HasPrefix(args[i+1], "--") {
				return nil, errors.Errorf(ctx, "argument --%s: expected one argument", name)
			}
			i++
			value = args[i]
		}
		if !allowedSet[name] {
			return nil, errors.Errorf(ctx, "unrecognized argument: --%s", name)
		}
		out[name] = value
	}
	return out, nil
}

// readStore is the Python `_read`: an absent or malformed file reads as the
// empty store, and a non-dict `claims` does too. When the moved store does not
// exist yet, the pre-move store is read as a fallback so pre-move claims stay
// visible; writes always land at the moved path.
func readStore(path string) map[string]any {
	empty := map[string]any{"version": json.Number("1"), "claims": map[string]any{}}
	raw, err := os.ReadFile(path)
	if err != nil && os.IsNotExist(err) && path == defaultClaimsPath() {
		if legacy := legacyClaimsPath(); legacy != path {
			raw, err = os.ReadFile(legacy)
		}
	}
	if err != nil {
		return empty
	}
	var data any
	if !decodeJSON(raw, &data) {
		return empty
	}
	obj, ok := data.(map[string]any)
	if !ok {
		return empty
	}
	if _, ok := obj["claims"].(map[string]any); !ok {
		return empty
	}
	return obj
}

// writeStore replaces the store atomically in the Python's own shape
// (`json.dump(indent=2, sort_keys=True)` plus a trailing newline).
//
// The store directory is 0750 and the file 0600, matching `pkg.FileClaimStore`
// — the store carries session ids and notes, so it is not world-readable.
func writeStore(ctx context.Context, deps Deps, data map[string]any) error {
	dir := filepath.Dir(deps.ClaimsPath)
	if dir != "" {
		if err := os.MkdirAll(dir, 0o750); err != nil {
			return errors.Wrap(ctx, err, "create claims dir")
		}
	}
	tmp, err := os.CreateTemp(dir, filepath.Base(deps.ClaimsPath)+".tmp.*")
	if err != nil {
		return errors.Wrap(ctx, err, "create claims tmp")
	}
	tmpName := tmp.Name()
	var encoded bytes.Buffer
	enc := json.NewEncoder(&encoded)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	if err := enc.Encode(data); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpName)
		return errors.Wrap(ctx, err, "encode claims")
	}
	if _, err := tmp.Write(escapeNonASCII(encoded.Bytes())); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpName)
		return errors.Wrap(ctx, err, "write claims tmp")
	}
	// fsync before the rename: without it a crash can leave the replaced file
	// empty while the rename already happened — pkg.FileClaimStore syncs too.
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpName)
		return errors.Wrap(ctx, err, "sync claims tmp")
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpName)
		return errors.Wrap(ctx, err, "close claims tmp")
	}
	if err := os.Rename(tmpName, deps.ClaimsPath); err != nil {
		_ = os.Remove(tmpName)
		return errors.Wrap(ctx, err, "replace claims store")
	}
	return nil
}

// escapeNonASCII renders non-ASCII runes as \uXXXX escapes, the shape Python's
// `json.dump` (ensure_ascii=True) writes, so the store is byte-identical.
func escapeNonASCII(encoded []byte) []byte {
	var b strings.Builder
	b.Grow(len(encoded))
	for _, r := range string(encoded) {
		if r < 0x80 {
			b.WriteRune(r)
			continue
		}
		if r <= 0xFFFF {
			fmt.Fprintf(&b, `\u%04x`, r)
			continue
		}
		r -= 0x10000
		fmt.Fprintf(&b, `\u%04x\u%04x`, 0xD800+(r>>10), 0xDC00+(r&0x3FF))
	}
	return []byte(b.String())
}

// lockStore holds the store's sidecar flock across a read-modify-write.
func lockStore(ctx context.Context, claimsPath string) (func(), error) {
	lockPath := claimsPath + ".lock"
	if dir := filepath.Dir(lockPath); dir != "" {
		if err := os.MkdirAll(dir, 0o750); err != nil {
			return nil, errors.Wrap(ctx, err, "create lock dir")
		}
	}
	f, err := os.OpenFile(lockPath, os.O_CREATE|os.O_RDWR|os.O_APPEND, 0o600)
	if err != nil {
		return nil, errors.Wrap(ctx, err, "open claims lock")
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX); err != nil {
		_ = f.Close()
		return nil, errors.Wrap(ctx, err, "lock claims store")
	}
	return func() {
		_ = syscall.Flock(int(f.Fd()), syscall.LOCK_UN)
		_ = f.Close()
	}, nil
}

// homeDir is Python's `os.path.expanduser("~")`: $HOME first, then the passwd
// database (which is what expanduser falls back to when HOME is unset).
func homeDir() string {
	if home := os.Getenv("HOME"); home != "" {
		return home
	}
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		return home
	}
	if current, err := user.Current(); err == nil {
		return current.HomeDir
	}
	return ""
}
