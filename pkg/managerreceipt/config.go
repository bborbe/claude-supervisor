// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

// Package managerreceipt is the `claude-wrapper manager-receipt` helper — the
// per-round receipt for manager loops. It records what each load-bearing step of
// a round produced and reports the steps a round skipped.
//
// Ported from the retired Python script with identical arguments, stdout, stderr
// wording, exit codes and on-disk state. The long rationale for each rule lives
// with the reference; it is carried here only where the port could silently
// diverge from it.
package managerreceipt

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

// Exit codes.
const (
	ExitOK          = 0
	ExitUsage       = 2
	ExitSkipped     = 11
	ExitDebtOpen    = 12
	ExitInFlight    = 13
	ExitBudgetSpent = 14
	ExitRefused     = 15
	ExitOverBudget  = 16
	ExitNoArtifact  = 17
)

// Positive markers.
const (
	Sentinel           = "INCOMPLETE ROUND"
	RefusedSentinel    = "REFUSED LEG"
	OverBudgetSentinel = "ROUND OVER BUDGET"
	NoArtifactSentinel = "NO-ARTIFACT ROUND"
)

// Config is the state this layer reads and writes. Every path has an environment
// override, so a test or a drill never touches the host's tree.
type Config struct {
	StateDir         string
	HandbackDir      string
	LivenessStateDir string
	SessionsDir      string
	ProjectsRoot     string
	PredispatchDir   string
	WrapperBin       string
}

// ConfigFromEnv resolves the configuration from the environment the way the
// reference module does at import time. A set-but-empty variable is honoured as
// empty, exactly like `os.environ.get(name, default)`.
func ConfigFromEnv(lookup func(string) (string, bool)) Config {
	pick := func(name, fallback string) string {
		if value, ok := lookup(name); ok {
			return expandUser(value)
		}
		return expandUser(fallback)
	}
	sessions := expandUser("~/.claude/sessions")
	if value, ok := lookup("SUPERVISOR_SESSIONS_DIR"); ok && value != "" {
		sessions = expandUser(value)
	}
	wrapper := expandUser("/opt/homebrew/bin/claude-wrapper")
	if value, ok := lookup("CLAUDE_WRAPPER_BIN"); ok && value != "" {
		wrapper = value
	}
	return Config{
		StateDir:         pick("MANAGER_RECEIPT_STATE_DIR", "~/.claude/state/manager-receipts"),
		HandbackDir:      pick("MANAGER_HANDBACK_STATE_DIR", "~/.claude/state/fleet-handback"),
		LivenessStateDir: pick("MANAGER_LIVENESS_STATE_DIR", "~/.claude/state/sweep-gate"),
		SessionsDir:      sessions,
		ProjectsRoot:     pick("MANAGER_RECEIPT_PROJECTS_ROOT", "~/.claude/projects"),
		PredispatchDir:   pick("MANAGER_PREDISPATCH_STATE_DIR", "~/.claude/state/manager-predispatch"),
		WrapperBin:       wrapper,
	}
}

// Runner is one manager-receipt invocation.
type Runner struct {
	Out io.Writer
	Err io.Writer

	now    func() time.Time
	lookup func(string) (string, bool)
	cfg    Config
}

// Option configures a Runner.
type Option func(*Runner)

// WithClock overrides the wall clock (a test seam).
func WithClock(now func() time.Time) Option {
	return func(r *Runner) {
		if now != nil {
			r.now = now
		}
	}
}

// WithEnvLookup overrides the environment lookup (a test seam).
func WithEnvLookup(lookup func(string) (string, bool)) Option {
	return func(r *Runner) {
		if lookup != nil {
			r.lookup = lookup
		}
	}
}

// NewRunner builds one invocation runner.
func NewRunner(out, errOut io.Writer, opts ...Option) *Runner {
	r := &Runner{
		Out:    out,
		Err:    errOut,
		now:    time.Now,
		lookup: os.LookupEnv,
	}
	for _, opt := range opts {
		opt(r)
	}
	return r
}

// Run executes one invocation with the default runner.
func Run(ctx context.Context, argv []string, out, errOut io.Writer, opts ...Option) int {
	return NewRunner(out, errOut, opts...).Run(ctx, argv)
}

// Run executes one invocation and returns its exit code. argv excludes the
// program name.
func (r *Runner) Run(ctx context.Context, argv []string) int {
	r.cfg = ConfigFromEnv(r.lookup)
	if hasHelp(argv) {
		return printHelp(r.Out)
	}
	opts, err := parseArgs(argv)
	if err != nil {
		return r.usageFail(err.Error())
	}
	code, err := r.dispatch(ctx, opts)
	if err != nil {
		if usage, ok := err.(*usageError); ok {
			return r.usageFail(usage.message)
		}
		return 1
	}
	return code
}

// epoch is the wall clock in float seconds, like `time.time()`.
func (r *Runner) epoch() float64 {
	return float64(r.now().UnixNano()) / 1e9
}

// env returns the environment value or fallback when unset.
func (r *Runner) env(name string) string {
	if value, ok := r.lookup(name); ok {
		return value
	}
	return ""
}

// expandUser resolves a leading `~` against the home directory.
func expandUser(path string) string {
	if path != "~" && !strings.HasPrefix(path, "~/") {
		return path
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return path
	}
	if path == "~" {
		return home
	}
	return filepath.Join(home, path[2:])
}

// runWrapper runs `claude-wrapper <args>` with a timeout and optional environment
// overrides. It returns stdout, exit code and whether the process ran.
func (r *Runner) runWrapper(
	ctx context.Context,
	args []string,
	input string,
	timeout time.Duration,
	envOverride map[string]string,
) (string, string, int, bool) {
	runCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	cmd := exec.CommandContext(runCtx, r.cfg.WrapperBin, args...)
	if input != "" {
		cmd.Stdin = strings.NewReader(input)
	}
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if len(envOverride) > 0 {
		cmd.Env = overrideEnv(os.Environ(), envOverride)
	}
	err := cmd.Run()
	if err == nil {
		return stdout.String(), stderr.String(), 0, true
	}
	if exitErr, ok := err.(*exec.ExitError); ok {
		return stdout.String(), stderr.String(), exitErr.ExitCode(), true
	}
	return "", "", 0, false
}

// overrideEnv replaces keys in the inherited environment.
func overrideEnv(base []string, overrides map[string]string) []string {
	out := make([]string, 0, len(base)+len(overrides))
	for _, entry := range base {
		name, _, _ := strings.Cut(entry, "=")
		if _, replaced := overrides[name]; replaced {
			continue
		}
		out = append(out, entry)
	}
	for name, value := range overrides {
		out = append(out, name+"="+value)
	}
	return out
}

// decodeJSON parses JSON preserving numbers as json.Number so int-vs-float and
// bool checks can match Python's json.loads types.
func decodeJSON(text string) (any, error) {
	decoder := json.NewDecoder(strings.NewReader(text))
	decoder.UseNumber()
	var value any
	if err := decoder.Decode(&value); err != nil {
		return nil, err
	}
	if err := decoder.Decode(&struct{}{}); err != io.EOF {
		if err == nil {
			return nil, errors.New("extra data")
		}
		return nil, err
	}
	return value, nil
}

// marshalReceipt renders a receipt object the way Python's `json.dumps(d)` does.
func marshalReceipt(value any) ([]byte, error) {
	var buffer bytes.Buffer
	encoder := json.NewEncoder(&buffer)
	encoder.SetEscapeHTML(false)
	if err := encoder.Encode(value); err != nil {
		return nil, err
	}
	compact := bytes.TrimRight(buffer.Bytes(), "\n")
	return pySpaceJSON(compact), nil
}

// pySpaceJSON inserts Python's default separators outside string literals.
func pySpaceJSON(compact []byte) []byte {
	out := make([]byte, 0, len(compact)+len(compact)/8)
	inString := false
	escaped := false
	for _, char := range compact {
		if inString {
			out = append(out, char)
			switch {
			case escaped:
				escaped = false
			case char == '\\':
				escaped = true
			case char == '"':
				inString = false
			}
			continue
		}
		switch char {
		case '"':
			inString = true
			out = append(out, char)
		case ':', ',':
			out = append(out, char, ' ')
		default:
			out = append(out, char)
		}
	}
	return out
}
