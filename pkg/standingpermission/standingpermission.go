// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

// Package standingpermission is the Go home of `scripts/standing-permission.py`: the
// asking half of the standing-grant pair.
//
// A session that hits the same gate repeatedly costs one operator answer per hit.
// `request` posts ONE attention card for a permission key and, after
// `ANSWERED: yes, standing`, writes the grant to
// `$XDG_STATE_HOME/claude-supervisor/standing-permissions/<key>.json`. `check` is the
// consuming half — the rule that would refuse, or the caller that would park, reads it
// and proceeds without a second card.
//
//	request --key <key> --tool <tool> --input <value> [--action <label>] [--wait N]
//	check   --key <key> --tool <tool> --input <value>
//	revoke  --key <key>
//	show    [--key <key>]
//
// **The guard is the existing classifier, never a second one.** The target action is
// classified through `pkg/permissiontier`, the same verdict `claude-wrapper
// permission-tier` prints. A request whose action classifies `operator` is REFUSED and
// nothing is written; `check` re-runs the classifier on the LIVE call, so a
// hand-written store file cannot release one either. Anything the classifier cannot
// take apart is `operator` too, and is refused the same way.
//
// **The store is outside the vault, deliberately.** A grant under the service state
// root is a session-surviving local fact and carries no redaction risk.
//
// **A `no`, an unanswered card, a decline, a hidden card or an unattributable answer
// all leave today's gate exactly as it was** — nothing is written. Only `ANSWERED:`
// with the standing option releases anything.
//
// Exit codes: 0 granted, 1 not granted, 2 refused (bad argument or an operator-only
// request), 3 pending (the card is still unanswered — never a release).
package standingpermission

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"
	"time"

	bberrors "github.com/bborbe/errors"

	"github.com/bborbe/claude-supervisor/pkg/attentionaskbin"
	"github.com/bborbe/claude-supervisor/pkg/permissiontier"
)

// The option the operator picks to grant. Compared verbatim against the polled
// answer, so a reworded option is a change to both halves or to neither.
const (
	StandingOption = "yes, standing"
	DeclineOption  = "no"
)

// The CLI's exit codes.
const (
	ExitGranted    = 0
	ExitNotGranted = 1
	ExitRefused    = 2
	// ExitPending is a posted card that is still unanswered. Distinct from 0 on
	// purpose: a caller gating on `if request; then run; fi` must NOT release the
	// gate on a timeout.
	ExitPending = 3
)

// pollTimeout bounds one `attention-ask poll` call, matching the Python's 20 s.
const pollTimeout = 20 * time.Second

// ExecResult is one completed attention-ask invocation.
type ExecResult struct {
	Stdout   string
	Stderr   string
	ExitCode int
	// Err is non-nil when the command did not run (missing binary, timeout).
	Err error
}

// ExecFunc runs one attention-ask command and returns its captured result. A zero
// timeout means no timeout.
type ExecFunc func(ctx context.Context, timeout time.Duration, name string, args ...string) ExecResult

// Config carries the seams the subcommand's composition root supplies.
type Config struct {
	// Entries is the permission-tier allowlist (`server/manager-allowlist.json`).
	// Empty is fail-closed: nothing classifies `allowlist`.
	Entries []permissiontier.AllowlistEntry
	// Exec runs the attention-ask client; nil runs the resolved binary.
	Exec ExecFunc
	// AskBin overrides the attention-ask binary; empty resolves
	// STANDING_PERMISSION_ASK, then ATTENTION_ASK_BIN / PATH / ~/.local/bin/attention-ask.
	AskBin string
	// Getenv overrides os.Getenv; nil reads the process environment.
	Getenv func(string) string
	// Now supplies the clock; nil uses time.Now.
	Now func() time.Time
	// Sleep waits between polls; nil uses time.Sleep.
	Sleep func(time.Duration)
}

// Run executes the `standing-permission` subcommand. argv is the argument list after
// the subcommand name (the verb first). It returns the process exit code.
func Run(ctx context.Context, cfg Config, argv []string, out, errOut io.Writer) int {
	r := &runner{cfg: cfg, out: out, errOut: errOut}
	return r.run(ctx, argv)
}

// runner is one invocation of the CLI.
type runner struct {
	cfg    Config
	out    io.Writer
	errOut io.Writer
}

// run dispatches the verb.
func (r *runner) run(ctx context.Context, argv []string) int {
	if len(argv) == 0 {
		fmt.Fprintln(r.errOut, "standing-permission: a verb is required (request, check, revoke, show)")
		return ExitRefused
	}
	switch argv[0] {
	case "request":
		return r.runRequest(ctx, argv[1:])
	case "check":
		return r.runCheck(ctx, argv[1:])
	case "revoke":
		return r.runRevoke(argv[1:])
	case "show":
		return r.runShow(argv[1:])
	default:
		fmt.Fprintf(r.errOut, "standing-permission: unknown verb %s\n", pyRepr(argv[0]))
		return ExitRefused
	}
}

// fail prints message and returns code — the Python's `fail`.
func (r *runner) fail(message string, code int) int {
	fmt.Fprintln(r.out, message)
	return code
}

// getenv reads the process environment unless the caller injected one.
func (r *runner) getenv(name string) string {
	if r.cfg.Getenv != nil {
		return r.cfg.Getenv(name)
	}
	return os.Getenv(name)
}

// askBin resolves the attention-ask client binary.
func (r *runner) askBin() string {
	if strings.TrimSpace(r.cfg.AskBin) != "" {
		return r.cfg.AskBin
	}
	if override := strings.TrimSpace(r.getenv("STANDING_PERMISSION_ASK")); override != "" {
		return override
	}
	return attentionaskbin.Bin()
}

// exec runs one attention-ask command, through the injected Exec or the binary.
func (r *runner) exec(ctx context.Context, timeout time.Duration, name string, args ...string) ExecResult {
	if r.cfg.Exec != nil {
		return r.cfg.Exec(ctx, timeout, name, args...)
	}
	runCtx := ctx
	var cancel context.CancelFunc
	if timeout > 0 {
		runCtx, cancel = context.WithTimeout(ctx, timeout)
		defer cancel()
	}
	cmd := exec.CommandContext(runCtx, name, args...)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	err := cmd.Run()
	result := ExecResult{Stdout: stdout.String(), Stderr: stderr.String()}
	if err == nil {
		return result
	}
	if errors.Is(runCtx.Err(), context.DeadlineExceeded) {
		result.Err = bberrors.Errorf(runCtx, "timed out after %s", timeout)
		result.ExitCode = -1
		return result
	}
	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) {
		result.ExitCode = exitErr.ExitCode()
		return result
	}
	result.Err = err
	result.ExitCode = -1
	return result
}

// classify returns the target call's tier verdict through the ONE classifier.
func (r *runner) classify(tool, value string) permissiontier.Verdict {
	if tool == "Bash" {
		return permissiontier.TierFor(
			"Bash", map[string]any{"command": value}, r.cfg.Entries, permissiontier.Context{})
	}
	jsonText := value
	if jsonText == "" {
		jsonText = "{}"
	}
	var input map[string]any
	if !decodeJSONMap(jsonText, &input) {
		input = map[string]any{"file_path": value}
	}
	return permissiontier.TierFor(tool, input, r.cfg.Entries, permissiontier.Context{})
}

// now returns the runner's clock.
func (r *runner) now() time.Time {
	if r.cfg.Now != nil {
		return r.cfg.Now()
	}
	return time.Now()
}

// sleep waits between polls.
func (r *runner) sleep(d time.Duration) {
	if r.cfg.Sleep != nil {
		r.cfg.Sleep(d)
		return
	}
	time.Sleep(d)
}

// maxInt returns the larger of a and b.
func maxInt(a, b int) int {
	if a > b {
		return a
	}
	return b
}
