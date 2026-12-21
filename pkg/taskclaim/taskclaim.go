// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

// Package taskclaim is the task-claim ledger: which live manager has claimed which
// approved task, and which worker session runs it.
//
// Three properties are load-bearing and are why this is a port rather than a rewrite:
//
//   - **Keyed on `<vault>/<task>`, never on the manager and never on the round.** The
//     task is the thing claimed; a manager-keyed store could not answer "is this task
//     already claimed" without scanning every manager, and a round-keyed one would
//     forget a claim the moment the round ended.
//   - **`claim` moves the assignee in the same invocation and rolls the ledger entry
//     back when that write fails.** A claim whose assignee never moved is a record of
//     work that did not happen. The order is ledger-then-assignee because the reverse
//     is worse: an assignee that moved with no record cannot be told from a hand-edit.
//   - **An unreadable ledger is UNKNOWN, never "no claims".** An absent file is the
//     empty ledger; a file that exists and does not parse is a broken instrument, and
//     every verb refuses rather than reporting a clean sweep it could not perform.
//
// Exit codes are a contract: 0 the verb ran and wrote (or found nothing to write),
// 2 refused or a read failed.
package taskclaim

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"syscall"
	"time"

	"github.com/bborbe/claude-supervisor/pkg/statehome"
)

// Refused is the exit code for a refusal or an unreadable read.
const Refused = 2

// LedgerEnv names the ledger path, matching the Python's override.
const LedgerEnv = "SUPERVISOR_TASK_CLAIMS"

// VaultCLIEnv names the vault-cli binary, matching the Python's override.
const VaultCLIEnv = "SUPERVISOR_VAULT_CLI"

// Deps are the two instruments the ownership rule and the assignee write rest on.
type Deps struct {
	// ManagerFor answers "which live manager owns this goal" — the one ownership
	// rule. ok=false means UNKNOWN (an unreadable fleet), which refuses the claim
	// rather than treating it as "no manager".
	ManagerFor func(goal, vault string) (manager string, ok bool, detail string)
	// SetAssignee runs `vault-cli task set <task> assignee <manager>` and returns
	// its exit code.
	SetAssignee func(vault, task, manager string) (code int, detail string)
	// Now returns the claim timestamp; injected so a capture is deterministic.
	Now func() string
}

// Ledger is the file's shape. Claims is keyed by `vault/task`.
type Ledger struct {
	Version int                       `json:"version"`
	Claims  map[string]map[string]any `json:"claims"`
}

// LedgerReadError is a ledger that exists and cannot be read as a claims map.
type LedgerReadError struct {
	Detail string
}

// Error renders the Python's message shape.
func (e LedgerReadError) Error() string { return e.Detail }

// Key is the ledger key for one task: the vault's basename, then the task's own
// whitespace-collapsed name. A vault PATH and a vault NAME must key the same entry,
// or a claim written from one form is invisible to a read from the other.
func Key(vault, task string) string {
	trimmed := strings.TrimRight(vault, "/")
	name := filepath.Base(trimmed)
	if name == "." || name == "/" || name == "" {
		name = trimmed
	}
	return name + "/" + strings.Join(strings.Fields(task), " ")
}

// legacyLedgerPath is the pre-move ledger (`~/.claude/state/task-claims.json`), read
// as a fallback when the moved ledger does not exist yet. Empty on an explicit override.
func legacyLedgerPath() string {
	if os.Getenv(LedgerEnv) != "" {
		return ""
	}
	home, err := statehome.HomeDir()
	if err != nil || home == "" {
		return ""
	}
	return filepath.Join(home, ".claude", "state", "task-claims.json")
}

// Read loads the ledger. An absent file is the empty ledger; a file that exists and
// does not parse is a LedgerReadError — never an empty map. When the moved ledger does
// not exist yet the pre-move ledger is read instead, so pre-move claims stay visible.
func Read(path string) (*Ledger, error) {
	if path == serviceStateDir("task-claims.json") {
		if legacy := legacyLedgerPath(); legacy != "" {
			if _, statErr := os.Stat(path); os.IsNotExist(statErr) {
				if _, lerr := os.Stat(legacy); lerr == nil {
					path = legacy
				}
			}
		}
	}
	body, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return &Ledger{Version: 1, Claims: map[string]map[string]any{}}, nil
		}
		return nil, LedgerReadError{Detail: fmt.Sprintf("cannot read %s: %v", path, err)}
	}
	var raw any
	if err := json.Unmarshal(body, &raw); err != nil {
		return nil, LedgerReadError{Detail: fmt.Sprintf("cannot read %s: %v", path, err)}
	}
	object, ok := raw.(map[string]any)
	if !ok {
		return nil, LedgerReadError{Detail: fmt.Sprintf("%s is not a claims map", path)}
	}
	claimsRaw, ok := object["claims"].(map[string]any)
	if !ok {
		return nil, LedgerReadError{Detail: fmt.Sprintf("%s is not a claims map", path)}
	}
	claims := map[string]map[string]any{}
	for key, value := range claimsRaw {
		entry, isObject := value.(map[string]any)
		if !isObject {
			// A malformed entry is kept as an empty map so `list` can render it
			// rather than dropping it — the Python prints "(malformed entry)".
			entry = map[string]any{"__malformed__": value}
		}
		claims[key] = entry
	}
	return &Ledger{Version: 1, Claims: claims}, nil
}

// Write replaces the ledger atomically at 0600, keys sorted and indent 2 — the
// Python's `json.dump(..., indent=2, sort_keys=True)` plus one trailing newline.
func Write(path string, ledger *Ledger) error {
	if parent := filepath.Dir(path); parent != "" && parent != "." {
		if err := os.MkdirAll(parent, 0o700); err != nil {
			return err
		}
	}
	encoded, err := json.MarshalIndent(ledger, "", "  ")
	if err != nil {
		return err
	}
	temporary := fmt.Sprintf("%s.tmp.%d", path, os.Getpid())
	handle, err := os.OpenFile(temporary, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	if _, err := handle.Write(append(encoded, '\n')); err != nil {
		_ = handle.Close()
		return err
	}
	if err := handle.Close(); err != nil {
		return err
	}
	return os.Rename(temporary, path)
}

// locked runs one read-modify-write under an exclusive sidecar lock, the way the
// Python's `Locked` does: two rounds race here, and the loser must re-read.
func locked(path string, body func() error) error {
	if parent := filepath.Dir(path); parent != "" && parent != "." {
		if err := os.MkdirAll(parent, 0o700); err != nil {
			return err
		}
	}
	handle, err := os.OpenFile(path+".lock", os.O_RDWR|os.O_CREATE, 0o600)
	if err != nil {
		return err
	}
	defer func() { _ = handle.Close() }()
	if err := syscall.Flock(int(handle.Fd()), syscall.LOCK_EX); err != nil {
		return err
	}
	defer func() { _ = syscall.Flock(int(handle.Fd()), syscall.LOCK_UN) }()
	return body()
}

// serviceStateDir is this service's own state root for name, honouring XDG_STATE_HOME
// exactly as the Python script does.
func serviceStateDir(name string) string {
	return statehome.ServiceStateDir(name)
}

// Run is `task-claim claim|start|release|list …`.
func Run(argv []string, out, errOut io.Writer, ledgerPath string, deps Deps) int {
	if ledgerPath == "" {
		ledgerPath = os.Getenv(LedgerEnv)
	}
	if ledgerPath == "" {
		ledgerPath = serviceStateDir("task-claims.json")
		if ledgerPath == "" {
			fmt.Fprintf(errOut, "refused: cannot resolve the ledger path\n")
			return Refused
		}
	}
	if len(argv) == 0 {
		fmt.Fprintln(errOut, "the following arguments are required: command")
		return Refused
	}
	verb := argv[0]
	flags := parseFlags(argv[1:])

	// ⚠️ argparse refuses a missing required flag with exit 2 before the verb runs.
	// Without this a `claim` missing `--vault` would key an empty vault and write a
	// claim against nothing — the fixture cannot see it because every captured case
	// carries its flags.
	if missing := missingRequired(verb, flags); missing != "" {
		fmt.Fprintf(errOut, "the following arguments are required: %s\n", missing)
		return Refused
	}

	var code int
	switch verb {
	case "claim":
		code = claim(flags, out, errOut, ledgerPath, deps)
	case "start":
		code = start(flags, out, errOut, ledgerPath)
	case "release":
		code = release(flags, out, errOut, ledgerPath)
	case "list":
		code = list(flags, out, errOut, ledgerPath)
	default:
		fmt.Fprintf(errOut, "invalid choice: %q\n", verb)
		return Refused
	}
	if code == Refused {
		return Refused
	}
	return code
}

// claim implements the verb whose rollback branch is the reason this package exists.
func claim(flags map[string]string, out, errOut io.Writer, ledgerPath string, deps Deps) int {
	key := Key(flags["vault"], flags["task"])
	manager := strings.Join(strings.Fields(flags["manager"]), " ")
	if manager == "" {
		fmt.Fprintln(errOut, "error: --manager is empty; a claim names its manager")
		return Refused
	}

	owner, ok, detail := deps.ManagerFor(flags["goal"], flags["vault"])
	if !ok {
		fmt.Fprintf(errOut, "refused %s: %s\n", key, detail)
		return Refused
	}
	if owner == "" {
		// ⚠️ Single quotes, not `%q`: the Python's `%r` renders a string as 'A Goal',
		// and consumers parse these messages.
		fmt.Fprintf(errOut, "refused %s: goal '%s' resolves no live manager\n", key, flags["goal"])
		return Refused
	}
	if owner != manager {
		fmt.Fprintf(errOut, "refused %s: goal '%s' is owned by '%s', not '%s'\n", key, flags["goal"], owner, manager)
		return Refused
	}

	written := map[string]any{
		"vault":              flags["vault"],
		"task":               flags["task"],
		"key":                key,
		"manager":            manager,
		"manager_session_id": nullable(sessionID(flags["manager-session-id"])),
		"claimed_at":         deps.Now(),
		"goal":               flags["goal"],
		"round":              flags["round"],
		"worker_session_id":  nil,
	}
	tookOver := ""
	writeErr := locked(ledgerPath, func() error {
		ledger, err := Read(ledgerPath)
		if err != nil {
			return err
		}
		entry, exists := ledger.Claims[key]
		if exists && entry["manager"] != nil && fmt.Sprint(entry["manager"]) != manager {
			tookOver = fmt.Sprint(entry["manager"])
		}
		if exists {
			if worker, present := entry["worker_session_id"]; present {
				written["worker_session_id"] = worker
			}
		}
		ledger.Claims[key] = written
		return Write(ledgerPath, ledger)
	})
	if writeErr != nil {
		fmt.Fprintf(errOut, "refused: %v (UNKNOWN, not empty)\n", writeErr)
		return Refused
	}

	code, detail := deps.SetAssignee(flags["vault"], flags["task"], manager)
	if code != 0 {
		// The vault never moved, so the ledger entry would record work that did not
		// happen. Roll it back — but only while it is still OUR entry: another round
		// may have claimed the same task in between, and popping blindly would delete
		// their live claim.
		_ = locked(ledgerPath, func() error {
			ledger, err := Read(ledgerPath)
			if err != nil {
				return err
			}
			if sameEntry(ledger.Claims[key], written) {
				delete(ledger.Claims, key)
				return Write(ledgerPath, ledger)
			}
			return nil
		})
		fmt.Fprintf(errOut, "refused %s: vault-cli task set exited %d: %s\n", key, code, detail)
		return Refused
	}

	if tookOver != "" {
		fmt.Fprintf(out, "claimed %s (manager %s, took over from %s, round %s)\n",
			key, manager, tookOver, flags["round"])
		return 0
	}
	fmt.Fprintf(out, "claimed %s (manager %s, round %s)\n", key, manager, flags["round"])
	return 0
}

// start records the worker session that runs a claimed task.
func start(flags map[string]string, out, errOut io.Writer, ledgerPath string) int {
	key := Key(flags["vault"], flags["task"])
	err := locked(ledgerPath, func() error {
		ledger, err := Read(ledgerPath)
		if err != nil {
			return err
		}
		entry, exists := ledger.Claims[key]
		if !exists {
			return errNoClaim{}
		}
		entry["worker_session_id"] = flags["worker-session-id"]
		return Write(ledgerPath, ledger)
	})
	if err != nil {
		if _, isNoClaim := err.(errNoClaim); isNoClaim {
			fmt.Fprintf(errOut, "refused %s: no claim to start\n", key)
			return Refused
		}
		fmt.Fprintf(errOut, "refused: %v (UNKNOWN, not empty)\n", err)
		return Refused
	}
	fmt.Fprintf(out, "started %s (worker %s)\n", key, flags["worker-session-id"])
	return 0
}

// release drops a claim; an absent claim is not an error.
func release(flags map[string]string, out, errOut io.Writer, ledgerPath string) int {
	key := Key(flags["vault"], flags["task"])
	holder := ""
	err := locked(ledgerPath, func() error {
		ledger, err := Read(ledgerPath)
		if err != nil {
			return err
		}
		entry, exists := ledger.Claims[key]
		if !exists {
			return nil
		}
		holder = fmt.Sprint(entry["manager"])
		delete(ledger.Claims, key)
		return Write(ledgerPath, ledger)
	})
	if err != nil {
		fmt.Fprintf(errOut, "refused: %v (UNKNOWN, not empty)\n", err)
		return Refused
	}
	if holder == "" {
		fmt.Fprintf(out, "no claim for %s\n", key)
		return 0
	}
	fmt.Fprintf(out, "released %s (was held by %s)\n", key, holder)
	return 0
}

// list renders every claim.
func list(flags map[string]string, out, errOut io.Writer, ledgerPath string) int {
	ledger, err := Read(ledgerPath)
	if err != nil {
		fmt.Fprintf(errOut, "refused: %v (UNKNOWN, not empty)\n", err)
		return Refused
	}
	if _, wantsJSON := flags["json"]; wantsJSON {
		payload := map[string]any{"count": len(ledger.Claims), "claims": ledger.Claims}
		encoded, err := json.MarshalIndent(payload, "", "  ")
		if err != nil {
			fmt.Fprintf(errOut, "refused: %v\n", err)
			return Refused
		}
		fmt.Fprintln(out, string(encoded))
		return 0
	}
	if len(ledger.Claims) == 0 {
		fmt.Fprintln(out, "task-claims: no claims")
		return 0
	}
	fmt.Fprintf(out, "task-claims: %d claim(s)\n", len(ledger.Claims))
	keys := make([]string, 0, len(ledger.Claims))
	for key := range ledger.Claims {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	for _, key := range keys {
		entry := ledger.Claims[key]
		if _, malformed := entry["__malformed__"]; malformed {
			fmt.Fprintf(out, "  %-48s  (malformed entry)\n", key)
			continue
		}
		worker := fmt.Sprint(entry["worker_session_id"])
		if entry["worker_session_id"] == nil {
			worker = "-"
		}
		fmt.Fprintf(out, "  %-48s  manager=%v  worker=%s  round=%v  %v\n",
			key, valueOr(entry["manager"], "?"), worker,
			valueOr(entry["round"], "?"), valueOr(entry["claimed_at"], "?"))
	}
	return 0
}

// errNoClaim marks the "no claim to start" refusal without a sentinel string match.
type errNoClaim struct{}

// Error renders the internal marker; it never reaches a caller.
func (errNoClaim) Error() string { return "no claim" }

// sameEntry reports whether two ledger entries carry the same fields, which is how
// the rollback decides the entry is still ours.
func sameEntry(left, right map[string]any) bool {
	if len(left) != len(right) {
		return false
	}
	for key, value := range left {
		other, present := right[key]
		if !present || fmt.Sprint(other) != fmt.Sprint(value) {
			return false
		}
	}
	return true
}

// valueOr renders a JSON value, or the fallback when it is absent.
func valueOr(value any, fallback string) any {
	if value == nil {
		return fallback
	}
	return value
}

// sessionID is the Python's `_session_id()`: the flag, then the two environment
// variables it falls back to.
//
// ⚠️ **Dropping this fallback is not cosmetic.** A claim written without an explicit
// `--manager-session-id` would record `null` provenance for a manager that is
// running under `CLAUDE_CODE_SESSION_ID` — the field the cohort read joins on, so a
// null there is a claim nobody can attribute.
func sessionID(flagValue string) string {
	if flagValue != "" {
		return flagValue
	}
	if fromEnv := os.Getenv("CLAUDE_CODE_SESSION_ID"); fromEnv != "" {
		return fromEnv
	}
	return os.Getenv("CLAUDE_SESSION_ID")
}

// nullable renders an empty flag as JSON null, matching the Python's `None`.
func nullable(value string) any {
	if value == "" {
		return nil
	}
	return value
}

// requiredFlags is argparse's `required=True` set per verb.
var requiredFlags = map[string][]string{
	"claim":   {"vault", "task", "manager", "goal", "round"},
	"start":   {"vault", "task", "worker-session-id"},
	"release": {"vault", "task"},
	"list":    {},
}

// missingRequired returns the first required flag the verb did not receive.
func missingRequired(verb string, flags map[string]string) string {
	for _, name := range requiredFlags[verb] {
		if flags[name] == "" {
			return "--" + name
		}
	}
	return ""
}

// parseFlags reads `--name value`, `--name=value` and the bare `--json` into a map.
func parseFlags(argv []string) map[string]string {
	flags := map[string]string{}
	for index := 0; index < len(argv); index++ {
		arg := argv[index]
		if !strings.HasPrefix(arg, "--") {
			continue
		}
		name := strings.TrimPrefix(arg, "--")
		// argparse accepts the `--name=value` form; a parser that only splits on the
		// following word would treat the whole token as a flag name and drop the value.
		if equals := strings.Index(name, "="); equals >= 0 {
			flags[name[:equals]] = name[equals+1:]
			continue
		}
		if index+1 < len(argv) && !strings.HasPrefix(argv[index+1], "--") {
			flags[name] = argv[index+1]
			index++
			continue
		}
		flags[name] = ""
	}
	return flags
}

// NowUTC is the default claim timestamp: RFC3339 seconds, the Python's `now()`.
func NowUTC() string {
	return time.Now().UTC().Format("2006-01-02T15:04:05Z")
}
