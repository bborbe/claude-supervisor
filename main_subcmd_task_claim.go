// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"time"

	"github.com/bborbe/claude-supervisor/pkg/managerfor"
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

// taskClaimManagerFor asks `claude-wrapper manager-for` which live manager owns
// a goal, in process.
//
// ⚠️ **Not re-derived.** `pkg/managerfor` is the one ownership rule
// (`fleetboard.ManagerForGoal`), and a second definition here would disagree with
// the approval gate's. A non-zero exit is UNKNOWN, never "no manager".
func taskClaimManagerFor(goal, vault string) (string, bool, string) {
	ctx, cancel := context.WithTimeout(context.Background(), taskClaimProbeTimeout)
	defer cancel()
	var stdout, stderr bytes.Buffer
	deps := managerfor.DefaultDeps()
	deps.Stdout = &stdout
	deps.Stderr = &stderr
	deps.Context = ctx
	code := managerfor.Main([]string{"--goal", goal, "--vault", vault, "--json"}, deps)
	if ctx.Err() == context.DeadlineExceeded {
		return "", false, "manager-for did not answer in 30s (fleet UNKNOWN)"
	}
	if code != 0 {
		detail := strings.TrimSpace(stderr.String())
		if detail == "" {
			detail = strings.TrimSpace(stdout.String())
		}
		return "", false, fmt.Sprintf("manager-for exited %d (fleet UNKNOWN): %s", code, detail)
	}
	var answer struct {
		Manager *string `json:"manager"`
	}
	if err := json.Unmarshal(stdout.Bytes(), &answer); err != nil {
		return "", false, "manager-for emitted unparseable output"
	}
	manager := ""
	if answer.Manager != nil {
		manager = *answer.Manager
	}
	return manager, true, ""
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
