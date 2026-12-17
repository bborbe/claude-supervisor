// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package gateanswercheck

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// WriteTools are the tools whose target must stay inside the worker's own space.
var WriteTools = map[string]bool{"Write": true, "Edit": true, "MultiEdit": true}

// CardPayloadCap is the hook's cap on a rendered `<Tool>: <detail>` payload. A payload at
// the cap shows a truncated detail that cannot be compared exactly.
const CardPayloadCap = 200

// CardDetailField maps a tool to the input field the permission hook renders into its card,
// so the card's displayed detail can be compared with the park's own input.
var CardDetailField = map[string]string{
	"Bash": "command", "Write": "file_path", "Edit": "file_path",
	"MultiEdit": "file_path", "Read": "file_path",
}

// WriteTargetRefusal reports why a write-class call's target is outside the worker's own
// space, or "" when it is inside. `cwd` is the producing row's directory.
func WriteTargetRefusal(tool string, input map[string]any, cwd string) string {
	if !WriteTools[tool] {
		return ""
	}
	path, _ := input["file_path"].(string)
	if strings.TrimSpace(path) == "" {
		return "write target unreadable"
	}
	if cwd == "" {
		return "worker cwd unknown — the write target cannot be confined"
	}
	home, _ := os.UserHomeDir()
	target := expandHome(strings.TrimSpace(path), home)
	if !filepath.IsAbs(target) {
		target = filepath.Join(cwd, target)
	}
	target = filepath.Clean(resolveReal(target))
	claudeDir := resolveReal(filepath.Join(home, ".claude"))
	if target == claudeDir || strings.HasPrefix(target, claudeDir+string(os.PathSeparator)) {
		return "write into ~/.claude is operator-only"
	}
	for _, root := range []string{filepath.Clean(resolveReal(cwd)), filepath.Clean(resolveReal("/tmp"))} {
		if root == "/" || root == "." {
			continue
		}
		if target == root || strings.HasPrefix(target, root+string(os.PathSeparator)) {
			return ""
		}
	}
	return fmt.Sprintf("write target %s is outside the worker's cwd and /tmp", path)
}

// CommandMismatch reports why the card's displayed command is not the park's, or "" when it
// is. The card payload is built from the SAME input the park carries, so an exact compare is
// the join a card without a `request_id` otherwise lacks — one producer runs many parks, and
// without this an answer for an EARLIER park releases THIS one.
//
// ⚠️ Exact, never prefix: two parks of one session can share a leading stanza.
func CommandMismatch(tool string, cardInput, parkInput map[string]any, payload string) string {
	field, ok := CardDetailField[tool]
	if !ok || cardInput == nil || parkInput == nil {
		return ""
	}
	displayed, displayedOK := cardInput[field]
	parked, parkedOK := parkInput[field]
	if !displayedOK || !parkedOK {
		return ""
	}
	if fmt.Sprint(displayed) == fmt.Sprint(parked) {
		return ""
	}
	if runesLen(payload) >= CardPayloadCap {
		return fmt.Sprintf("card payload truncated at %d runes — cannot verify it names this park's %s",
			CardPayloadCap, field)
	}
	return fmt.Sprintf("card shows %q but the park asks %q — refusing an answer for a different call",
		fmt.Sprint(displayed), fmt.Sprint(parked))
}

// RequestIDMismatch reports why the card names a different gate than the park, or "".
func RequestIDMismatch(cardRequestID, parkRequestID string) string {
	if cardRequestID == "" || cardRequestID == parkRequestID {
		return ""
	}
	return fmt.Sprintf("card names gate %s but the park is %s — refusing an answer for a different call",
		cardRequestID, parkRequestID)
}

// expandHome resolves a leading `~`.
func expandHome(path, home string) string {
	if path == "~" {
		return home
	}
	if strings.HasPrefix(path, "~/") {
		return filepath.Join(home, path[2:])
	}
	return path
}

// realOrSelf resolves symlinks, falling back to the path itself.
func realOrSelf(path string) string {
	if real, err := filepath.EvalSymlinks(path); err == nil {
		return real
	}
	return path
}

// resolveReal resolves symlinks in every existing ancestor, like Python's os.path.realpath.
func resolveReal(path string) string {
	abs, err := filepath.Abs(path)
	if err == nil {
		path = abs
	}
	clean := filepath.Clean(path)
	if clean == string(filepath.Separator) {
		return clean
	}
	parts := strings.Split(strings.TrimPrefix(clean, string(filepath.Separator)), string(filepath.Separator))
	current := string(filepath.Separator)
	for _, part := range parts {
		if part == "" || part == "." {
			continue
		}
		if part == ".." {
			current = filepath.Dir(current)
			continue
		}
		candidate := filepath.Join(current, part)
		if resolved, err := filepath.EvalSymlinks(candidate); err == nil {
			current = resolved
			continue
		}
		current = candidate
	}
	return current
}
