// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/bborbe/claude-supervisor/pkg/paneclient"
)

// This file supplies the wake's real readers: the WezTerm pane list, the session
// registry's pids, `ps`'s tty, and the pane send/read. They are separated from the
// decision so every branch stays testable with injected fakes.
//
// ⚠️ **The pane list is a per-call read that fails flakily.** Measured 2026-11-16: 20
// NO-PANE results in 24 h, every one `wezterm-unreadable`, while wakes minutes either
// side succeeded — which is why `ResolvePane` retries rather than giving up on one read.
const (
	// DefaultWeztermBin is the legacy terminal name callers pass; the pane reads
	// and writes go through the claude-wrapper pane routes now.
	DefaultWeztermBin = "wezterm"
	// DefaultSessionsRegistryDir is Claude Code's own session registry.
	DefaultSessionsRegistryDir = "~/.claude/sessions"
	// SessionsRegistryDirEnv overrides it.
	SessionsRegistryDirEnv = "SUPERVISOR_SESSIONS_DIR"
	// WakePaneSendTimeout bounds one `send-text`.
	WakePaneSendTimeoutSeconds = 10
	// WakePaneReadTimeout bounds one `get-text`.
	WakePaneReadTimeoutSeconds = 10
)

// NewWeztermPaneList reads every pane through the claude-wrapper pane route, or
// nil when the read failed.
func NewWeztermPaneList(_ string) func(context.Context) []PaneInfo {
	return func(ctx context.Context) []PaneInfo {
		panes, err := paneclient.FromEnv().List(ctx)
		if err != nil {
			return nil
		}
		infos := make([]PaneInfo, 0, len(panes))
		for _, pane := range panes {
			infos = append(infos, PaneInfo{
				PaneID:  strconv.Itoa(pane.PaneID),
				TTYName: pane.TTYName,
			})
		}
		return infos
	}
}

// NewRegistryRecords reads the pids registered for a session.
//
// ⚠️ **Every** record carrying the id is returned: a resumed session can leave a stale
// twin, and the pane may be held by either.
//
//nolint:gocognit // a flat read over one directory; the nesting is the JSON guards
func NewRegistryRecords(registryDir string) func(context.Context, string) []int {
	return func(ctx context.Context, sessionID string) []int {
		entries, err := os.ReadDir(registryDir)
		if err != nil {
			return nil
		}
		pids := []int{}
		for _, entry := range entries {
			if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".json") {
				continue
			}
			raw, readErr := os.ReadFile(filepath.Join(registryDir, entry.Name()))
			if readErr != nil {
				continue
			}
			var record map[string]any
			if jsonErr := json.Unmarshal(raw, &record); jsonErr != nil {
				continue
			}
			if id, ok := record["sessionId"].(string); !ok || id != sessionID {
				continue
			}
			if pid := intField(record["pid"]); pid > 0 {
				pids = append(pids, pid)
			}
		}
		return pids
	}
}

// NewBackgroundSessionReader reports whether the session's registry record carries
// `kind: bg` — a Claude Code background session. Its tty is the harness's bg-pty-host
// pty, not a WezTerm pane, so the pane wake can never reach it.
//
// The kind lives in the same `~/.claude/sessions/<pid>.json` record NewRegistryRecords
// reads, beside the sessionId the manager resolution returned.
func NewBackgroundSessionReader(registryDir string) func(context.Context, string) bool {
	return func(ctx context.Context, sessionID string) bool {
		_ = ctx
		entries, err := os.ReadDir(registryDir)
		if err != nil {
			return false
		}
		for _, entry := range entries {
			if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".json") {
				continue
			}
			raw, readErr := os.ReadFile(filepath.Join(registryDir, entry.Name()))
			if readErr != nil {
				continue
			}
			var record map[string]any
			if jsonErr := json.Unmarshal(raw, &record); jsonErr != nil {
				continue
			}
			if id, ok := record["sessionId"].(string); !ok || id != sessionID {
				continue
			}
			if kind, _ := record["kind"].(string); kind == "bg" {
				return true
			}
		}
		return false
	}
}

// NewPIDTTY reads the tty a pid holds through `ps`.
//
// `known` false means the read failed; an empty tty with known true means the process
// holds no terminal — the two are different answers.
func NewPIDTTY() func(context.Context, int) (string, bool) {
	return func(ctx context.Context, pid int) (string, bool) {
		out, _, code, err := runScript(ctx, "ps", "-o", "tty=", "-p", strconv.Itoa(pid))
		if err != nil || code != 0 {
			return "", false
		}
		tty := strings.TrimSpace(out)
		if tty == "??" || tty == "-" {
			tty = ""
		}
		return tty, true
	}
}

// NewPaneSender types one payload into a pane through the claude-wrapper pane
// text route.
func NewPaneSender(_ string) func(context.Context, string, string) (bool, string) {
	return func(ctx context.Context, paneID, payload string) (bool, string) {
		id, err := strconv.Atoi(paneID)
		if err != nil {
			return false, "pane id " + paneID + " is not an integer"
		}
		if err := paneclient.FromEnv().TypeText(ctx, id, payload); err != nil {
			return false, err.Error()
		}
		return true, ""
	}
}

// NewPaneTextReader reads a pane's recent output through the claude-wrapper pane
// text route.
func NewPaneTextReader(_ string) func(context.Context, string) string {
	return func(ctx context.Context, paneID string) string {
		id, err := strconv.Atoi(paneID)
		if err != nil {
			return ""
		}
		out, err := paneclient.FromEnv().ReadText(ctx, id, false)
		if err != nil {
			return ""
		}
		return out
	}
}

// intField reads an integer from a decoded JSON value.
func intField(value any) int {
	switch typed := value.(type) {
	case float64:
		return int(typed)
	case string:
		parsed, err := strconv.Atoi(strings.TrimSpace(typed))
		if err != nil {
			return 0
		}
		return parsed
	default:
		return 0
	}
}
