// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package attentionaskpost

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/golang/glog"
)

// The Python's FLEET_SUBJECT / FLEET_BRANCH.
const (
	FleetSubject = "Fleet Manager"
	FleetBranch  = "fleet"

	fleetStateTimeout = 20 * time.Second
)

// FleetStateFromOutput is the Python's `_fleet_state` parsing: the fleet rung's state,
// or "" when unreadable (which is unknown).
func FleetStateFromOutput(exitCode int, stdout string) string {
	if exitCode != 0 {
		return ""
	}
	if strings.TrimSpace(stdout) == "" {
		return ""
	}
	first := strings.SplitN(stdout, "\t", 2)[0]
	return strings.TrimSpace(first)
}

// FleetState runs `claude-wrapper manager-liveness --state` and returns the state, or
// "" when the command cannot run or fails.
func FleetState(ctx context.Context) string {
	wrapper := os.Getenv("CLAUDE_WRAPPER_BIN")
	if wrapper == "" {
		wrapper = "/opt/homebrew/bin/claude-wrapper"
	}
	runCtx, cancel := context.WithTimeout(ctx, fleetStateTimeout)
	defer cancel()
	start := time.Now()
	out, err := exec.CommandContext(runCtx, wrapper, "manager-liveness", "--state",
		"--subject", FleetSubject, "--branch", FleetBranch).Output()
	exitCode := 0
	if err != nil {
		exitCode = -1
		if exitErr, ok := err.(*exec.ExitError); ok {
			exitCode = exitErr.ExitCode()
		}
	}
	glog.V(2).Infof("exec %s manager-liveness exit=%d elapsed_ms=%d",
		wrapper, exitCode, time.Since(start).Milliseconds())
	return FleetStateFromOutput(exitCode, string(out))
}

// FleetManagerSID is the registered Fleet Manager session id, or "".
//
// Reads the registration `scripts/fleet-register.py` writes. Liveness is NOT checked
// here: a delivery failure is surfaced rather than swallowed.
func FleetManagerSID() string {
	directory := WorkerManagerDir()
	entries, err := os.ReadDir(directory)
	if err != nil {
		return ""
	}
	bestSID, bestAt := "", ""
	for _, entry := range entries {
		name := entry.Name()
		if !strings.HasSuffix(name, ".json") {
			continue
		}
		rec, ok := ReadJSONFile(filepath.Join(directory, name)).(map[string]any)
		if !ok {
			continue
		}
		if stringField(rec["branch"]) != FleetBranch {
			continue
		}
		at := stringField(rec["resolved_at"])
		if at >= bestAt {
			bestSID = strings.TrimSuffix(name, ".json")
			bestAt = at
		}
	}
	return bestSID
}
