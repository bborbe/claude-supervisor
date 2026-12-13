// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"time"

	"github.com/bborbe/claude-supervisor/pkg"
	"github.com/bborbe/claude-supervisor/pkg/taskclaim"
)

// `claude-wrapper task-claim` — the task-claim ledger. Registered through the shared
// dispatcher in `main_subcommands.go`.

const (
	// taskClaimProbeTimeout bounds one instrument call. Both are local subprocesses,
	// so a slow answer means the instrument is wedged.
	taskClaimProbeTimeout = 30 * time.Second
	// taskClaimVaultCLIDefault is the binary the assignee write goes through.
	taskClaimVaultCLIDefault = "vault-cli"
)

// init registers the helper with the subcommand dispatcher.
func init() {
	registerSubcommand("task-claim", func(argv []string) int {
		return runTaskClaim(argv, os.Stdout, os.Stderr)
	})
}

// runTaskClaim is `task-claim claim|start|release|list …`.
func runTaskClaim(argv []string, out, errOut *os.File) int {
	deps := taskclaim.Deps{
		ManagerFor:  taskClaimManagerFor,
		SetAssignee: taskClaimSetAssignee,
		Now:         taskclaim.NowUTC,
	}
	return taskclaim.Run(argv, out, errOut, os.Getenv(taskclaim.LedgerEnv), deps)
}

// taskClaimManagerFor asks `manager-for.py` which live manager owns a goal.
//
// ⚠️ **Exec'd, not re-derived.** `manager-for.py` is the one ownership rule
// (`manager_for_goal` via `session-liveness.py`), and a second definition here would
// disagree with the approval gate's. A non-zero exit is UNKNOWN, never "no manager".
func taskClaimManagerFor(goal, vault string) (string, bool, string) {
	script := expandHome(pkg.SupervisorScriptsDir + "/manager-for.py")
	command := exec.Command(pkg.PythonBin, script, "--goal", goal, "--vault", vault, "--json") //nolint:gosec // fixed interpreter and script
	var stdout, stderr bytes.Buffer
	command.Stdout = &stdout
	command.Stderr = &stderr
	if err := command.Start(); err != nil {
		return "", false, "manager-for.py did not run: " + err.Error()
	}
	done := make(chan error, 1)
	go func() { done <- command.Wait() }()
	select {
	case err := <-done:
		if err != nil {
			detail := stderr.String()
			if detail == "" {
				detail = stdout.String()
			}
			// ⚠️ The CODE, not "non-zero": the Python prints `exited %d`, the fixture
			// records it, and a caller reading the refusal needs to tell an unreadable
			// fleet (2) from a crashed probe (127).
			code := 127
			var exitErr *exec.ExitError
			if asExitError(err, &exitErr) {
				code = exitErr.ExitCode()
			}
			return "", false, fmt.Sprintf("manager-for.py exited %d (fleet UNKNOWN): %s",
				code, strings.TrimSpace(detail))
		}
	case <-time.After(taskClaimProbeTimeout):
		_ = command.Process.Kill()
		<-done
		return "", false, "manager-for.py did not answer in 30s (fleet UNKNOWN)"
	}
	var answer struct {
		Manager string `json:"manager"`
	}
	if err := json.Unmarshal(stdout.Bytes(), &answer); err != nil {
		return "", false, "manager-for.py emitted unparseable output"
	}
	return answer.Manager, true, ""
}

// taskClaimSetAssignee runs the vault write the claim rolls back on.
func taskClaimSetAssignee(vault, task, manager string) (int, string) {
	binary := os.Getenv(taskclaim.VaultCLIEnv)
	if binary == "" {
		binary = taskClaimVaultCLIDefault
	}
	command := exec.Command(binary, "--vault", vault, "task", "set", task, "assignee", manager) //nolint:gosec // fixed binary, operator-supplied task
	var stdout, stderr bytes.Buffer
	command.Stdout = &stdout
	command.Stderr = &stderr
	if err := command.Start(); err != nil {
		return 127, "vault-cli did not run: " + err.Error()
	}
	done := make(chan error, 1)
	go func() { done <- command.Wait() }()
	select {
	case err := <-done:
		detail := stderr.String()
		if detail == "" {
			detail = stdout.String()
		}
		if err != nil {
			var exitErr *exec.ExitError
			if asExitError(err, &exitErr) {
				return exitErr.ExitCode(), strings.TrimSpace(detail)
			}
			return 127, strings.TrimSpace(detail)
		}
		return 0, strings.TrimSpace(detail)
	case <-time.After(taskClaimProbeTimeout):
		_ = command.Process.Kill()
		<-done
		return 127, "vault-cli did not answer in 30s"
	}
}

// asExitError narrows a wait error to its exit code without importing errors here.
func asExitError(err error, target **exec.ExitError) bool {
	exitErr, ok := err.(*exec.ExitError)
	if !ok {
		return false
	}
	*target = exitErr
	return true
}
