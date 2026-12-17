// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package main

import (
	"bytes"
	"context"
	"encoding/json"
	stderrors "errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/bborbe/claude-supervisor/pkg"
	"github.com/bborbe/claude-supervisor/pkg/managerliveness"
	"github.com/bborbe/claude-supervisor/pkg/panewake"
)

func init() {
	registerSubcommand("pane-wake", runPaneWake)
}

// Ported from `scripts/pane-wake.py`: `claude-wrapper pane-wake --session <id> …`.
//
// Dry-run by default: without `--send` it prints the pid→tty→pane join, the guard
// verdict and the exact text it would type, and types nothing. One JSON row per
// requested session on stdout; exit 0 clean, 1 a send did not confirm, 2 a read
// failed or a pane was unreadable.
func runPaneWake(argv []string) int {
	return panewake.Run(context.Background(), argv, os.Stdout, os.Stderr, paneWakeEffects())
}

// paneWakeEffects wires the ported wake to the real readers.
//
// Sibling edges and their Go homes:
//   - wezterm pane list / get-text / send-text — Go (`pkg.NewWeztermPaneList`,
//     `pkg.NewPaneEscapesReader`, exec below)
//   - pane-wake-guard — Go (`pkg.PaneGuardVerdictWithReason`)
//   - plugin-version-census `pane_is_ready` — Go (`pkg.PaneIsReady`)
//   - manager-quiet — Go (`runManagerQuiet`, in-process, `--read-only`)
//   - manager-liveness — Go (`pkg/managerliveness`, in-process)
//   - liveness-oracle `--list --json` — NO Go home yet; exec'd via `pkg.PythonBin`
//   - attention-ask `poll` — NO Go home yet; exec'd via `pkg.PythonBin`
func paneWakeEffects() panewake.Effects {
	scriptsDir := expandHome(pkg.SupervisorScriptsDir)
	attentionDir := os.Getenv("ATTENTION_STATE_DIR")
	if attentionDir == "" {
		attentionDir = expandHome("~/.claude/state/attention")
	}
	workerManagerDir := paneWakeWorkerManagerDir()
	paneList := pkg.NewWeztermPaneList("")
	paneReader := pkg.NewPaneEscapesReader("")

	return panewake.Effects{
		LiveRecords: func(ctx context.Context) ([]panewake.LiveRecord, string) {
			return paneWakeLiveRecords(ctx, scriptsDir)
		},
		Panes: func(ctx context.Context) ([]panewake.Pane, bool) {
			readCtx, cancel := context.WithTimeout(ctx, 20*time.Second)
			defer cancel()
			infos := paneList(readCtx)
			if infos == nil {
				return nil, false
			}
			panes := make([]panewake.Pane, 0, len(infos))
			for _, info := range infos {
				panes = append(panes, panewake.Pane{ID: info.PaneID, TTY: info.TTYName})
			}
			return panes, true
		},
		PIDTTYs: paneWakePIDTTYs,
		ReadPane: func(ctx context.Context, paneID string) *string {
			readCtx, cancel := context.WithTimeout(ctx, 20*time.Second)
			defer cancel()
			return paneReader(readCtx, paneID)
		},
		OpenCard: func(ctx context.Context, sessionID string) *string {
			return panewake.OpenCardFromDir(ctx, sessionID, attentionDir,
				func(pollCtx context.Context, itemID string) *string {
					return paneWakePoll(pollCtx, scriptsDir, itemID)
				})
		},
		SubjectOf: func(sessionID string) (string, string, string, bool) {
			return panewake.SubjectOf(workerManagerDir, sessionID)
		},
		ManagerLiveness: func(ctx context.Context, subject, branch, vaultRoot string) (string, bool) {
			return paneWakeManagerLiveness(ctx, subject, branch, vaultRoot)
		},
		ManagerQuiet: func(ctx context.Context, subject, vaultRoot string) (string, bool) {
			var out, errOut bytes.Buffer
			code := runManagerQuiet([]string{
				"--subject", subject, "--vault", vaultRoot, "--read-only",
			}, &out, &errOut)
			return out.String(), code == 0
		},
		SendText:    paneWakeSendText,
		SelfSession: os.Getenv("CLAUDE_CODE_SESSION_ID"),
		SelfPane:    os.Getenv("WEZTERM_PANE"),
		ObsidianDir: os.Getenv("OBSIDIAN_DIR"),
	}
}

// paneWakeLiveRecords runs `liveness-oracle.py --list --json` — the edge with no Go
// home yet, so it stays the Python instrument via `pkg.PythonBin`.
func paneWakeLiveRecords(
	ctx context.Context,
	scriptsDir string,
) ([]panewake.LiveRecord, string) {
	script := filepath.Join(scriptsDir, "liveness-oracle.py")
	if _, err := os.Stat(script); err != nil {
		return nil, "liveness-oracle.py not found at " + script
	}
	runCtx, cancel := context.WithTimeout(ctx, 60*time.Second)
	defer cancel()
	// #nosec G204 -- fixed interpreter, fixed script path.
	command := exec.CommandContext(runCtx, pkg.PythonBin, script, "--list", "--json")
	var stdout, stderr bytes.Buffer
	command.Stdout = &stdout
	command.Stderr = &stderr
	err := command.Run()
	if err != nil {
		var exitErr *exec.ExitError
		if stderrors.As(err, &exitErr) {
			return nil, fmt.Sprintf("liveness-oracle.py exited %d: %s",
				exitErr.ExitCode(), strings.TrimSpace(stderr.String()))
		}
		return nil, "could not run liveness-oracle.py: " + err.Error()
	}
	var records []panewake.LiveRecord
	if jsonErr := json.Unmarshal(stdout.Bytes(), &records); jsonErr != nil {
		return nil, "liveness-oracle.py emitted unparseable JSON: " + jsonErr.Error()
	}
	return records, ""
}

// paneWakePIDTTYs runs `ps -o pid=,tty= -p <pids>` and parses `pid tty` pairs.
// A non-zero exit is NOT a read failure (Python reads stdout regardless); only an
// exec failure is.
func paneWakePIDTTYs(ctx context.Context, pids []int) (map[int]string, bool) {
	if len(pids) == 0 {
		return map[int]string{}, true
	}
	values := make([]string, 0, len(pids))
	for _, pid := range pids {
		values = append(values, strconv.Itoa(pid))
	}
	runCtx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	// #nosec G204 -- numeric pids read from the liveness records.
	command := exec.CommandContext(runCtx, "ps", "-o", "pid=,tty=", "-p",
		strings.Join(values, ","))
	var stdout bytes.Buffer
	command.Stdout = &stdout
	err := command.Run()
	if err != nil {
		var exitErr *exec.ExitError
		if !stderrors.As(err, &exitErr) {
			return nil, false
		}
	}
	ttys := map[int]string{}
	for _, line := range strings.Split(stdout.String(), "\n") {
		fields := strings.Fields(line)
		if len(fields) != 2 || !allDigits(fields[0]) {
			continue
		}
		pid, convErr := strconv.Atoi(fields[0])
		if convErr != nil {
			continue
		}
		ttys[pid] = fields[1]
	}
	return ttys, true
}

func allDigits(value string) bool {
	if value == "" {
		return false
	}
	for _, char := range value {
		if char < '0' || char > '9' {
			return false
		}
	}
	return true
}

// paneWakePoll runs `attention-ask.py poll <id>` and returns its first stdout line.
func paneWakePoll(ctx context.Context, scriptsDir, itemID string) *string {
	script := filepath.Join(scriptsDir, "attention-ask.py")
	runCtx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	// #nosec G204 -- fixed interpreter, fixed script path.
	command := exec.CommandContext(runCtx, pkg.PythonBin, script, "poll", itemID)
	var stdout, stderr bytes.Buffer
	command.Stdout = &stdout
	command.Stderr = &stderr
	if err := command.Run(); err != nil {
		return nil
	}
	trimmed := strings.TrimSpace(stdout.String())
	if trimmed == "" {
		return nil
	}
	first := strings.SplitN(trimmed, "\n", 2)[0]
	return &first
}

// paneWakeManagerLiveness runs `manager-liveness --state` in-process.
func paneWakeManagerLiveness(
	ctx context.Context,
	subject, branch, vaultRoot string,
) (string, bool) {
	args := []string{"--state", "--subject", subject, "--branch", branch}
	if vaultRoot != "" {
		args = append(args, "--vault", vaultRoot)
	}
	runCtx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	var out, errOut bytes.Buffer
	code := managerliveness.NewRunner(&out, &errOut,
		managerliveness.WithWorkers(pkg.NewEnvLiveWorkerLister())).Run(runCtx, args)
	return out.String(), code == 0
}

// paneWakeSendText types one payload into the pane via `wezterm cli send-text`.
func paneWakeSendText(ctx context.Context, paneID, payload string) (int, error) {
	runCtx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	// #nosec G204 -- argv, never a shell.
	command := exec.CommandContext(runCtx, "wezterm", "cli", "send-text",
		"--pane-id", paneID, "--no-paste", payload)
	err := command.Run()
	if err == nil {
		return 0, nil
	}
	var exitErr *exec.ExitError
	if stderrors.As(err, &exitErr) {
		return exitErr.ExitCode(), nil
	}
	return 0, err
}

// paneWakeWorkerManagerDir resolves the worker-manager record dir, honouring the
// repository's established override order.
func paneWakeWorkerManagerDir() string {
	for _, name := range []string{"SUPERVISOR_WORKER_MANAGER_DIR", "WORKER_MANAGER_STATE_DIR"} {
		if value := os.Getenv(name); value != "" {
			return expandHome(value)
		}
	}
	return expandHome("~/.claude/state/worker-manager")
}
