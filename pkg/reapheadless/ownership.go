// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package reapheadless

import (
	"context"
	"errors"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
)

// PidAlive is `os.kill(pid, 0)`: true when the pid exists — EPERM means "there,
// not ours". A non-positive pid is never alive.
func PidAlive(pid int) bool {
	if pid <= 0 {
		return false
	}
	err := syscall.Kill(pid, 0)
	if err == nil {
		return true
	}
	return errors.Is(err, syscall.EPERM)
}

// ParentPID is pid's parent: (0, true) when `ps` was read and reported no
// parent, ok=false when the query could not be run. The two are kept apart: an
// unreadable tree leaves the id ambiguous and the close refused.
func ParentPID(ctx context.Context, run CommandRunner, pid int) (int, bool) {
	out, err := run(ctx, "ps", "-o", "ppid=", "-p", strconv.Itoa(pid))
	if err != nil {
		return 0, false
	}
	text := strings.TrimSpace(out)
	if text == "" {
		return 0, true
	}
	parent, err := strconv.Atoi(strings.Fields(text)[0])
	if err != nil {
		return 0, true
	}
	return parent, true
}

// IsAncestor reports whether ancestorPID sits anywhere above descendantPID in
// the process tree. An unreadable parent answers false.
func IsAncestor(
	ctx context.Context,
	run CommandRunner,
	ancestorPID, descendantPID int,
) bool {
	seen := map[int]bool{}
	pid, ok := ParentPID(ctx, run, descendantPID)
	if !ok {
		return false
	}
	for pid != 0 && pid > 1 && !seen[pid] {
		if pid == ancestorPID {
			return true
		}
		seen[pid] = true
		next, ok := ParentPID(ctx, run, pid)
		if !ok {
			return false
		}
		pid = next
	}
	return false
}

// OwnedTarget is the outcome of `resolve_owned_target`: the entry that owns a
// session id, or `Path == "ambiguous"` with the claimants, or empty when no
// entry claims it.
type OwnedTarget struct {
	// Path is the owning entry's registry file, "ambiguous", or "".
	Path string
	// Record is the owning entry's parsed JSON, or nil.
	Record map[string]any
	// Ambiguous lists the claimants when Path is "ambiguous".
	Ambiguous []RegistryRecord
	// Note names the chosen pid when the id had more than one claimant; callers
	// print it to stderr because stdout's first line is a machine-parsed token.
	Note string
}

// ResolveOwnedTarget is `restart-worker.py`'s `resolve_owned_target`: several
// entries for one id are not automatically a refusal — a shell wrapper and the
// child it launched are one logical process.
func ResolveOwnedTarget(
	ctx context.Context,
	run CommandRunner,
	entries []RegistryRecord,
	sessionID string,
	alive func(int) bool,
) OwnedTarget {
	matches := make([]RegistryRecord, 0, len(entries))
	for _, entry := range entries {
		if sid, ok := entry.Record["sessionId"].(string); ok && sid == sessionID {
			matches = append(matches, entry)
		}
	}
	if len(matches) == 0 {
		return OwnedTarget{}
	}
	if len(matches) == 1 {
		return OwnedTarget{Path: matches[0].Path, Record: matches[0].Record}
	}
	live := make([]RegistryRecord, 0, len(matches))
	for _, entry := range matches {
		if pid, ok := intValue(entry.Record["pid"]); ok && alive(pid) {
			live = append(live, entry)
		}
	}
	if len(live) == 1 {
		return OwnedTarget{
			Path:   live[0].Path,
			Record: live[0].Record,
			Note: strconv.Itoa(len(matches)) + " registry entries claim " + sessionID +
				"; resolved to the only live pid " + pyStr(live[0].Record["pid"]) +
				" (" + filepath.Base(live[0].Path) + ")",
		}
	}
	if len(live) < 2 {
		return OwnedTarget{Path: "ambiguous", Ambiguous: matches}
	}
	ancestors := map[string]bool{}
	for _, entry := range live {
		pid, _ := intValue(entry.Record["pid"])
		for _, other := range live {
			if other.Path == entry.Path {
				continue
			}
			otherPID, _ := intValue(other.Record["pid"])
			if IsAncestor(ctx, run, pid, otherPID) {
				ancestors[entry.Path] = true
			}
		}
	}
	descendants := make([]RegistryRecord, 0, len(live))
	for _, entry := range live {
		if !ancestors[entry.Path] {
			descendants = append(descendants, entry)
		}
	}
	if len(descendants) == 1 {
		return OwnedTarget{
			Path:   descendants[0].Path,
			Record: descendants[0].Record,
			Note: strconv.Itoa(len(matches)) + " registry entries claim " + sessionID +
				"; resolved to the descendant pid " + pyStr(descendants[0].Record["pid"]) +
				" (" + filepath.Base(descendants[0].Path) + ")",
		}
	}
	return OwnedTarget{Path: "ambiguous", Ambiguous: matches}
}
