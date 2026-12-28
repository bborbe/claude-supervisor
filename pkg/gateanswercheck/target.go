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

// CardPayloadCap is the store's cap on a rendered `<Tool>: <detail>` payload
// (attention-controller `eventIngestPayloadLimit`, 2000 runes). A payload at
// the cap has had its detail cut, so the displayed command can only be compared
// as a prefix of the parked command.
const CardPayloadCap = 2000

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
	home := mustHomeDir()
	if home == unavailableHome {
		return "write target unreadable — home directory unavailable"
	}
	target := expandHome(strings.TrimSpace(path), home)
	if !filepath.IsAbs(target) {
		target = cwd + string(filepath.Separator) + target
	}
	resolvedTarget, ok := resolveRealStrict(target)
	if !ok {
		return "write target unresolvable — symlink loop or depth exceeded"
	}
	target = filepath.Clean(resolvedTarget)
	claudeDir, ok := resolveRealStrict(filepath.Join(home, ".claude"))
	if !ok {
		return "write target unreadable — home directory unresolvable"
	}
	if target == claudeDir || strings.HasPrefix(target, claudeDir+string(os.PathSeparator)) {
		return "write into ~/.claude is operator-only"
	}
	roots := []string{}
	for _, rootPath := range []string{cwd, "/tmp"} {
		resolvedRoot, ok := resolveRealStrict(rootPath)
		if !ok {
			return "write target unreadable — confinement root unresolvable"
		}
		roots = append(roots, filepath.Clean(resolvedRoot))
	}
	for _, root := range roots {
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
// ⚠️ Exact, never prefix — EXCEPT for a payload cut at the store's cap. The store
// truncates a card payload at CardPayloadCap runes, so a long command's card shows a
// prefix of the parked command; that prefix IS this park's call, and the difference is
// the cut, not a different gate. A cut payload that is NOT a prefix of the parked
// command stays unverifiable and escalates.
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
		if shown := fmt.Sprint(displayed); shown != "" &&
			strings.HasPrefix(fmt.Sprint(parked), shown) {
			return ""
		}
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

// resolveRealStrict resolves symlinks in every component, like Python's os.path.realpath,
// including dangling links and `..` after a symlink. It fails closed on cycles and depth.
func resolveRealStrict(path string) (string, bool) {
	if !filepath.IsAbs(path) {
		cwd, err := os.Getwd()
		if err != nil {
			cwd = string(filepath.Separator)
		}
		path = cwd + string(filepath.Separator) + path
	}
	parts := strings.Split(path, string(filepath.Separator))
	var resolved []string
	hops := 0
	for len(parts) > 0 {
		part := parts[0]
		parts = parts[1:]
		if part == "" || part == "." {
			continue
		}
		if part == ".." {
			if len(resolved) > 0 {
				resolved = resolved[:len(resolved)-1]
			}
			continue
		}
		candidate := string(filepath.Separator) + strings.Join(append(append([]string{}, resolved...), part), string(filepath.Separator))
		if info, err := os.Lstat(candidate); err == nil && info.Mode()&os.ModeSymlink != 0 {
			if hops >= 255 {
				return "", false
			}
			target, err := os.Readlink(candidate)
			if err != nil {
				return "", false
			}
			hops++
			if filepath.IsAbs(target) {
				resolved = nil
			}
			parts = append(strings.Split(target, string(filepath.Separator)), parts...)
			continue
		}
		resolved = append(resolved, part)
	}
	return string(filepath.Separator) + strings.Join(resolved, string(filepath.Separator)), true
}
