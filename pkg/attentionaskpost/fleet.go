// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package attentionaskpost

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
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

// fleetManagerCandidates returns the branch: fleet registration session ids,
// newest resolved_at first.
func fleetManagerCandidates() []string {
	directory := WorkerManagerDir()
	entries, err := os.ReadDir(directory)
	if err != nil {
		return nil
	}
	type candidate struct{ sid, at string }
	var list []candidate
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
		list = append(list, candidate{
			sid: strings.TrimSuffix(name, ".json"),
			at:  stringField(rec["resolved_at"]),
		})
	}
	sort.SliceStable(list, func(i, j int) bool { return list[i].at > list[j].at })
	out := make([]string, 0, len(list))
	for _, c := range list {
		out = append(out, c.sid)
	}
	return out
}

// FleetManagerSID is the registered Fleet Manager session id, or "".
//
// Reads the registration the fleet-register script writes, newest first. It does
// NOT check liveness — use FleetManagerSIDLive for a delivery address: a
// registration outlives the session it names.
func FleetManagerSID() string {
	candidates := fleetManagerCandidates()
	if len(candidates) == 0 {
		return ""
	}
	return candidates[0]
}

// FleetManagerSIDLive returns the newest branch: fleet registration whose session
// is not ABSENT. UNKNOWN is never ABSENT, so an unreadable liveness oracle keeps
// the newest candidate; only a candidate the oracle reports absent is skipped.
// Returns "" when every candidate is absent.
func FleetManagerSIDLive(ctx context.Context) string {
	return FleetManagerSIDLiveWith(ctx, SubjectLiveFor)
}

// FleetManagerSIDLiveWith is FleetManagerSIDLive with an injected liveness probe.
func FleetManagerSIDLiveWith(ctx context.Context, live func(context.Context, string) *bool) string {
	for _, sid := range fleetManagerCandidates() {
		if verdict := live(ctx, sid); verdict != nil && !*verdict {
			continue
		}
		return sid
	}
	return ""
}
