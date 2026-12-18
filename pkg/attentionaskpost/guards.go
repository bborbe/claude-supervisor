// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package attentionaskpost

import (
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

// reloadRouteRE is the Python's `RELOAD_ROUTE_RE`.
var reloadRouteRE = regexp.MustCompile(`(?i)/reload-plugins`)

// paneAskRE is the Python's `_PANE_ASK_PATTERN`.
var paneAskRE = regexp.MustCompile(
	`(?i)\btype\s+(?:anything|something|this|that)\s+in(?:to)?\s+pane\s+(\d+)\b` +
		`|\bin\s+pane\s+(\d+)\s+and\s+press\s+enter\b`,
)

// Warn records a fail-open on stderr; stdout carries ITEM_ID / REFUSED only.
func Warn(w io.Writer, msg string) {
	_, _ = io.WriteString(w, "attention-ask: "+msg+"\n")
}

// ObsidianRoot is the Obsidian root — `OBSIDIAN_DIR`, as `manager-menu-guard.py`
// resolves it.
func ObsidianRoot() string {
	return expandHome(envOr("OBSIDIAN_DIR", "~/Documents/Obsidian"))
}

// WorkerManagerDir is the worker-manager registration dir — the same resolution as
// its writer.
//
// ⚠️ `gate-owner-filter.py`'s `WORKER_MANAGER_DIR` reads the same two overrides. A
// writer pointed at one directory while a reader reads another is a silent no-op.
func WorkerManagerDir() string {
	if value := os.Getenv("SUPERVISOR_WORKER_MANAGER_DIR"); value != "" {
		return expandHome(value)
	}
	if value := os.Getenv("WORKER_MANAGER_STATE_DIR"); value != "" {
		return expandHome(value)
	}
	return expandHome("~/.claude/state/worker-manager")
}

// envOr returns the environment value when set and non-empty, else def.
func envOr(name, def string) string {
	if value := os.Getenv(name); value != "" {
		return value
	}
	return def
}

// expandHome resolves a leading `~` the way Python's os.path.expanduser does.
func expandHome(path string) string {
	if path == "~" || strings.HasPrefix(path, "~/") {
		home, err := os.UserHomeDir()
		if err == nil {
			return filepath.Join(home, strings.TrimPrefix(path, "~"))
		}
	}
	return path
}

// ReadJSONFile decodes a JSON file, or returns nil on any read or parse error —
// the Python's `_read_json_file`.
func ReadJSONFile(path string) any {
	body, err := os.ReadFile(path)
	if err != nil {
		return nil
	}
	var value any
	if err := json.Unmarshal(body, &value); err != nil {
		return nil
	}
	return value
}

// NamesReloadRoute is true when an option offers `/reload-plugins`, or the payload
// names it.
func NamesReloadRoute(options []Option, payload string) bool {
	for _, label := range OptionLabels(options) {
		if reloadRouteRE.MatchString(label) {
			return true
		}
	}
	return reloadRouteRE.MatchString(payload)
}

// PaneAskRefusal refuses a card whose text asks the operator to type into a pane.
//
// ⚠️ BOTH pane states refuse, and the refusal names the action the posting session
// must take itself: `wezterm cli send-text --pane-id N`.
func PaneAskRefusal(payload, context string) *string {
	text := payload
	if context != "" {
		if text != "" {
			text += " "
		}
		text += context
	}
	match := paneAskRE.FindStringSubmatch(text)
	if match == nil {
		return nil
	}
	pane := match[1]
	if pane == "" {
		pane = match[2]
	}
	refusal := "this card asks the operator to type into pane " + pane +
		", which is the asking session's own action: run `wezterm cli send-text --pane-id " +
		pane + "` and Enter yourself, or drop the ask if that pane is gone."
	return &refusal
}
