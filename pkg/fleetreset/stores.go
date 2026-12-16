// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package fleetreset

import (
	"os"
	"path/filepath"

	"github.com/bborbe/claude-supervisor/pkg/statehome"
)

// Stores are the five stores, under one root so a drill can point the whole verb at a
// fixture.
type Stores struct {
	Root          string
	Sessions      string
	State         string
	WorkerManager string
	OpenItems     string
	Holds         string
	Snapshot      string
	Lock          string
	// LegacyOpenItems and LegacyHolds are the pre-move stores under
	// `~/.claude/state`, cleared too when the root is the real `~/.claude` so a
	// reader's legacy fallback cannot resurrect cleared state.
	LegacyOpenItems string
	LegacyHolds     string
}

// NewStores derives every store path from one root. open-items and session-holds moved
// to this service's own state root: a drill that points root at a fixture keeps them
// under the fixture, while the real `~/.claude` root resolves them under the service
// root, so the verb clears the files the fleet actually writes.
func NewStores(root string) Stores {
	root = expandHome(root)
	state := filepath.Join(root, "state")
	serviceState := state
	legacyOpenItems, legacyHolds := "", ""
	if isRealClaudeRoot(root) {
		serviceState = statehome.ServiceStateRoot()
		if serviceState == "" {
			serviceState = state
		}
		legacyOpenItems = filepath.Join(state, "open-items")
		legacyHolds = filepath.Join(state, "session-holds.json")
	}
	return Stores{
		Root:            root,
		Sessions:        filepath.Join(root, "sessions"),
		State:           state,
		WorkerManager:   filepath.Join(state, "worker-manager"),
		OpenItems:       filepath.Join(serviceState, "open-items"),
		Holds:           filepath.Join(serviceState, "session-holds.json"),
		Snapshot:        filepath.Join(state, "fleet-snapshot.json"),
		Lock:            filepath.Join(state, "fleet-reset.lock"),
		LegacyOpenItems: legacyOpenItems,
		LegacyHolds:     legacyHolds,
	}
}

// isRealClaudeRoot reports whether root names the real `~/.claude` tree (compared
// cleaned, so a trailing slash or a `..` segment is the same root).
func isRealClaudeRoot(root string) bool {
	home, err := statehome.HomeDir()
	if err != nil {
		return false
	}
	return filepath.Clean(root) == filepath.Clean(filepath.Join(home, ".claude"))
}

// WaitDeps are the wait loop's seams.
type WaitDeps struct {
	Now      func() float64
	Sleep    func(seconds float64)
	PidAlive func(pid int) bool
}

// WaitGone polls until the pid is gone or the timeout expires, and reports whether it is
// gone.
//
// ⚠️ **The final check runs AFTER the deadline**, so a pid that leaves on the last poll is
// reported gone rather than as a survivor. Returning the loop's last reading instead would
// make the exit race the timeout, and the caller would report `SURVIVED` for a process that
// had already exited.
func WaitGone(deps WaitDeps, pid int, timeout float64) bool {
	deadline := deps.Now() + maxFloat(timeout, 0)
	for deps.Now() < deadline {
		if !deps.PidAlive(pid) {
			return true
		}
		deps.Sleep(0.1)
	}
	return !deps.PidAlive(pid)
}

// maxFloat is the larger of two floats.
func maxFloat(a, b float64) float64 {
	if a > b {
		return a
	}
	return b
}

// LockDeps are the lock's seams.
//
// ⚠️ **The lock is a seam so a dry run can be asserted to take NO lock at all** — creating
// the lock file is itself a write, and a dry run must not write.
type LockDeps struct {
	Acquire func(path string) (release func(), err error)
}

// Lock takes the sidecar lock and returns its release.
//
// ⚠️ **Skipped entirely in a dry run.** The Python skips it for the same reason: the lock is
// created by opening the file, and a dry run that creates a file has written.
func Lock(deps LockDeps, path string, dryRun bool) (func(), error) {
	if dryRun {
		return func() {}, nil
	}
	if parent := filepath.Dir(path); parent != "" && parent != "." {
		if err := os.MkdirAll(parent, 0o700); err != nil {
			return nil, err
		}
	}
	return deps.Acquire(path)
}
