// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package main

import (
	"bytes"
	"encoding/json"
	"os"
	"os/exec"
	"strings"
	"time"

	"github.com/bborbe/claude-supervisor/pkg"
	"github.com/bborbe/claude-supervisor/pkg/unarmedgoals"
)

// `claude-wrapper unarmed-goals` — goals with live sessions and no armed manager.
// Registered through the shared dispatcher in `main_subcommands.go`.

const (
	// unarmedProbeTimeout bounds one instrument read. The source's own reads are
	// subprocess calls against local stores, so a slow answer means the store is wedged.
	unarmedProbeTimeout = 30 * time.Second
	// unarmedWrapperEnv overrides the binary `manager-liveness` is asked through, so a
	// test or a probe can point at a stub. The source honoured the same name.
	unarmedWrapperEnv = "CLAUDE_WRAPPER_BIN"
)

// init registers the helper with the subcommand dispatcher.
func init() {
	registerSubcommand("unarmed-goals", func(argv []string) int {
		return runUnarmedGoals(argv, os.Stdout, os.Stderr)
	})
}

// runUnarmedGoals is `unarmed-goals --vault V --tasks-dir D [--registry-dir D]
// [--heartbeat-dir D] [--json]`.
func runUnarmedGoals(argv []string, out, errOut *os.File) int {
	return unarmedgoals.Run(argv, out, errOut, unarmedGoalsDeps())
}

// unarmedGoalsDeps wires the two instruments the report rests on.
func unarmedGoalsDeps() unarmedgoals.Deps {
	return unarmedgoals.Deps{
		ReadLive: unarmedReadLive,
		State:    unarmedManagerState,
	}
}

// unarmedReadLive asks `liveness-oracle.py --list --json` for the live session records.
//
// ⚠️ **Exec'd, not re-derived.** The roster read is an identity read of the attention
// store, and `liveness-oracle.py` owns it; a second implementation here would be a second
// definition of "which sessions exist". An unrunnable or unparseable read is `ok=false`,
// never an empty fleet — the caller renders that as `unknown`.
func unarmedReadLive(registryDir, heartbeatDir string) ([]unarmedgoals.LiveRecord, bool) {
	script := expandHome(pkg.SupervisorScriptsDir + "/liveness-oracle.py")
	args := []string{script, "--list", "--json"}
	if registryDir != "" {
		args = append(args, "--dir", registryDir)
	}
	if heartbeatDir != "" {
		args = append(args, "--heartbeat-dir", heartbeatDir)
	}
	command := exec.Command(pkg.PythonBin, args...) //nolint:gosec // fixed interpreter, fixed script
	var stdout bytes.Buffer
	command.Stdout = &stdout
	command.Stderr = &bytes.Buffer{}
	if err := command.Start(); err != nil {
		return nil, false
	}
	done := make(chan error, 1)
	go func() { done <- command.Wait() }()
	select {
	case err := <-done:
		if err != nil {
			return nil, false
		}
	case <-time.After(unarmedProbeTimeout):
		_ = command.Process.Kill()
		<-done
		return nil, false
	}
	var records []unarmedgoals.LiveRecord
	if err := json.Unmarshal(stdout.Bytes(), &records); err != nil {
		return nil, false
	}
	return records, true
}

// unarmedManagerState answers `manager-liveness --state` for one goal.
//
// ⚠️ **`--vault` is passed, and it is what makes `UNARMED` mean what this report says.**
// `--state` answers `UNARMED` only once the subject's page resolves under `--vault`; a name
// that resolves no page and no record is refused (exit 3, empty stdout), which reads here
// as ok=false — a dangling `goals:` link is not a manager gap. Without `--vault` the page
// test runs against this process's cwd, and every never-armed goal would be refused.
func unarmedManagerState(goal, vault string) (string, bool) {
	wrapper := os.Getenv(unarmedWrapperEnv)
	if wrapper == "" {
		executable, err := os.Executable()
		if err != nil {
			return "", false
		}
		wrapper = executable
	}
	command := exec.Command(wrapper, "manager-liveness", //nolint:gosec // fixed binary
		"--state", "--branch", "goal", "--subject", goal, "--vault", vault)
	var stdout bytes.Buffer
	command.Stdout = &stdout
	command.Stderr = &bytes.Buffer{}
	if err := command.Start(); err != nil {
		return "", false
	}
	done := make(chan error, 1)
	go func() { done <- command.Wait() }()
	select {
	case err := <-done:
		if err != nil {
			return "", false
		}
	case <-time.After(unarmedProbeTimeout):
		_ = command.Process.Kill()
		<-done
		return "", false
	}
	first := strings.SplitN(strings.TrimSuffix(stdout.String(), "\n"), "\n", 2)[0]
	verdict := strings.TrimSpace(strings.SplitN(first, "\t", 2)[0])
	if verdict == "" {
		return "", false
	}
	return verdict, true
}
