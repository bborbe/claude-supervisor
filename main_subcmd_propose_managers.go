// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"
	"time"

	"github.com/bborbe/errors"

	"github.com/bborbe/claude-supervisor/pkg"
	"github.com/bborbe/claude-supervisor/pkg/managerliveness"
	"github.com/bborbe/claude-supervisor/pkg/proposemanagers"
)

// `claude-wrapper propose-managers` — propose a manager for a goal that holds
// approved work and no live manager. It is the Go home of
// `scripts/propose-managers.py`.
func init() {
	registerSubcommand("propose-managers", func(argv []string) int {
		return proposemanagers.Main(argv, proposeManagersDeps())
	})
}

// proposeManagersDeps wires the entry point to the real machine.
func proposeManagersDeps() proposemanagers.MainDeps {
	return proposemanagers.MainDeps{
		Stdout:  os.Stdout,
		Stderr:  os.Stderr,
		Context: context.Background(),
		Inputs: proposemanagers.Inputs{
			ResolveCap:   proposeManagersResolveCap,
			LiveManagers: proposeManagersLiveManagers,
			Vaults:       proposeManagersVaults,
			Post:         proposeManagersPost,
			LivenessOk:   proposeManagersLivenessOk,
			Now:          time.Now,
		},
	}
}

// proposeManagersResolveCap reads the supervisor config and resolves the manager
// cap pair through the Go spawn-cap resolver — the same rule the node's
// `resolveMaxManagers` applies.
func proposeManagersResolveCap() (*proposemanagers.Cap, bool) {
	ctx := context.Background()
	home, err := os.UserHomeDir()
	if err != nil {
		home = ""
	}
	path, err := pkg.SupervisorConfigPath(ctx, home, os.Getenv)
	if err != nil {
		fmt.Fprintf(os.Stderr, "UNKNOWN — cannot resolve the config path: %v\n", err)
		return nil, false
	}
	var file pkg.SpawnConfigFile
	raw, readErr := os.ReadFile(path)
	if readErr != nil {
		if !os.IsNotExist(readErr) {
			fmt.Fprintf(os.Stderr, "UNKNOWN — cannot read %s: %v\n", path, readErr)
			return nil, false
		}
	} else {
		if err := json.Unmarshal(raw, &file); err != nil {
			fmt.Fprintf(os.Stderr, "UNKNOWN — cannot read %s: %v\n", path, err)
			return nil, false
		}
		// The loader folds pre-rename spawn keys (e.g. `spawn.maxManagers`) into
		// their current fields, the same fallback the node resolver applies.
		file = pkg.LoadSpawnConfig(ctx, path)
	}
	limits, err := pkg.ResolveMaxManagers(ctx, file, path)
	if err != nil {
		fmt.Fprintf(os.Stderr, "UNKNOWN — %v\n", err)
		return nil, false
	}
	return &proposemanagers.Cap{
		Soft:       limits.Limit,
		Hard:       limits.HardLimit,
		Source:     limits.Source,
		HardSource: limits.HardSource,
	}, true
}

// proposeManagersLiveManagers reads the board once and derives the live manager
// labels and registrations from that single snapshot.
//
// ⚠️ The subprocess call to `fleet-board.py --json` is deliberate: the board
// script's own port row owns that reader, and this leg is its caller, not a
// second library load.
func proposeManagersLiveManagers() (*proposemanagers.LiveManagers, bool) {
	ctx := context.Background()
	script := expandHome(pkg.SupervisorScriptsDir + "/fleet-board.py")
	command := exec.CommandContext(ctx, pkg.PythonBin, script, "--json") //nolint:gosec // fixed interpreter and script
	var stdout bytes.Buffer
	command.Stdout = &stdout
	command.Stderr = io.Discard
	if err := command.Run(); err != nil {
		return nil, false
	}
	labels, ok := proposemanagers.LiveManagerLabels(stdout.String())
	if !ok {
		return nil, false
	}
	registrations := proposemanagers.LiveRegistrations(
		stdout.String(), proposemanagers.WorkerManagerDirFromEnv(os.Getenv),
	)
	return &proposemanagers.LiveManagers{Labels: labels, Registrations: registrations}, true
}

// proposeManagersVaults reads `vault-cli config list --output json` and resolves
// every vault that declares a tasks_dir.
func proposeManagersVaults() ([]proposemanagers.Vault, bool) {
	ctx := context.Background()
	command := exec.CommandContext(ctx, "vault-cli", "config", "list", "--output", "json") //nolint:gosec // fixed CLI
	var stdout, stderr bytes.Buffer
	command.Stdout = &stdout
	command.Stderr = &stderr
	if err := command.Run(); err != nil {
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) {
			fmt.Fprintln(os.Stderr,
				"UNKNOWN — `vault-cli config list` failed; the vault set is unknown")
			return nil, false
		}
		fmt.Fprintf(os.Stderr,
			"UNKNOWN — cannot run vault-cli to list vaults: %v\n", err)
		return nil, false
	}
	var parsed any
	if err := json.Unmarshal(stdout.Bytes(), &parsed); err != nil {
		fmt.Fprintln(os.Stderr, "UNKNOWN — `vault-cli config list` did not return JSON")
		return nil, false
	}
	list, ok := parsed.([]any)
	if !ok {
		fmt.Fprintln(os.Stderr, "UNKNOWN — `vault-cli config list` did not return a list")
		return nil, false
	}
	entries := make([]proposemanagers.VaultEntry, 0, len(list))
	for _, item := range list {
		object, ok := item.(map[string]any)
		if !ok {
			continue
		}
		entry := proposemanagers.VaultEntry{}
		entry.Name, _ = object["name"].(string)
		entry.Path, _ = object["path"].(string)
		entry.TasksDir, _ = object["tasks_dir"].(string)
		entry.GoalsDir, _ = object["goals_dir"].(string)
		entries = append(entries, entry)
	}
	return proposemanagers.VaultsFromEntries(entries, os.Stderr), true
}

// proposeManagersPost posts one card through `attention-ask.py`, returning its
// parsed item id or ok=false.
func proposeManagersPost(card proposemanagers.Card) (string, bool) {
	ctx := context.Background()
	script := expandHome(pkg.SupervisorScriptsDir + "/attention-ask.py")
	args := []string{
		script, "post",
		"--producer-kind", "manager",
		"--dedup-key", card.DedupKey,
		"--payload", card.Payload,
		"--context", card.Context,
		"--recommend", card.Recommend,
	}
	for _, option := range card.Options {
		args = append(args, "--option", option)
	}
	command := exec.CommandContext(ctx, pkg.PythonBin, args...) //nolint:gosec // fixed interpreter and script
	var stdout, stderr bytes.Buffer
	command.Stdout = &stdout
	command.Stderr = &stderr
	if err := command.Run(); err != nil {
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) {
			detail := proposeManagersLastLine(stderr.String())
			if detail == "" {
				detail = "(no output)"
			}
			fmt.Fprintf(os.Stderr, "❌ post failed: %s\n", detail)
			return "", false
		}
		fmt.Fprintf(os.Stderr, "❌ post failed: %v\n", err)
		return "", false
	}
	for _, line := range strings.Split(stdout.String(), "\n") {
		if strings.HasPrefix(line, "ITEM_ID:") {
			return strings.TrimSpace(strings.TrimPrefix(line, "ITEM_ID:")), true
		}
	}
	trimmed := strings.TrimSpace(stdout.String())
	if len(trimmed) > 120 {
		trimmed = trimmed[:120]
	}
	fmt.Fprintf(os.Stderr, "❌ post returned no ITEM_ID: %s\n", trimmed)
	return "", false
}

// proposeManagersLastLine returns the last non-empty line of text, or "".
func proposeManagersLastLine(text string) string {
	trimmed := strings.TrimSpace(text)
	if trimmed == "" {
		return ""
	}
	lines := strings.Split(trimmed, "\n")
	return lines[len(lines)-1]
}

// proposeManagersLivenessOk reports whether the subject's manager loop on branch
// is held — OK, WORKING, IDLE or SLEEPING. The Go manager-liveness runner answers
// the same `--json --slug` view the Python subprocess returned.
func proposeManagersLivenessOk(subject, branch string) bool {
	slug, err := proposemanagers.Slug(subject, branch)
	if err != nil {
		return false
	}
	var stdout bytes.Buffer
	runner := managerliveness.NewRunner(
		&stdout, io.Discard, managerliveness.WithWorkers(pkg.NewEnvLiveWorkerLister()),
	)
	if code := runner.Run(context.Background(), []string{"--json", "--slug", slug}); code != 0 {
		return false
	}
	if strings.TrimSpace(stdout.String()) == "" {
		return false
	}
	var view struct {
		State string `json:"state"`
	}
	if err := json.Unmarshal(stdout.Bytes(), &view); err != nil {
		return false
	}
	switch view.State {
	case "OK", "WORKING", "IDLE", "SLEEPING":
		return true
	default:
		return false
	}
}
