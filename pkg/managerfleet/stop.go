// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package managerfleet

import (
	"context"
	"encoding/json"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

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
	// StopRefusedPageUnreadable is a page whose claude_session_id could not be
	// read. That read runs first and is the page-existence check, so nothing is
	// written: no marker, no flag change, no close.
	StopRefusedPageUnreadable = "refused:page-unreadable"
	// StopRefusedCloseUnrunnable is a close-worker.py that could not be run or did
	// not finish.
	StopRefusedCloseUnrunnable = "refused:close-worker-unrunnable"
)

// The step names a stop reports, in the order they run.
const (
	StopStepReadSession   = "read-session"
	StopStepMarker        = "stop-marker"
	StopStepTaskStanddown = "task-standdown"
	StopStepGoalStanddown = "goal-standdown"
	StopStepClearFlag     = "clear-flag"
	StopStepClose         = "close"
)

const (
	// StopTimeout bounds one whole stop once the slot is held. close-worker.py
	// alone is allowed CloseWorkerTimeout (3 min); around it sit three script
	// runs and two vault-cli calls. The bound is detached from the request, so a
	// client that disconnects cannot kill close-worker.py halfway.
	StopTimeout = 4 * time.Minute
	// MaxStopFieldBytes caps the vault and the name of one stop request.
	MaxStopFieldBytes = 512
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
//
// One drive, one park or one stop runs at a time: the stop takes the Driver's
// slot, as Parker.Park does, so it never closes a session a drive is typing into
// or a park is closing.
type Stopper struct {
	// Driver is the daemon's drive; the stop takes its slot.
	Driver *Driver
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
	result, err := s.Stop(ctx, request.Vault, request.Kind, request.Name)
	if err != nil {
		return nil, errors.Wrapf(ctx, err, "stop %s %q", request.Kind, request.Name)
	}
	encoded, err := json.Marshal(result)
	if err != nil {
		return nil, errors.Wrapf(ctx, err, "marshal stop result")
	}
	return encoded, nil
}

// validateStopRequest refuses a request that names no page, an unknown kind, a
// value that could be read as a flag or split a line, or a vault or name longer
// than MaxStopFieldBytes.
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
	if len(request.Vault) > MaxStopFieldBytes {
		return errors.Wrapf(ctx, pkg.ErrInvalidStopRequest, "vault is %d bytes, over %d",
			len(request.Vault), MaxStopFieldBytes)
	}
	if len(request.Name) > MaxStopFieldBytes {
		return errors.Wrapf(ctx, pkg.ErrInvalidStopRequest, "name is %d bytes, over %d",
			len(request.Name), MaxStopFieldBytes)
	}
	return nil
}

// Stop stops one page and says what happened.
//
// It waits for the Driver's slot as Parker.Park does; a request whose context
// ends while it is queued gets an error and nothing is written. That, and a
// Stopper with no Driver, are the only errors: once the slot is held every
// failure is a step that reports it.
//
// With the slot held the whole stop runs under StopTimeout, detached from the
// request's cancellation, so a client that disconnects cannot stop it between
// the markers and the close.
func (s *Stopper) Stop(ctx context.Context, vault, kind, name string) (StopResult, error) {
	if s.Driver == nil {
		return StopResult{}, errors.Errorf(ctx, "stop has no driver slot configured")
	}
	if err := s.Driver.acquire(ctx); err != nil {
		return StopResult{}, errors.Wrapf(ctx, err, "queue stop of %s %q", kind, name)
	}
	defer s.Driver.release()
	bounded, cancel := context.WithTimeout(context.WithoutCancel(ctx), StopTimeout)
	defer cancel()
	return s.stop(bounded, vault, kind, name), nil
}

// stop is Stop with the slot held and the bound applied.
func (s *Stopper) stop(ctx context.Context, vault, kind, name string) StopResult {
	result := StopResult{Vault: vault, Kind: kind, Name: name, Steps: []StopStep{}}

	// 1. The page's recorded session. It runs first because it is the
	// page-existence check: a page that cannot be read gets nothing written.
	read := s.runVaultCLI(ctx, StopStepReadSession,
		"--vault", vault, kind, "get", "--", name, "claude_session_id")
	result.Steps = append(result.Steps, read)
	if !read.OK {
		result.Result = StopRefusedPageUnreadable
		result.Detail = read.Output
		return result
	}
	result.SessionID = read.Output

	// 2. The stand-down markers. A `--key=value` argv keeps a name that begins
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

	// 3. The page's own flag. `--by` is accepted for task and goal only.
	flagArgs := []string{"--vault", vault, kind, "set"}
	if kind != "topic" {
		flagArgs = append(flagArgs, "--by", "operator")
	}
	flagArgs = append(flagArgs, "--", name, "flag", "false")
	result.Steps = append(result.Steps, s.runVaultCLI(ctx, StopStepClearFlag, flagArgs...))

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
		return StopStep{Step: step, Output: joinOutput(err.Error(), run.Stderr)}
	}
	output := strings.TrimSpace(run.Stdout)
	if run.ExitCode != 0 {
		output = joinOutput(output, run.Stderr)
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

// runVaultCLI runs one vault-cli verb. A failed run's output carries vault-cli's
// own stderr, so the real reason reaches the caller.
func (s *Stopper) runVaultCLI(ctx context.Context, step string, args ...string) StopStep {
	if s.VaultCLI == nil {
		return StopStep{Step: step, Output: "vault-cli runner is not configured"}
	}
	out, err := s.VaultCLI.Run(ctx, "vault-cli", args...)
	if err != nil {
		var stderr string
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) {
			stderr = string(exitErr.Stderr)
		}
		return StopStep{Step: step, Output: joinOutput(err.Error(), stderr)}
	}
	return StopStep{Step: step, OK: true, Output: strings.TrimSpace(string(out))}
}

// joinOutput appends a non-empty stderr to a step's output, one per line.
func joinOutput(output, stderr string) string {
	output = strings.TrimSpace(output)
	stderr = strings.TrimSpace(stderr)
	if stderr == "" {
		return output
	}
	if output == "" {
		return stderr
	}
	return output + "\n" + stderr
}
