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
	"strconv"
	"strings"
	"time"

	"github.com/bborbe/errors"
	"github.com/golang/glog"

	"github.com/bborbe/claude-supervisor/pkg"
	"github.com/bborbe/claude-supervisor/pkg/approvednotstarted"
	"github.com/bborbe/claude-supervisor/pkg/declaredwait"
	"github.com/bborbe/claude-supervisor/pkg/managerliveness"
	"github.com/bborbe/claude-supervisor/pkg/openqueue"
)

// The open-queue leg's readers, all in process.

// openQueueApproved reads the approved-but-unstarted queue in process.
//
// A non-zero exit or unparseable stdout is an error, never an empty result — the
// `unknown`-is-not-`0` rule.
func openQueueApproved(ctx context.Context, tasksDir string) (openqueue.ApprovedPayload, error) {
	var stdout, stderr bytes.Buffer
	deps := approvednotstarted.DefaultDeps()
	deps.Stdout = &stdout
	deps.Stderr = &stderr
	deps.Context = ctx
	var payload openqueue.ApprovedPayload
	start := time.Now()
	code := approvednotstarted.Main([]string{"--tasks-dir", tasksDir, "--json"}, deps)
	glog.V(2).Infof(
		"in-process approved-not-started tasks_dir=%s exit=%d stdout_bytes=%d elapsed_ms=%d",
		tasksDir, code, stdout.Len(), time.Since(start).Milliseconds(),
	)
	if code != 0 {
		detail := openQueueLastLine(stderr.String())
		if detail == "" {
			detail = openQueueLastLine(stdout.String())
		}
		if detail == "" {
			detail = fmt.Sprintf("exit %d", code)
		}
		return payload, errors.Errorf(ctx, "%s", detail)
	}
	if err := json.Unmarshal(stdout.Bytes(), &payload); err != nil {
		return payload, errors.Errorf(ctx, "unparseable output from approved-not-started")
	}
	return payload, nil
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
