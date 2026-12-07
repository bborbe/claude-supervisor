// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package managerfleet

import (
	"context"
	"encoding/json"
	"path/filepath"
	"strings"

	"github.com/bborbe/errors"

	"github.com/bborbe/claude-wrapper/pkg"
)

// The results a stop can answer with, beside a refused close, which is
// `refused:` plus close-worker.py's own token.
const (
	// StopStopped is a page stopped with no session recorded: nothing live to close.
	StopStopped = "stopped"
	// StopClosed is a page stopped and its recorded session closed.
	StopClosed = "closed"
	// StopRefusedSessionUnreadable is a page whose claude_session_id could not be
	// read, so no close was attempted. The markers are written.
	StopRefusedSessionUnreadable = "refused:session-unreadable"
	// StopRefusedCloseUnrunnable is a close-worker.py that could not be run or did
	// not finish.
	StopRefusedCloseUnrunnable = "refused:close-worker-unrunnable"
)

// The step names a stop reports, in the order they run.
const (
	StopStepMarker        = "stop-marker"
	StopStepTaskStanddown = "task-standdown"
	StopStepGoalStanddown = "goal-standdown"
	StopStepClearFlag     = "clear-flag"
	StopStepReadSession   = "read-session"
	StopStepClose         = "close"
)

// The claude-supervisor scripts a stop runs, by file name inside ScriptsDir.
const (
	stopMarkerScript    = "manager-liveness.py"
	taskStanddownScript = "task-standdown.py"
	goalStanddownScript = "goal-standdown.py"
	// standdownStopped is the stand-down scripts' one success verdict.
	standdownStopped = "stopped"
)

// StopStep is one step a stop ran and what it said.
type StopStep struct {
	Step   string `json:"step"`
	OK     bool   `json:"ok"`
	Output string `json:"output"`
}

// StopResult is the answer to one stop.
type StopResult struct {
	Vault     string `json:"vault"`
	Kind      string `json:"kind"`
	Name      string `json:"name"`
	SessionID string `json:"session_id"`
	// Result is `stopped`, `closed` or a `refused:` token.
	Result string `json:"result"`
	// Detail says more where the token alone does not.
	Detail string     `json:"detail"`
	Steps  []StopStep `json:"steps"`
}

// Stopper serves the operator's Stop click on one task, goal or topic page.
//
// It does what `/supervisor:stop <name>` does by name — the stand-down marker,
// plus the page stamp for a task or goal — then clears the page's own flag, reads
// the page's recorded session and closes it behind close-worker.py's guards. There
// is no owner check: the click is the operator's own act.
//
// Every step is idempotent, so a second call re-writes the markers harmlessly and
// retries the close; that is how a Close button retries a refused close.
type Stopper struct {
	// Scripts runs the claude-supervisor marker and stand-down scripts.
	Scripts pkg.ScriptRunner
	// Python is the interpreter the scripts run under.
	Python string
	// ScriptsDir is claude-supervisor's scripts directory: the one close-worker.py
	// sits in.
	ScriptsDir string
	// VaultCLI runs vault-cli for the flag write and the session read.
	VaultCLI pkg.CommandRunner
	// Closer closes the page's recorded session.
	Closer SessionCloser
}

// stopRequest is the body of one stop.
type stopRequest struct {
	Vault string `json:"vault"`
	Kind  string `json:"kind"`
	Name  string `json:"name"`
}

// Serve decodes a `{"vault": "…", "kind": "task|goal|topic", "name": "…"}`
// request, stops that page and returns the result as JSON. A body that is not
// that request wraps pkg.ErrInvalidStopRequest, before anything is written.
func (s *Stopper) Serve(ctx context.Context, body []byte) ([]byte, error) {
	var request stopRequest
	if err := json.Unmarshal(body, &request); err != nil {
		return nil, errors.Wrapf(ctx, pkg.ErrInvalidStopRequest,
			"body is not a JSON stop request: %v", err)
	}
	request.Vault = strings.TrimSpace(request.Vault)
	request.Kind = strings.TrimSpace(request.Kind)
	request.Name = strings.TrimSpace(request.Name)
	if err := validateStopRequest(ctx, request); err != nil {
		return nil, errors.Wrapf(ctx, err, "validate stop request")
	}
	result := s.Stop(ctx, request.Vault, request.Kind, request.Name)
	encoded, err := json.Marshal(result)
	if err != nil {
		return nil, errors.Wrapf(ctx, err, "marshal stop result")
	}
	return encoded, nil
}

// validateStopRequest refuses a request that names no page, an unknown kind, or
// a value that could be read as a flag or split a line.
func validateStopRequest(ctx context.Context, request stopRequest) error {
	switch request.Kind {
	case "task", "goal", "topic":
	default:
		return errors.Wrapf(ctx, pkg.ErrInvalidStopRequest,
			"kind %q is not task, goal or topic", request.Kind)
	}
	if request.Vault == "" || strings.HasPrefix(request.Vault, "-") ||
		strings.ContainsAny(request.Vault, "\r\n\x00") {
		return errors.Wrapf(ctx, pkg.ErrInvalidStopRequest, "vault %q is empty or unsafe",
			request.Vault)
	}
	if request.Name == "" || strings.ContainsAny(request.Name, "\r\n\x00") {
		return errors.Wrapf(ctx, pkg.ErrInvalidStopRequest, "name %q is empty or unsafe",
			request.Name)
	}
	return nil
}

// Stop stops one page and says what happened. It never returns an error: every
// failure is a step that reports it, and the steps after it still run where they
// can.
func (s *Stopper) Stop(ctx context.Context, vault, kind, name string) StopResult {
	result := StopResult{Vault: vault, Kind: kind, Name: name, Steps: []StopStep{}}

	// 1. The stand-down markers. A `--key=value` argv keeps a name that begins
	// with a dash a value.
	result.Steps = append(result.Steps, s.runScript(ctx, StopStepMarker, stopMarkerScript,
		"--stop", "--subject="+name, "--branch="+kind))
	switch kind {
	case "task":
		result.Steps = append(result.Steps, s.runStanddown(ctx, StopStepTaskStanddown,
			taskStanddownScript, "--subject="+name, "--vault="+vault))
	case "goal":
		result.Steps = append(result.Steps, s.runStanddown(ctx, StopStepGoalStanddown,
			goalStanddownScript, "--subject="+name, "--vault="+vault))
	}

	// 2. The page's own flag. `--by` is accepted for task and goal only.
	flagArgs := []string{"--vault", vault, kind, "set"}
	if kind != "topic" {
		flagArgs = append(flagArgs, "--by", "operator")
	}
	flagArgs = append(flagArgs, "--", name, "flag", "false")
	result.Steps = append(result.Steps, s.runVaultCLI(ctx, StopStepClearFlag, flagArgs...))

	// 3. The page's recorded session.
	read := s.runVaultCLI(ctx, StopStepReadSession,
		"--vault", vault, kind, "get", "--", name, "claude_session_id")
	result.Steps = append(result.Steps, read)
	if !read.OK {
		result.Result = StopRefusedSessionUnreadable
		result.Detail = read.Output
		return result
	}
	result.SessionID = read.Output
	if result.SessionID == "" {
		result.Result = StopStopped
		result.Detail = "no claude_session_id recorded: nothing live to close"
		return result
	}

	// 4. The close, behind close-worker.py's own guards.
	result.Result, result.Detail = s.close(ctx, result.SessionID)
	result.Steps = append(result.Steps, StopStep{
		Step:   StopStepClose,
		OK:     result.Result == StopClosed,
		Output: result.Detail,
	})
	return result
}

// close runs the closer and maps its answer onto a result token and detail.
func (s *Stopper) close(ctx context.Context, sessionID string) (string, string) {
	if s.Closer == nil {
		return StopRefusedCloseUnrunnable, "close-worker.py is not configured"
	}
	refusal, detail, err := s.Closer.Close(ctx, sessionID)
	if err != nil {
		return StopRefusedCloseUnrunnable, err.Error()
	}
	if refusal != "" {
		return "refused:" + refusal, detail
	}
	return StopClosed, detail
}

// runScript runs one claude-supervisor script. A non-zero exit is a failed step
// whose output is the script's own verdict line and sentence.
func (s *Stopper) runScript(ctx context.Context, step, script string, args ...string) StopStep {
	if s.Scripts == nil || strings.TrimSpace(s.ScriptsDir) == "" {
		return StopStep{Step: step, Output: "claude-supervisor scripts are not configured"}
	}
	path := filepath.Join(s.ScriptsDir, script)
	run, err := s.Scripts.RunScript(ctx, s.Python, append([]string{path}, args...)...)
	if err != nil {
		return StopStep{Step: step, Output: err.Error()}
	}
	output := strings.TrimSpace(run.Stdout)
	if stderr := strings.TrimSpace(run.Stderr); run.ExitCode != 0 && stderr != "" {
		output = strings.TrimSpace(output + "\n" + stderr)
	}
	return StopStep{Step: step, OK: run.ExitCode == 0, Output: output}
}

// runStanddown runs a page stand-down script. Its first stdout field is the
// verdict; only `stopped` with exit 0 is a stamped page — `no-task`, `no-goal`,
// `ambiguous` and `cannot-tell` are failed steps, never a stamp.
func (s *Stopper) runStanddown(ctx context.Context, step, script string, args ...string) StopStep {
	result := s.runScript(ctx, step, script, args...)
	if !result.OK {
		return result
	}
	first, _, _ := strings.Cut(result.Output, "\n")
	verdict, _, _ := strings.Cut(strings.TrimSpace(first), "\t")
	if verdict != standdownStopped {
		result.OK = false
	}
	return result
}

// runVaultCLI runs one vault-cli verb.
func (s *Stopper) runVaultCLI(ctx context.Context, step string, args ...string) StopStep {
	if s.VaultCLI == nil {
		return StopStep{Step: step, Output: "vault-cli runner is not configured"}
	}
	out, err := s.VaultCLI.Run(ctx, "vault-cli", args...)
	if err != nil {
		return StopStep{Step: step, Output: err.Error()}
	}
	return StopStep{Step: step, OK: true, Output: strings.TrimSpace(string(out))}
}
