// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package sessioncensus

import (
	"bytes"
	"context"
	"encoding/json"
	stderrors "errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/bborbe/claude-supervisor/pkg/reapcloser"
	"github.com/bborbe/claude-supervisor/pkg/sessionactivity"
	"github.com/bborbe/errors"
)

const (
	// DefaultActivityTimeout bounds the activity probe. It reads every
	// transcript under ~/.claude/projects, which is the slowest read in the
	// run; the Python allowed 120 s and the daemon must not exceed it.
	DefaultActivityTimeout = 120 * time.Second
	// DefaultCloserTimeout bounds one closer invocation. It is per session,
	// not for the whole run.
	DefaultCloserTimeout = 30 * time.Second
)

// activityPayload mirrors `session-activity.py --json`'s keys verbatim.
type activityPayload struct {
	WindowMin                 int            `json:"window_min"`
	Counts                    map[string]int `json:"counts"`
	IdleTotal                 int            `json:"idle_total"`
	IdleExcludingTestSessions int            `json:"idle_excluding_test_sessions"`
	TestSessionRule           struct {
		Prefixes []string `json:"prefixes"`
		Pattern  string   `json:"pattern"`
	} `json:"test_session_rule"`
	Sessions []struct {
		Sid         string `json:"sid"`
		Name        string `json:"name"`
		Bucket      string `json:"bucket"`
		TestSession bool   `json:"test_session"`
	} `json:"sessions"`
}

// ActivityReader reads the session-activity census in-process and decodes its
// JSON payload.
//
// It is in-process: the classifier lives in pkg/sessionactivity, the port of
// the installed session-activity script, so no interpreter starts on the census
// path and no argv or timeout can drift from the fleet's rule.
type ActivityReader struct {
	// WindowMin is the activity window in minutes; 0 means 15.
	WindowMin int
	// Collect produces the JSON payload; nil runs the sessionactivity
	// production collector in-process.
	Collect func(ctx context.Context, windowMin int) ([]byte, error)
	// Timeout bounds the read; 0 means DefaultActivityTimeout.
	Timeout time.Duration
}

// Read runs the probe once.
func (r ActivityReader) Read(ctx context.Context) (Activity, error) {
	windowMin := r.WindowMin
	if windowMin == 0 {
		windowMin = sessionactivity.DefaultWindowMin
	}
	timeout := r.Timeout
	if timeout == 0 {
		timeout = DefaultActivityTimeout
	}
	collect := r.Collect
	if collect == nil {
		collect = func(ctx context.Context, windowMin int) ([]byte, error) {
			return sessionactivity.JSON(ctx, windowMin, sessionactivity.DefaultConfig())
		}
	}
	readCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	// The payload is the JSON form: the decoder below reads the same keys the
	// Python's `--json` printed.
	out, err := collect(readCtx, windowMin)
	if err != nil {
		return Activity{}, errors.Wrap(ctx, err, "run session-activity")
	}
	return decodeActivity(ctx, out)
}

// decodeActivity decodes the probe payload, naming the first 200 bytes of
// stdout when it is not JSON.
func decodeActivity(ctx context.Context, out []byte) (Activity, error) {
	var payload activityPayload
	if err := json.Unmarshal(out, &payload); err != nil {
		snippet := string(out)
		if len(snippet) > 200 {
			snippet = snippet[:200]
		}
		return Activity{}, errors.Wrapf(ctx, err, "decode session-activity output: %q", snippet)
	}
	activity := Activity{
		WindowMin:                 payload.WindowMin,
		Counts:                    payload.Counts,
		IdleTotal:                 payload.IdleTotal,
		IdleExcludingTestSessions: payload.IdleExcludingTestSessions,
		RulePrefixes:              payload.TestSessionRule.Prefixes,
		RulePattern:               payload.TestSessionRule.Pattern,
		Sessions:                  make([]ActivitySession, 0, len(payload.Sessions)),
	}
	for _, session := range payload.Sessions {
		activity.Sessions = append(activity.Sessions, ActivitySession{
			SessionID:   session.Sid,
			Name:        session.Name,
			Bucket:      session.Bucket,
			TestSession: session.TestSession,
		})
	}
	return activity, nil
}

// Closer exit codes, reap-closer.py's own vocabulary. They are the verdict,
// not an error: a PARKED exit is a successful classification.
const (
	CloserClosed     = 0
	CloserOpen       = 1
	CloserUnreadable = 2
	CloserParked     = 3
)

// DailyExitRunner runs one command and reports its exit code. A non-zero exit
// is a verdict; only a spawn failure or an exhausted bound is an error.
// Same shape as pkg/sweepgate.ExitRunner.
type DailyExitRunner interface {
	Run(ctx context.Context, name string, args ...string) ([]byte, int, error)
}

// DailyExecRunner is the production runner.
type DailyExecRunner struct{}

// Run runs the command. A non-zero exit is NOT an error; only a spawn failure
// is. stdout is captured; stderr is not, because the closer's verdict is its
// exit code and its one line of text.
func (DailyExecRunner) Run(ctx context.Context, name string, args ...string) ([]byte, int, error) {
	var stdout bytes.Buffer
	command := exec.CommandContext(ctx, name, args...) //nolint:gosec // argv is fixed by the caller, never user input
	command.Stdout = &stdout
	err := command.Run()
	if err == nil {
		return stdout.Bytes(), 0, nil
	}
	var exitErr *exec.ExitError
	if stderrors.As(err, &exitErr) {
		return stdout.Bytes(), exitErr.ExitCode(), nil
	}
	return stdout.Bytes(), -1, err
}

// CloserReader answers the fleet's own closer question about one session.
//
// It is in-process: the classifier lives in pkg/reapcloser, the port of
// scripts/reap-closer.py, so no interpreter starts per session and no argv or
// timeout can drift from the fleet's rule. Re-deriving the rule here stays
// forbidden — a second classifier drifts from the one the fleet reaps on.
type CloserReader struct {
	// ProjectsDir is the transcript root. Empty means ~/.claude/projects.
	ProjectsDir string
}

// Verdict returns the classifier's verdict code and its own text for one session.
//
// The codes are the reference's own vocabulary: 0 closed, 1 open, 2 unreadable,
// 3 parked. A PARKED verdict is a successful classification, not an error.
func (r CloserReader) Verdict(_ context.Context, sessionID string) (int, string, error) {
	projectsDir := r.ProjectsDir
	if projectsDir == "" {
		projectsDir = defaultProjectsDir()
	}
	verdict, text := reapcloser.Classify(sessionID, projectsDir)
	return closerCode(verdict), text, nil
}

// closerCode maps a verdict to the reference's exit code.
func closerCode(verdict string) int {
	switch verdict {
	case reapcloser.Closed:
		return CloserClosed
	case reapcloser.Open:
		return CloserOpen
	case reapcloser.Parked:
		return CloserParked
	default:
		return CloserUnreadable
	}
}

// defaultProjectsDir is the transcript root the reference reads when
// REAP_CLOSER_PROJECTS_DIR is unset.
func defaultProjectsDir() string {
	home, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	return filepath.Join(home, ".claude", "projects")
}

// ParkedReason returns the reason a live idle session is NOT closable, or ""
// when a manager could have closed it. The order is the Python's and is
// load-bearing for the reason text only: a page fact is cheaper to read than
// a transcript scan, so it is reported first.
func ParkedReason(
	ctx context.Context, anchor *Anchor, closer DailyCloserSource, sessionID, today string,
) (string, error) {
	if anchor != nil && anchor.Status == "hold" {
		return "parked: `status: hold` on " + pageName(anchor), nil
	}
	if anchor != nil && futureDefer(anchor.DeferDate, today) {
		return "parked: `defer_date " + anchor.DeferDate[:10] + "` on " + pageName(anchor), nil
	}
	exitCode, text, err := closer.Verdict(ctx, sessionID)
	if err != nil {
		return "", err
	}
	text = strings.TrimSpace(text)
	switch exitCode {
	case CloserParked:
		return "parked — " + text, nil
	case CloserClosed:
		return "already closed — " + text, nil
	case CloserUnreadable:
		return "unreadable — " + text, nil
	case CloserOpen:
		return "", nil
	default:
		return "", nil
	}
}

// pageName is the page's title, or "-" when the title is empty (the same
// convention the entry uses for a session name).
func pageName(anchor *Anchor) string {
	if anchor == nil || anchor.Title == "" {
		return "-"
	}
	return anchor.Title
}

// futureDefer reports whether value's date part is after today. A bare date
// and the RFC3339 form compare identically; a value too short to carry a date
// is not a future defer.
func futureDefer(value, today string) bool {
	if len(value) < 10 {
		return false
	}
	prefix := value[:10]
	if _, err := time.Parse("2006-01-02", prefix); err != nil {
		return false
	}
	return prefix > today
}
