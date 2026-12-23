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

// taskClaimProbeTimeout bounds the ownership probe; a slow answer means the fleet read
// is wedged.
const taskClaimProbeTimeout = 30 * time.Second

// init registers the helper with the subcommand dispatcher.
func init() {
	registerSubcommand("task-claim", func(argv []string) int {
		return runTaskClaim(argv, os.Stdout, os.Stderr)
	})
}

// runTaskClaim is `task-claim claim|start|release|list …`.
func runTaskClaim(argv []string, out, errOut *os.File) int {
	deps := taskclaim.Deps{
		ManagerFor: taskClaimManagerFor,
		Now:        taskclaim.NowUTC,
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

// asExitError narrows a wait error to its exit code without importing errors here.
func asExitError(err error, target **exec.ExitError) bool {
	exitErr, ok := err.(*exec.ExitError)
	if !ok {
		return false
	}
	*target = exitErr
	return true
}
