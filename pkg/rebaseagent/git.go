// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package rebaseagent

import (
	"strconv"
	"strings"
	"time"
)

// DefaultTimeout bounds one subprocess call.
const DefaultTimeout = 300 * time.Second

// Result is one command's outcome.
type Result struct {
	Stdout   string
	Stderr   string
	ExitCode int
}

// Runner runs one command in a directory. It is injected so the git layer is testable without
// a repository.
type Runner func(cmd []string, cwd string) (Result, error)

// Run is one command, refusing a timeout or a failed `check` with a reason that names the
// command — the reason ends up in the round's output, so it has to be legible on its own.
func Run(run Runner, cmd []string, cwd string, check bool) (Result, error) {
	result, err := run(cmd, cwd)
	if err != nil {
		return Result{}, ErrRefusal(strings.Join(cmd, " ") + " timed out after " +
			strconv.Itoa(int(DefaultTimeout/time.Second)) + "s")
	}
	if check && result.ExitCode != 0 {
		return Result{}, ErrRefusal(strings.Join(cmd, " ") + " failed (" +
			strconv.Itoa(result.ExitCode) + "): " + strings.TrimSpace(result.Stderr))
	}
	return result, nil
}

// Git is one `git -C <repo> …` invocation.
func Git(run Runner, repoPath string, check bool, args ...string) (Result, error) {
	cmd := append([]string{"git", "-C", repoPath}, args...)
	return Run(run, cmd, "", check)
}
