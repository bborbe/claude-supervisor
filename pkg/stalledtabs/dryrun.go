// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package stalledtabs

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/bborbe/claude-supervisor/pkg/sessionidentity"
	"github.com/bborbe/claude-supervisor/pkg/statehome"
)

// Refusal tokens the dry-run probe prints, matching `scripts/restart-worker.py`.
const (
	dryRunUnknownSessionID = "unknown-session-id"
	dryRunAmbiguousPID     = "ambiguous-pid"
	dryRunBusyTarget       = "busy-target"
	dryRunHeldSession      = "held-session"
	dryRunCannotTell       = "cannot-tell"
	dryRunWouldRestart     = "would-restart"
)

// DryRunRefusal is the exported form of dryRunRefusal, shared with
// `claude-wrapper restart-worker` — the Go home of `scripts/restart-worker.py
// <session-id> --dry-run`: the guard probe that prints the refusal token (or
// `would-restart`) and signals nothing. It returns the stdout text and the exit code the
// script would have produced.
func DryRunRefusal(ctx context.Context, sessionID string) (string, int) {
	return dryRunRefusal(ctx, sessionID)
}

// dryRunRefusal is the Go home of `restart-worker.py <session_id> --reason lapse --dry-run`:
// the guard probe that prints the refusal token (or `would-restart`) and signals nothing.
// It returns the stdout text and the exit code the script would have produced.
func dryRunRefusal(ctx context.Context, sessionID string) (string, int) {
	if ctx.Err() != nil {
		return dryRunRefuse(dryRunCannotTell, "the guard was cancelled"), 1
	}
	entries, ok := sessionidentity.NewRegistry("").ReadEntries()
	if !ok {
		return dryRunRefuse(dryRunCannotTell, "the registry is unreadable"), 1
	}
	target, token := resolveOwnedTarget(ctx, entries, sessionID)
	switch token {
	case dryRunUnknownSessionID:
		return dryRunRefuse(dryRunUnknownSessionID, "the registry does not list the id"), 1
	case dryRunAmbiguousPID:
		return dryRunRefuse(dryRunAmbiguousPID, "two live records claim the id"), 1
	case dryRunCannotTell:
		return dryRunRefuse(dryRunCannotTell, "the guard was cancelled"), 1
	}
	status := recordStatus(target.data)
	if status != "" && status != "idle" {
		return dryRunRefuse(dryRunBusyTarget, "the target is mid-turn (status "+status+")"), 1
	}
	if reason := heldReason(sessionID); reason != "" {
		return dryRunRefuse(dryRunHeldSession, "held: "+reason), 1
	}
	return dryRunWouldRestart + "\n", 0
}

// dryRunRefuse renders the script's refusal shape: the token line, then the sentence.
func dryRunRefuse(reason, detail string) string {
	return fmt.Sprintf("%s\n❌ %s: %s\n", reason, reason, detail)
}

// resolvedTarget is the one registry record that owns a session id.
type resolvedTarget struct {
	path string
	data map[string]any
}

// resolveOwnedTarget mirrors `restart-worker.py`'s `resolve_owned_target`: several entries
// for one id resolve to the only live pid, or to the one live descendant, and refuse
// ambiguous-pid otherwise.
func resolveOwnedTarget(
	ctx context.Context, entries []sessionidentity.Record, sid string,
) (resolvedTarget, string) {
	matches := make([]sessionidentity.Record, 0, 1)
	for _, entry := range entries {
		if ctx.Err() != nil {
			return resolvedTarget{}, dryRunCannotTell
		}
		if sessionIDOf(entry.Data) == sid {
			matches = append(matches, entry)
		}
	}
	if len(matches) == 0 {
		return resolvedTarget{}, dryRunUnknownSessionID
	}
	if len(matches) == 1 {
		return resolvedTarget{path: matches[0].Path, data: matches[0].Data}, ""
	}
	live := make([]sessionidentity.Record, 0, len(matches))
	for _, match := range matches {
		if ctx.Err() != nil {
			return resolvedTarget{}, dryRunCannotTell
		}
		if pidAliveFn(match.Data["pid"]) {
			live = append(live, match)
		}
	}
	if len(live) == 1 {
		return resolvedTarget{path: live[0].Path, data: live[0].Data}, ""
	}
	if len(live) < 2 {
		return resolvedTarget{}, dryRunAmbiguousPID
	}
	ancestors := map[string]bool{}
	for _, rec := range live {
		for _, other := range live {
			if ctx.Err() != nil {
				return resolvedTarget{}, dryRunCannotTell
			}
			if other.Path == rec.Path {
				continue
			}
			if isAncestor(ctx, pidOf(rec.Data), pidOf(other.Data)) {
				ancestors[rec.Path] = true
			}
		}
	}
	descendants := make([]sessionidentity.Record, 0, len(live))
	for _, rec := range live {
		if ctx.Err() != nil {
			return resolvedTarget{}, dryRunCannotTell
		}
		if !ancestors[rec.Path] {
			descendants = append(descendants, rec)
		}
	}
	if len(descendants) == 1 {
		return resolvedTarget{path: descendants[0].Path, data: descendants[0].Data}, ""
	}
	return resolvedTarget{}, dryRunAmbiguousPID
}

// sessionIDOf reads a record's sessionId as a string, or "".
func sessionIDOf(data map[string]any) string {
	value, _ := data["sessionId"].(string)
	return value
}

// pidOf reads a record's pid as an int, or 0.
func pidOf(data map[string]any) int {
	pid, _ := pidInt(data["pid"])
	return pid
}

// pidAliveFn reports whether a pid is alive; a package variable so a test can make the
// liveness check deterministic.
var pidAliveFn = pidAlive

// pidAlive reports whether pid names a running process. EPERM is a live process this user
// does not own; folding it into "dead" would make a sibling user's session look gone.
func pidAlive(value any) bool {
	pid, ok := pidInt(value)
	if !ok || pid <= 0 {
		return false
	}
	err := syscall.Kill(pid, 0)
	if err == nil {
		return true
	}
	return err == syscall.EPERM
}

// pidInt accepts a JSON integer pid (a bool or fractional number is not one).
func pidInt(value any) (int, bool) {
	number, ok := value.(float64)
	if !ok {
		return 0, false
	}
	if number != math.Trunc(number) || number > math.MaxInt32 || number < math.MinInt32 {
		return 0, false
	}
	return int(number), true
}

// parentPidFn reads pid's parent; a package variable so a test can make the
// process-tree walk deterministic.
var parentPidFn = parentPid

// parentPid returns pid's parent, 0 when the query reported none, or 0 when unreadable.
func parentPid(ctx context.Context, pid int) int {
	if ctx.Err() != nil {
		return 0
	}
	runCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	out, err := exec.CommandContext(runCtx, "ps", "-o", "ppid=", "-p", strconv.Itoa(pid)).Output()
	if err != nil {
		return 0
	}
	text := strings.TrimSpace(string(out))
	if text == "" {
		return 0
	}
	parent, err := strconv.Atoi(text)
	if err != nil {
		return 0
	}
	return parent
}

// isAncestor reports whether ancestorPid sits anywhere above descendantPid.
func isAncestor(ctx context.Context, ancestorPid, descendantPid int) bool {
	seen := map[int]bool{}
	pid := parentPidFn(ctx, descendantPid)
	for pid > 1 && !seen[pid] {
		if ctx.Err() != nil {
			return false
		}
		if pid == ancestorPid {
			return true
		}
		seen[pid] = true
		pid = parentPidFn(ctx, pid)
	}
	return false
}

// recordStatus reads the record's status, trimmed, or "" when absent.
func recordStatus(data map[string]any) string {
	raw, ok := data["status"]
	if !ok || raw == nil {
		return ""
	}
	switch typed := raw.(type) {
	case string:
		return strings.TrimSpace(typed)
	case bool:
		if !typed {
			return ""
		}
		return strings.TrimSpace(strconv.FormatBool(typed))
	case float64:
		if typed == 0 {
			return ""
		}
		return strings.TrimSpace(strconv.FormatFloat(typed, 'g', -1, 64))
	}
	return strings.TrimSpace(fmt.Sprint(raw))
}

// HoldStorePath is the operator's session-holds JSON, shared with
// `claude-wrapper restart-worker --held-reason`: `SUPERVISOR_SESSION_HOLDS` when set
// (non-empty), else the moved `$XDG_STATE_HOME/claude-supervisor/session-holds.json`
// when it exists, else the pre-move `~/.claude/state/session-holds.json` legacy store
// (so an operator hold set before the move is not read as "not held"), else the moved
// path.
func HoldStorePath() string {
	if path, set := os.LookupEnv("SUPERVISOR_SESSION_HOLDS"); set && path != "" {
		return expandHomePath(path)
	}
	return defaultHoldsReadPath()
}

// expandHomePath expands a leading `~` the way Python's os.path.expanduser does.
func expandHomePath(path string) string {
	if path == "~" {
		return homeDir()
	}
	if strings.HasPrefix(path, "~/") {
		return filepath.Join(homeDir(), path[2:])
	}
	return path
}

// defaultHoldsReadPath resolves the hold store the dry-run probe reads: the
// moved `$XDG_STATE_HOME/claude-supervisor/session-holds.json` when it exists,
// else the pre-move `~/.claude/state/session-holds.json`, else the moved path.
func defaultHoldsReadPath() string {
	current := statehome.ServiceStateDir("session-holds.json")
	if current == "" {
		return filepath.Join(homeDir(), ".claude", "state", "session-holds.json")
	}
	if _, err := os.Stat(current); err == nil {
		return current
	}
	legacy := filepath.Join(homeDir(), ".claude", "state", "session-holds.json")
	if _, err := os.Stat(legacy); err == nil {
		return legacy
	}
	return current
}

// heldReason reads the hold's reason for sessionID from the holds store, or "" when the
// session is not held. A missing or corrupt store reads as nothing held, matching the
// script's fail-open direction.
func heldReason(sessionID string) string {
	if sessionID == "" {
		return ""
	}
	path := HoldStorePath()
	if path == "" {
		return ""
	}
	body, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	var doc map[string]any
	if json.Unmarshal(body, &doc) != nil {
		return ""
	}
	holds, ok := doc["holds"].(map[string]any)
	if !ok {
		return ""
	}
	entry, ok := holds[sessionID].(map[string]any)
	if !ok {
		return ""
	}
	if reason, ok := entry["reason"]; ok && reason != nil {
		switch typed := reason.(type) {
		case string:
			if typed != "" {
				return typed
			}
		case bool:
			if typed {
				return "true"
			}
		case float64:
			if typed != 0 {
				return strconv.FormatFloat(typed, 'g', -1, 64)
			}
		}
	}
	return "held"
}
