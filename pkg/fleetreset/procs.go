// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package fleetreset

import (
	"strconv"
	"strings"
)

// ProcDeps are the process helpers' seams.
//
// ⚠️ **`Kill0` is a seam, not `syscall.Kill` inline**, because the zombie case is the whole
// point of `PidAlive` and it cannot be constructed from a live test process: `kill(pid, 0)`
// answers true for a zombie, so the STATE is what decides.
type ProcDeps struct {
	// Run executes `ps` and returns its stdout and exit code.
	Run func(args []string) (stdout string, code int, err error)
	// Self is this process's pid.
	Self int
	// Parent is this process's parent pid.
	Parent int
	// Kill0 answers whether `kill(pid, 0)` succeeds: true, false, or an error.
	Kill0 func(pid int) (alive bool, err error)
}

// OwnPids is this process and every ancestor, so a reset never signals the session running
// it.
//
// ⚠️ **`Parent` seeds the set without a subprocess**, so a failed `ps` walk still protects
// the immediate parent — the smallest protected set is this process AND its parent, never
// this process alone.
func OwnPids(deps ProcDeps) map[int]bool {
	pids := map[int]bool{deps.Self: true}
	ppid := deps.Parent
	if ppid > 1 {
		pids[ppid] = true
	}
	pid := ppid
	for {
		stdout, code, err := deps.Run([]string{"-o", "ppid=", "-p", strconv.Itoa(pid)})
		if err != nil || code != 0 {
			break
		}
		next, convErr := strconv.Atoi(strings.TrimSpace(stdout))
		if convErr != nil {
			break
		}
		if next <= 1 || pids[next] {
			break
		}
		pids[next] = true
		pid = next
	}
	return pids
}

// PidAlive reports whether `pid` is a RUNNING process.
//
// ⚠️ **`kill(pid, 0)` alone answers true for a ZOMBIE:** the pid exists until its parent
// reaps it, so a SIGTERMed session whose parent has not yet called wait() would read as
// alive, burn the whole grace window, and then be reported `SURVIVED` — a false survivor on
// every kill. The process STATE is the discriminator, so `Z` answers false.
func PidAlive(deps ProcDeps, pid int) bool {
	alive, err := deps.Kill0(pid)
	if err != nil {
		return true
	}
	if !alive {
		return false
	}
	stdout, _, runErr := deps.Run([]string{"-o", "stat=", "-p", strconv.Itoa(pid)})
	if runErr != nil {
		return true
	}
	return !strings.HasPrefix(strings.TrimSpace(stdout), "Z")
}

// ProcComm is the process's command name, or "" when it cannot be read.
func ProcComm(deps ProcDeps, pid int) string {
	stdout, _, err := deps.Run([]string{"-o", "comm=", "-p", strconv.Itoa(pid)})
	if err != nil {
		return ""
	}
	return strings.TrimSpace(stdout)
}
