// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"time"

	"github.com/bborbe/errors"
	"github.com/golang/glog"

	"github.com/bborbe/claude-supervisor/pkg"
	"github.com/bborbe/claude-supervisor/pkg/declaredwait"
	"github.com/bborbe/claude-supervisor/pkg/managerliveness"
	"github.com/bborbe/claude-supervisor/pkg/openqueue"
)

// The open-queue leg's readers. Everything but the approved queue is Go; the
// approved queue is still read through `approved-not-started.py` until that
// script is ported (its own row), so the exec lives here rather than in the
// subcommand file or the pure package.

// openQueueApproved reads the approved-but-unstarted queue.
//
// A non-zero exit or unparseable stdout is an error, never an empty result — the
// `unknown`-is-not-`0` rule. The message mirrors the Python's `run_json()`.
func openQueueApproved(ctx context.Context, tasksDir string) (openqueue.ApprovedPayload, error) {
	script := expandHome(pkg.SupervisorScriptsDir + "/approved-not-started.py")
	command := exec.CommandContext(ctx, pkg.PythonBin, script, //nolint:gosec // fixed interpreter and script
		"--tasks-dir", tasksDir, "--json")
	var stdout, stderr bytes.Buffer
	command.Stdout = &stdout
	command.Stderr = &stderr
	var payload openqueue.ApprovedPayload
	start := time.Now()
	runErr := command.Run()
	glog.V(2).Infof(
		"exec approved-not-started.py tasks_dir=%s exit=%d stdout_bytes=%d elapsed_ms=%d err=%v",
		tasksDir, openQueueExitCode(runErr), stdout.Len(),
		time.Since(start).Milliseconds(), runErr,
	)
	if runErr != nil {
		if exitErr, ok := runErr.(*exec.ExitError); ok {
			detail := openQueueLastLine(stderr.String())
			if detail == "" {
				detail = openQueueLastLine(stdout.String())
			}
			if detail == "" {
				detail = fmt.Sprintf("exit %d", exitErr.ExitCode())
			}
			return payload, errors.Errorf(ctx, "%s", detail)
		}
		return payload, errors.Errorf(ctx, "cannot run approved-not-started.py: %v", runErr)
	}
	if err := json.Unmarshal(stdout.Bytes(), &payload); err != nil {
		return payload, errors.Errorf(ctx, "unparseable output from approved-not-started.py")
	}
	return payload, nil
}

// openQueueExitCode returns the process exit code for err, 0 for success and -1
// when the command could not be started.
func openQueueExitCode(err error) int {
	if err == nil {
		return 0
	}
	if exitErr, ok := err.(*exec.ExitError); ok {
		return exitErr.ExitCode()
	}
	return -1
}

// openQueueLastLine returns the last non-empty line of text, or "".
func openQueueLastLine(text string) string {
	trimmed := strings.TrimSpace(text)
	if trimmed == "" {
		return ""
	}
	lines := strings.Split(trimmed, "\n")
	return strings.TrimSpace(lines[len(lines)-1])
}

// openQueueCapacity reads the live worker count and the worker target.
func openQueueCapacity(ctx context.Context) (int, *int, bool) {
	live, ok := openQueueLiveCount()
	if !ok {
		return 0, nil, false
	}
	target, ok := openQueueTarget(ctx)
	if !ok {
		return 0, nil, false
	}
	return live, target, true
}

// openQueueLiveCount runs the worker-sessions count in process.
func openQueueLiveCount() (int, bool) {
	var stdout, stderr bytes.Buffer
	code := pkg.RunWorkerSessions(pkg.WorkerSessionsConfig{
		Count:    true,
		Endpoint: spawnLedgerEndpoint(""),
	}, &stdout, &stderr)
	if code != 0 {
		return 0, false
	}
	count, err := strconv.Atoi(strings.TrimSpace(stdout.String()))
	if err != nil {
		return 0, false
	}
	return count, true
}

// openQueueTarget resolves the soft worker target through the Go spawn-cap
// resolver — the same rule `worker-target.py` asked node for. A nil target is
// unlimited.
//
// ⚠️ An unreadable or malformed config is UNKNOWN (ok=false), never the default:
// `worker-target.py` exited 2 for it, and falling back to the default would
// report a number nobody chose. Only a missing file is "no config" and resolves
// the documented default.
func openQueueTarget(ctx context.Context) (*int, bool) {
	home, err := os.UserHomeDir()
	if err != nil {
		home = ""
	}
	path, err := pkg.SupervisorConfigPath(ctx, home, os.Getenv)
	if err != nil {
		return nil, false
	}
	if !openQueueConfigReadable(path) {
		return nil, false
	}
	file := pkg.LoadSpawnConfig(ctx, path)
	limits, err := pkg.ResolveMaxConcurrent(
		ctx,
		os.Getenv(pkg.EnvMaxConcurrent),
		os.Getenv(pkg.EnvMaxConcurrentHard),
		file,
		path,
	)
	if err != nil {
		return nil, false
	}
	return limits.Limit, true
}

// openQueueConfigReadable reports whether path is absent (no config — the
// documented default applies) or readable, parseable JSON. An unreadable or
// malformed file is UNKNOWN, never the default, as worker-target.py returned
// exit 2 for it.
func openQueueConfigReadable(path string) bool {
	raw, err := os.ReadFile(path)
	if err != nil {
		return os.IsNotExist(err)
	}
	return json.Valid(raw)
}

// openQueueStopped reports whether the subject's stand-down marker is present —
// the `stopped` field `manager-liveness --json` emits.
func openQueueStopped(subject, branch string) bool {
	stateDir := managerliveness.ConfigFromEnv(os.LookupEnv).StateDir
	return managerliveness.SubjectStopped(stateDir, subject, branch)
}

// openQueueDeclaredWait reads one session's declared-wait record in process.
func openQueueDeclaredWait(sid, stateDir string, now time.Time) (string, string, error) {
	record, ok := declaredwait.WaitRecord(declaredwait.Config{
		StateDir: stateDir,
		Now:      now,
	}, sid)
	if !ok {
		return "", "", nil
	}
	return record.Verdict, record.Mechanism, nil
}
