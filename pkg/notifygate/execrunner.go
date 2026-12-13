// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package notifygate

import (
	"bytes"
	"context"
	"os/exec"
	"strings"

	"github.com/bborbe/errors"
)

// ExecRunner is the production Runner: it starts the named binary and returns what it printed.
//
// It is the only place a binary is spawned, so it is the one place the Python's `subprocess.run(
// capture_output=True, text=True)` contract has to be reproduced: stdout and stderr are captured
// separately, and a non-zero exit is a RESULT rather than an error — the callers decide what a
// non-zero code means, and folding it into `err` would lose the code they branch on.
//
// ⚠️ **`err` is reserved for "could not start"**, which is the Python's `OSError`: a missing binary
// is the ordinary fresh-machine failure and each caller names that remedy itself.
func ExecRunner(ctx context.Context, name string, args []string, stdin string) (Result, error) {
	command := exec.CommandContext(ctx, name, args...) // #nosec G204 -- the argv is built by this package.
	var stdout, stderr bytes.Buffer
	command.Stdout = &stdout
	command.Stderr = &stderr
	if stdin != "" {
		command.Stdin = strings.NewReader(stdin)
	}
	runErr := command.Run()
	result := Result{Stdout: stdout.String(), Stderr: stderr.String()}
	if runErr == nil {
		return result, nil
	}
	var exitErr *exec.ExitError
	if errors.As(runErr, &exitErr) {
		result.ExitCode = exitErr.ExitCode()
		return result, nil
	}
	return Result{}, errors.Wrapf(ctx, runErr, "run %s", name)
}
