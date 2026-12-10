// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/bborbe/errors"
)

// PreToolUse guard: refuse a hand-run `wezterm cli spawn` that breaks the role rules.
// A faithful port of `scripts/spawn-route-guard.py`.
//
// The wrapper owns every open decision (`POST /api/1.0/open` and the `open_rows` MCP
// tool). This hook is the backstop for a session that hand-rolls a spawn anyway — the
// shape that produced 13 agent rows as tabs in the Hold window on 2026-11-18.
//
// Two arms, both on `Bash` calls carrying `wezterm cli spawn`:
//
//  1. `--resume <sid>` where that session's task says `role: agent`. Matrix Rule 2: an
//     agent never opens a tab, whatever its stored `mode:` says.
//  2. `--window-id N` where N is the role map's `Hold.window_id`. Hold is the operator's
//     parking lot; a spawn into it holds a spawn-cap slot while doing no work.
//
// Fail-open on every error. A guard that failed closed on a parse error would block every
// Bash call in every session that loads this plugin, and the endpoint is the real
// enforcement — this only catches the hand-run path.
//
// Kill switch: SUPERVISOR_SPAWN_ROUTE_GUARD=off.

// spawnRouteGuardOpenEndpoint is the route the denial text tells the caller to use.
const spawnRouteGuardOpenEndpoint = "POST http://127.0.0.1:18090/api/1.0/open"

const (
	// spawnRouteGuardRecordCapBytes and spawnRouteGuardRecordKeep bound the per-session
	// record. This hook fires on EVERY Bash tool call fleet-wide, so an unbounded append
	// is a slow disk leak — the sibling `manager-menu-guard` bounds its own record the
	// same way, and `hooks/hooks.json` documents the bound as required.
	spawnRouteGuardRecordCapBytes = 262144
	spawnRouteGuardRecordKeep     = 200

	// spawnRouteGuardHeadChars is how much of a task page the role scan reads. The hook
	// has 5 s, so it reads the frontmatter region only and never a whole page.
	spawnRouteGuardHeadChars = 4000
)

// spawnRouteGuardTaskDirs are the vault dirs that may hold a task or goal page. Both
// numbering schemes are listed because the vaults did not renumber together.
var spawnRouteGuardTaskDirs = []string{"25 Tasks", "24 Tasks", "23 Goals", "24 Goals"}

var (
	spawnRouteGuardSpawnPattern  = regexp.MustCompile(`wezterm[[:space:]]+cli[[:space:]]+spawn`)
	spawnRouteGuardWindowPattern = regexp.MustCompile(`--window-id[\s=]+([0-9]+)`)
	spawnRouteGuardResumePattern = regexp.MustCompile(`--resume[\s=]+([0-9a-fA-F-]{8,})`)
)

// SpawnRouteGuardConfig is the environment the guard reads. Every path is a field so a
// test can point the guard at a fixture tree instead of the operator's home directory.
type SpawnRouteGuardConfig struct {
	// KillSwitch is SUPERVISOR_SPAWN_ROUTE_GUARD; the literal "off" disables the guard.
	KillSwitch string
	// SessionID is CLAUDE_CODE_SESSION_ID, the fallback when the payload carries none.
	SessionID string
	// StateDir holds one `<session>.jsonl` per session.
	StateDir string
	// RoleMapPath is the wezterm role map holding `Hold.window_id`.
	RoleMapPath string
	// VaultRoot holds one directory per registered vault.
	VaultRoot string
	// Now is the record's clock; nil means time.Now.
	Now func() time.Time
}

// The environment binding lives in `main`, not here: this package takes every path as a
// field so a test points it at a fixture tree, and the one place the process reads its own
// environment is the entry point that builds the struct.

// spawnRouteGuardInput is the hook payload, modelled to the fields the guard reads.
type spawnRouteGuardInput struct {
	SessionID string `json:"session_id"`
	ToolName  string `json:"tool_name"`
	ToolInput struct {
		Command string `json:"command"`
	} `json:"tool_input"`
}

// RunSpawnRouteGuard reads one hook payload from stdin and returns the hook's exit code:
// 0 to allow, 2 to deny.
func RunSpawnRouteGuard(
	ctx context.Context,
	cfg SpawnRouteGuardConfig,
	stdin io.Reader,
	stderr io.Writer,
) int {
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	if cfg.KillSwitch == "off" {
		sessionID := cfg.SessionID
		spawnRouteGuardRecord(cfg, &sessionID, "allow", "kill-switch")
		return 0
	}
	data, err := io.ReadAll(stdin)
	if err != nil {
		return 0
	}
	var input spawnRouteGuardInput
	if err := json.Unmarshal(data, &input); err != nil {
		return 0
	}
	if input.ToolName != "Bash" {
		return 0
	}
	sessionID := input.SessionID
	if sessionID == "" {
		sessionID = cfg.SessionID
	}
	var recorded *string
	if sessionID != "" {
		recorded = &sessionID
	}
	decision, reason := SpawnRouteGuardVerdict(ctx, cfg, input.ToolInput.Command)
	spawnRouteGuardRecord(cfg, recorded, decision, reason)
	if decision != "deny" {
		return 0
	}
	_, _ = io.WriteString(stderr, spawnRouteGuardDenialText(reason))
	return 2
}

// SpawnRouteGuardVerdict returns the guard's decision and its reason. "deny" only when an
// arm actually fires; every unreadable input allows, exactly as the Python did.
func SpawnRouteGuardVerdict(
	ctx context.Context,
	cfg SpawnRouteGuardConfig,
	command string,
) (string, string) {
	if !spawnRouteGuardSpawnPattern.MatchString(command) {
		return "allow", "not-a-spawn"
	}
	if match := spawnRouteGuardWindowPattern.FindStringSubmatch(command); match != nil {
		if hold, err := spawnRouteGuardHoldWindowID(ctx, cfg.RoleMapPath); err == nil && hold != nil {
			if window, convErr := strconv.Atoi(match[1]); convErr == nil && window == *hold {
				return "deny", fmt.Sprintf("hold-window:%d", *hold)
			}
		}
	}
	if match := spawnRouteGuardResumePattern.FindStringSubmatch(command); match != nil {
		role, claimed := spawnRouteGuardRoleForSession(ctx, cfg.VaultRoot, match[1])
		if claimed && role == "agent" {
			return "deny", fmt.Sprintf("agent-tab:%s", spawnRouteGuardPrefix8(match[1]))
		}
	}
	return "allow", "no-arm-fired"
}

// spawnRouteGuardPrefix8 is the first eight characters of an id, for the record's reason.
func spawnRouteGuardPrefix8(id string) string {
	if len(id) <= 8 {
		return id
	}
	return id[:8]
}

// spawnRouteGuardDenialText is the message printed to stderr on a deny. It is kept
// byte-identical to the Python: other rules quote it, and it names the incident.
func spawnRouteGuardDenialText(reason string) string {
	detail := "role: agent never opens a tab — role × mode matrix Rule 2 — whatever the " +
		"row's stored mode: says"
	if strings.HasPrefix(reason, "hold-window") {
		detail = "the role map's Hold window is the operator's parking lot; a spawn into it " +
			"holds a spawn-cap slot while doing no work"
	}
	return fmt.Sprintf(
		"Refused: %s.\n"+
			"Route the open through the wrapper instead: %s\n"+
			"(or the `open_rows` MCP tool). It resolves role→mode, runs the answer-path "+
			"probe and picks the window; a hand-run `wezterm cli spawn` is the shape that "+
			"opened 13 agent rows into Hold on 2026-11-18.\n",
		detail, spawnRouteGuardOpenEndpoint,
	)
}

// spawnRouteGuardHoldWindowID returns the role map's `Hold.window_id`, or nil when the
// map or the key is absent. A missing map is not a violation — the caller allows.
func spawnRouteGuardHoldWindowID(ctx context.Context, path string) (*int, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var doc map[string]json.RawMessage
	if err := json.Unmarshal(data, &doc); err != nil {
		return nil, err
	}
	holdRaw, found := doc["Hold"]
	if !found {
		return nil, nil
	}
	var hold map[string]json.RawMessage
	if err := json.Unmarshal(holdRaw, &hold); err != nil {
		return nil, err
	}
	valueRaw, found := hold["window_id"]
	if !found {
		return nil, nil
	}
	if strings.TrimSpace(string(valueRaw)) == "null" {
		return nil, nil
	}
	var number float64
	if err := json.Unmarshal(valueRaw, &number); err == nil {
		value := int(number)
		return &value, nil
	}
	var text string
	if err := json.Unmarshal(valueRaw, &text); err == nil {
		value, convErr := strconv.Atoi(strings.TrimSpace(text))
		if convErr != nil {
			return nil, convErr
		}
		return &value, nil
	}
	return nil, errors.Errorf(ctx, "window_id: unsupported JSON value %s", valueRaw)
}

// spawnRouteGuardRoleForSession returns the RESOLVED `role:` of the task recording
// sessionID, and whether any page claims that session.
//
// ⚠️ **A task that records the session but omits `role:` resolves to `agent`, not to "no
// claim".** Matrix Rule 1 makes an absent `role:` an agent, so returning unclaimed here
// let the very case this hook exists to refuse — a roleless agent row resumed as a tab —
// pass as "no task found". The two answers are different: unclaimed means "no page claims
// this session", `agent` means "this is an agent row".
//
// A bounded scan of the vault task dirs: the hook has 5 s, so it walks the known dirs only
// and stops at the first match.
func spawnRouteGuardRoleForSession(
	ctx context.Context,
	vaultRoot, sessionID string,
) (string, bool) {
	// ⚠️ Match the KEY, not a literal `key: value` string: a quoted YAML value
	// (`claude_session_id: "…"`) or extra spacing would slip past an exact-substring
	// needle and the agent-tab arm would silently allow the spawn.
	idPattern := regexp.MustCompile(
		`(?m)^claude_session_id:[ \t]*["']?` + regexp.QuoteMeta(sessionID),
	)
	names, err := spawnRouteGuardSortedNames(ctx, vaultRoot)
	if err != nil {
		return "", false
	}
	for _, vault := range names {
		if ctx.Err() != nil {
			return "", false
		}
		for _, dir := range spawnRouteGuardTaskDirs {
			folder := filepath.Join(vaultRoot, vault, dir)
			info, statErr := os.Stat(folder)
			if statErr != nil || !info.IsDir() {
				continue
			}
			// A Goals page is a MANAGER row: an absent `role:` there is not an agent, so the
			// Rule-1 default must not be applied to it.
			isTaskDir := strings.HasSuffix(dir, "Tasks")
			pages, readErr := spawnRouteGuardSortedNames(ctx, folder)
			if readErr != nil {
				continue
			}
			for _, page := range pages {
				if ctx.Err() != nil {
					return "", false
				}
				if !strings.HasSuffix(page, ".md") {
					continue
				}
				head, headErr := spawnRouteGuardHead(filepath.Join(folder, page))
				if headErr != nil {
					continue
				}
				if !idPattern.MatchString(head) {
					continue
				}
				for _, line := range strings.Split(head, "\n") {
					line = strings.TrimSuffix(line, "\r")
					if !strings.HasPrefix(line, "role:") {
						continue
					}
					resolved := strings.TrimSpace(strings.SplitN(line, ":", 2)[1])
					resolved = strings.Trim(resolved, `"`)
					resolved = strings.Trim(resolved, `'`)
					if resolved == "" {
						return "agent", true
					}
					return resolved, true
				}
				// A TASK records this session but declares no role: Rule 1 makes it agent.
				// A goal page is a manager row, so an absent role there is not an agent.
				if isTaskDir {
					return "agent", true
				}
				return "", false
			}
		}
	}
	return "", false
}

// spawnRouteGuardSortedNames lists dir sorted, the order the Python walked it in.
func spawnRouteGuardSortedNames(ctx context.Context, dir string) ([]string, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	names := make([]string, 0, len(entries))
	for _, entry := range entries {
		if err := ctx.Err(); err != nil {
			return nil, errors.Wrapf(ctx, err, "list %s", dir)
		}
		names = append(names, entry.Name())
	}
	sort.Strings(names)
	return names, nil
}

// spawnRouteGuardHead returns the first spawnRouteGuardHeadChars characters of path.
func spawnRouteGuardHead(path string) (string, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}
	runes := []rune(string(data))
	if len(runes) > spawnRouteGuardHeadChars {
		runes = runes[:spawnRouteGuardHeadChars]
	}
	return string(runes), nil
}

// spawnRouteGuardRecord appends one JSON line per invocation, on allow and deny alike.
// It never returns an error: a lost record is preferred to a wrong verdict.
func spawnRouteGuardRecord(cfg SpawnRouteGuardConfig, sessionID *string, decision, reason string) {
	name := "unknown"
	if sessionID != nil && *sessionID != "" {
		name = *sessionID
	}
	if err := os.MkdirAll(cfg.StateDir, 0o700); err != nil {
		return
	}
	path := filepath.Join(cfg.StateDir, name+".jsonl")
	line, err := json.Marshal(struct {
		TS        string  `json:"ts"`
		SessionID *string `json:"session_id"`
		Decision  string  `json:"decision"`
		Reason    string  `json:"reason"`
	}{
		TS:        cfg.Now().Format(time.RFC3339Nano),
		SessionID: sessionID,
		Decision:  decision,
		Reason:    reason,
	})
	if err != nil {
		return
	}
	handle, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return
	}
	_, writeErr := handle.Write(append(line, '\n'))
	closeErr := handle.Close()
	if writeErr != nil || closeErr != nil {
		return
	}
	spawnRouteGuardTrim(path)
}

// spawnRouteGuardTrim keeps the most recent spawnRouteGuardRecordKeep lines once path
// passes spawnRouteGuardRecordCapBytes.
//
// Written through a temporary file and renamed, so a kill mid-trim leaves either the old
// file or the new one — never a half-written one. Never raises.
func spawnRouteGuardTrim(path string) {
	info, err := os.Stat(path)
	if err != nil || info.Size() <= spawnRouteGuardRecordCapBytes {
		return
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return
	}
	lines := spawnRouteGuardSplitKeepingNewlines(string(data))
	if len(lines) > spawnRouteGuardRecordKeep {
		lines = lines[len(lines)-spawnRouteGuardRecordKeep:]
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, []byte(strings.Join(lines, "")), 0o600); err != nil {
		return
	}
	_ = os.Rename(tmp, path)
}

// spawnRouteGuardSplitKeepingNewlines splits s after each "\n", keeping the separator.
func spawnRouteGuardSplitKeepingNewlines(s string) []string {
	lines := make([]string, 0, strings.Count(s, "\n")+1)
	start := 0
	for i := 0; i < len(s); i++ {
		if s[i] == '\n' {
			lines = append(lines, s[start:i+1])
			start = i + 1
		}
	}
	if start < len(s) {
		lines = append(lines, s[start:])
	}
	return lines
}
