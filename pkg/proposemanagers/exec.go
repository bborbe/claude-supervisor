// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package proposemanagers

import (
	"bytes"
	"context"
	"os/exec"
	"time"
)

// commandOptions are one subprocess invocation's environment.
type commandOptions struct {
	env     []string
	dir     string
	timeout time.Duration
}

// commandResult is the captured streams and exit code.
type commandResult struct {
	stdout string
	stderr string
	exit   int
	err    error
}

// runCommand runs one command, capturing both streams. A non-zero exit is a result,
// not an error; err carries only a failure to start the process or a timeout — the
// Python's `OSError` and `subprocess.SubprocessError`.
func runCommand(
	ctx context.Context,
	name string,
	args []string,
	options commandOptions,
) commandResult {
	runCtx := ctx
	if options.timeout > 0 {
		var cancel context.CancelFunc
		runCtx, cancel = context.WithTimeout(ctx, options.timeout)
		defer cancel()
	}
	cmd := exec.CommandContext(runCtx, name, args...)
	if options.dir != "" {
		cmd.Dir = options.dir
	}
	if options.env != nil {
		cmd.Env = options.env
	}
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	err := cmd.Run()
	if err == nil {
		return commandResult{stdout: stdout.String(), stderr: stderr.String(), exit: 0}
	}
	if runCtx.Err() != nil {
		return commandResult{stdout: stdout.String(), stderr: stderr.String(), exit: -1, err: err}
	}
	var exitErr *exec.ExitError
	if ok := asExitError(err, &exitErr); ok {
		return commandResult{
			stdout: stdout.String(), stderr: stderr.String(), exit: exitErr.ExitCode(),
		}
	}
	return commandResult{stdout: stdout.String(), stderr: stderr.String(), exit: -1, err: err}
}

// asExitError unwraps an `*exec.ExitError` without importing errors in every file.
func asExitError(err error, target **exec.ExitError) bool {
	exitErr, ok := err.(*exec.ExitError)
	if !ok {
		return false
	}
	*target = exitErr
	return true
}
