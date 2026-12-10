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
	"strconv"
	"strings"
	"time"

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

// ActivityReader runs `session-activity.py --json` and decodes its payload.
type ActivityReader struct {
	// Script is the installed probe; empty resolves
	// ~/.local/bin/session-activity.py. The installed copy is the one the
	// fleet's own install step keeps in sync.
	Script string
	// Python is the interpreter, default "python3".
	Python  string
	Runner  CommandRunner
	Timeout time.Duration
}

// Read runs the probe once.
func (r ActivityReader) Read(ctx context.Context) (Activity, error) {
	script, err := r.resolveScript(ctx)
	if err != nil {
		return Activity{}, err
	}
	python := r.Python
	if python == "" {
		python = "python3"
	}
	runner := r.Runner
	if runner == nil {
		runner = ExecCommandRunner{}
	}
	timeout := r.Timeout
	if timeout == 0 {
		timeout = DefaultActivityTimeout
	}
	// `--json` is load-bearing: without it the probe prints a human table and
	// the decode fails, turning a healthy fleet into a failed run.
	out, err := runner.Run(ctx, Command{
		Name:    python,
		Args:    []string{script, "--json"},
		Timeout: timeout,
	})
	if err != nil {
		return Activity{}, errors.Wrap(ctx, err, "run session-activity")
	}
	return decodeActivity(ctx, out)
}

// resolveScript resolves the activity probe's path.
func (r ActivityReader) resolveScript(ctx context.Context) (string, error) {
	if r.Script != "" {
		return r.Script, nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", errors.Wrap(ctx, err, "resolve session-activity.py")
	}
	return filepath.Join(home, ".local", "bin", "session-activity.py"), nil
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

// CloserReader asks the fleet's own closer classifier about one session.
// Re-deriving its rule here is forbidden: a second classifier drifts from the
// one the fleet reaps on.
type CloserReader struct {
	// Script is reap-closer.py; empty resolves
	// <marketplace>/claude-supervisor/scripts/reap-closer.py via
	// defaultPluginDir, which this package already has.
	Script  string
	Python  string
	Runner  DailyExitRunner
	Timeout time.Duration
}

// Verdict returns the classifier's exit code and its own text for one session.
// An exit outside 0..3 folds to CloserUnreadable and its text falls back to
// "reap-closer exit <n>" when the classifier printed nothing.
func (r CloserReader) Verdict(ctx context.Context, sessionID string) (int, string, error) {
	script, err := r.resolveScript(ctx)
	if err != nil {
		return CloserUnreadable, "", err
	}
	python := r.Python
	if python == "" {
		python = "python3"
	}
	runner := r.Runner
	if runner == nil {
		runner = DailyExecRunner{}
	}
	timeout := r.Timeout
	if timeout == 0 {
		timeout = DefaultCloserTimeout
	}
	// The bound must be owned here, not inherited from the runner: a
	// context-kill is an *exec.ExitError with ExitCode() == -1, which the
	// runner reports as (-1, nil) — an exit code, not an error. Checking the
	// run context after Run turns that into a failed run instead.
	runCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	out, exitCode, err := runner.Run(runCtx, python, script, sessionID)
	if err != nil {
		return CloserUnreadable, "", errors.Wrapf(ctx, err, "run reap-closer %s", sessionID)
	}
	if runCtx.Err() != nil {
		return CloserUnreadable, "", errors.Wrapf(
			ctx, runCtx.Err(), "reap-closer %s exceeded %s", sessionID, timeout)
	}
	originalExit := exitCode
	if exitCode < CloserClosed || exitCode > CloserParked {
		exitCode = CloserUnreadable
	}
	text := strings.TrimSpace(string(out))
	if text == "" {
		text = "reap-closer exit " + strconv.Itoa(originalExit)
	}
	return exitCode, text, nil
}

// resolveScript resolves the closer classifier's path.
func (r CloserReader) resolveScript(ctx context.Context) (string, error) {
	if r.Script != "" {
		return r.Script, nil
	}
	marketplaceDir := defaultPluginDir("marketplaces", "")
	if marketplaceDir == "" {
		return "", errors.Errorf(ctx, "resolve reap-closer.py: home directory unavailable")
	}
	return filepath.Join(marketplaceDir, "scripts", "reap-closer.py"), nil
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
