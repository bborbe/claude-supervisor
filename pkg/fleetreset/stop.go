// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package fleetreset

import (
	"errors"
	"fmt"
	"os"
	"regexp"
	"strconv"
)

// Survivor is a pid this run refused to stop, and why.
type Survivor struct {
	Path  string
	PID   int
	Label string
}

// StopDeps are the stop path's seams.
//
// ⚠️ **`Kill` and `WaitGone` are seams, not `syscall.Kill` and a sleep loop.** The one
// assertion that matters most — that `OwnPids` is never signalled — cannot be made against
// a live process without signalling one, so the whole path is exercised through these.
type StopDeps struct {
	Proc          ProcDeps
	Registry      []RegistryEntry
	SessionsDir   string
	SelfSessionID string
	// Pattern is `SUPERVISOR_FLEET_RESET_PROC_PATTERN`, defaulting to "claude".
	Pattern *regexp.Regexp
	Grace   float64
	DryRun  bool
	// Unlink removes a registry entry.
	Unlink func(path string) error
	// Kill signals a pid. It returns ErrProcessVanished when the pid is gone and
	// ErrPermissionRefused when the signal is refused.
	Kill func(pid, signal int) error
	// WaitGone reports whether the pid left within the grace window.
	WaitGone func(pid int, grace float64) bool
}

// ErrProcessVanished and ErrPermissionRefused are the two signalling outcomes the caller
// distinguishes: the first means the entry is stale, the second means it is kept.
var (
	ErrProcessVanished   = errors.New("process vanished")
	ErrPermissionRefused = errors.New("permission refused")
)

// SIGTERM is the signal this arm sends first.
const SIGTERM = 15

// SIGKILL is the escalation after the grace window.
const SIGKILL = 9

// StopSessions stops every live session, then removes its registry file.
//
// ⚠️ **Ordering is the contract: a registry entry is removed only AFTER its pid is proven
// gone.** A pid that survives SIGTERM and SIGKILL keeps its entry and is reported as a
// survivor, so the caller exits non-zero rather than claiming a clean reset over a live
// process.
//
// ⚠️ **`kept` counts what the run LEAVES BEHIND** — this session, its ancestors, and any pid
// it could not stop — so a dry run prints what it *would* leave, not what is still on disk.
func StopSessions(deps StopDeps) (lines []string, survivors []Survivor, kept int) {
	protected := OwnPids(deps.Proc)
	lines = append(lines, fmt.Sprintf("   registry %d entry(ies) under %s",
		len(deps.Registry), deps.SessionsDir))
	unlink := func(path, label string, pid int) {
		if err := deps.Unlink(path); err != nil && !os.IsNotExist(err) {
			survivors = append(survivors, Survivor{Path: path, PID: pid, Label: label})
			kept++
			lines = append(lines, fmt.Sprintf("   FAILED  %s — could not remove registry entry: %v",
				label, err))
		}
	}
	for _, entry := range deps.Registry {
		record := entry.Record
		sid := strField(record, "sessionId", "session_id")
		name := strField(record, "name")
		// ⚠️ **Eight characters, not the whole id.** The Python truncates (`sid[:8] or "?"`)
		// so a report line stays readable and greppable; printing the full UUID changes
		// every line of the dry run the operator is asked to approve.
		short := sid
		if len(short) > 8 {
			short = short[:8]
		}
		if short == "" {
			short = "?"
		}
		label := short + " " + name
		if sid != "" && deps.SelfSessionID != "" && sid == deps.SelfSessionID {
			kept++
			lines = append(lines, fmt.Sprintf("   keep    %s — this session", label))
			continue
		}
		pid, ok := intField(record["pid"])
		if !ok {
			// ⚠️ No pid cannot name a live process, so there is nothing to orphan: the
			// entry is stale metadata and is cleared with the rest of the registry.
			lines = append(lines, fmt.Sprintf("   stale   %s — no integer pid", label))
			if !deps.DryRun {
				unlink(entry.Path, label, 0)
			}
			continue
		}
		if protected[pid] {
			kept++
			lines = append(lines, fmt.Sprintf("   keep    %s — pid %d is this process or an ancestor",
				label, pid))
			continue
		}
		if !PidAlive(deps.Proc, pid) {
			lines = append(lines, fmt.Sprintf("   stale   %s — pid %d already gone", label, pid))
			if !deps.DryRun {
				unlink(entry.Path, label, pid)
			}
			continue
		}
		comm := ProcComm(deps.Proc, pid)
		if deps.Pattern == nil || !deps.Pattern.MatchString(comm) {
			survivors = append(survivors, Survivor{entry.Path, pid, label})
			kept++
			shown := comm
			if shown == "" {
				shown = "unreadable"
			}
			patternText := "nil"
			if deps.Pattern != nil {
				patternText = deps.Pattern.String()
			}
			lines = append(lines, fmt.Sprintf("   refuse  %s — pid %d is %s, not /%s/; its entry is kept",
				label, pid, shown, patternText))
			continue
		}
		if deps.DryRun {
			lines = append(lines, fmt.Sprintf("   would stop %s — pid %d (%s)", label, pid, comm))
			continue
		}
		if err := deps.Kill(pid, SIGTERM); err != nil {
			if errors.Is(err, ErrProcessVanished) {
				lines = append(lines, fmt.Sprintf("   stale   %s — pid %d vanished before the signal",
					label, pid))
				unlink(entry.Path, label, pid)
				continue
			}
			survivors = append(survivors, Survivor{entry.Path, pid, label})
			kept++
			lines = append(lines, fmt.Sprintf("   refuse  %s — pid %d cannot be signalled (permission)",
				label, pid))
			continue
		}
		if deps.WaitGone(pid, deps.Grace) {
			lines = append(lines, fmt.Sprintf("   stopped %s — pid %d (%s)", label, pid, comm))
			unlink(entry.Path, label, pid)
			continue
		}
		// SIGKILL escalation after the grace window.
		if err := deps.Kill(pid, SIGKILL); err == nil || errors.Is(err, ErrProcessVanished) {
			if deps.WaitGone(pid, deps.Grace) {
				lines = append(lines, fmt.Sprintf("   stopped %s — pid %d (SIGKILL after grace)",
					label, pid))
				unlink(entry.Path, label, pid)
				continue
			}
		}
		survivors = append(survivors, Survivor{entry.Path, pid, label})
		kept++
		lines = append(lines, fmt.Sprintf("   SURVIVED %s — pid %d is still alive; its entry is kept",
			label, pid))
	}
	return lines, survivors, kept
}

// strField returns the first non-empty string among keys.
func strField(record map[string]any, keys ...string) string {
	for _, key := range keys {
		if value, ok := record[key].(string); ok && value != "" {
			return value
		}
	}
	return ""
}

// intField reads an integer pid.
//
// ⚠️ **A JSON `true` is not a pid.** Python needs an explicit `isinstance(pid, bool)` guard
// because `True` is an `int` there; Go's `json` decodes a boolean into `bool`, so the type
// switch already excludes it — and the port must not accept it as pid 1 either.
func intField(value any) (int, bool) {
	switch typed := value.(type) {
	case float64:
		return int(typed), typed == float64(int(typed))
	case int:
		return typed, true
	case string:
		parsed, err := strconv.Atoi(typed)
		return parsed, err == nil
	}
	return 0, false
}
