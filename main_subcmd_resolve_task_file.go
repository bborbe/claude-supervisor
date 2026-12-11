// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"

	"github.com/bborbe/errors"

	"github.com/bborbe/claude-supervisor/pkg"
)

// `claude-wrapper resolve-task-file` — `resolve-task-file.py`'s `resolve()`
// behind a verb, so `task-standdown.py`, `manager-predispatch.py`,
// `restart-worker.py` and `fleet-board.py` reach the rule without loading the
// script by path.
//
// The vault list comes from `vault-cli config list --output json`, the same
// source `vault_dirs_from_cli()` reads. Re-implementing the config parse here
// would give the Go resolver a second, drifting idea of where the vaults are —
// and a resolver that disagrees with vault-cli resolves names to files the rest
// of the fleet never reads.
func init() {
	registerSubcommand("resolve-task-file", func(argv []string) int {
		return runResolveTaskFile(argv, os.Stdout, os.Stderr)
	})
}

// resolveTaskFileResult is the JSON shape a caller parses. `path` is empty and
// `candidates` non-empty when the name is ambiguous; both empty means no hit.
type resolveTaskFileResult struct {
	Path       string   `json:"path"`
	Candidates []string `json:"candidates,omitempty"`
}

// vaultConfigRow is the slice of `vault-cli config list --output json` this verb
// reads. The other fields are the fleet's business, not the resolver's.
type vaultConfigRow struct {
	Path     string `json:"path"`
	TasksDir string `json:"tasks_dir"`
	GoalsDir string `json:"goals_dir"`
}

// runResolveTaskFile dispatches one invocation:
// `resolve-task-file --subject <name> [--json]`.
func runResolveTaskFile(argv []string, out, errOut io.Writer) int {
	fs := flag.NewFlagSet("resolve-task-file", flag.ContinueOnError)
	fs.SetOutput(errOut)
	subject := fs.String("subject", "", "task or goal name to resolve")
	asJSON := fs.Bool("json", false, "emit one JSON object instead of plain text")

	if err := fs.Parse(argv); err != nil {
		return 2
	}
	if *subject == "" {
		fmt.Fprintln(errOut, "usage: claude-wrapper resolve-task-file --subject <name> [--json]")
		return 2
	}

	ctx := context.Background()
	vaults, err := readVaultRefs(ctx)
	if err != nil {
		fmt.Fprintf(errOut, "resolve-task-file: %v\n", err)
		return 1
	}

	path, candidates := pkg.Resolve(*subject, vaults)
	result := resolveTaskFileResult{Path: path, Candidates: candidates}

	if *asJSON {
		if err := json.NewEncoder(out).Encode(result); err != nil {
			fmt.Fprintf(errOut, "resolve-task-file: %v\n", err)
			return 1
		}
	} else if path != "" {
		fmt.Fprintln(out, path)
	}

	switch {
	case path != "":
		return 0
	case len(candidates) > 0:
		fmt.Fprintf(errOut, "resolve-task-file: ambiguous — %d candidates\n", len(candidates))
		return 1
	default:
		fmt.Fprintf(errOut, "resolve-task-file: no page named %q\n", *subject)
		return 1
	}
}

// readVaultRefs reads the configured vaults through vault-cli.
func readVaultRefs(ctx context.Context) ([]pkg.VaultRef, error) {
	output, err := exec.CommandContext(ctx, "vault-cli", "config", "list", "--output", "json").
		Output()
	if err != nil {
		return nil, errors.Wrap(ctx, err, "run vault-cli config list")
	}

	var rows []vaultConfigRow
	if err := json.Unmarshal(output, &rows); err != nil {
		return nil, errors.Wrap(ctx, err, "parse vault-cli config list")
	}

	vaults := make([]pkg.VaultRef, 0, len(rows))
	for _, row := range rows {
		vaults = append(vaults, pkg.VaultRef{
			Path:     row.Path,
			TasksDir: row.TasksDir,
			GoalsDir: row.GoalsDir,
		})
	}
	return vaults, nil
}
