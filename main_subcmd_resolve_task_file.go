// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package main

import (
	"bufio"
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/bborbe/errors"

	"github.com/bborbe/claude-supervisor/pkg"
)

// `claude-wrapper resolve-task-file` — `resolve-task-file.py`'s `resolve()`
// behind a verb, so `task-standdown.py`, `manager-predispatch`,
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

// leafStdin is where `--stdin` reads names. A package variable so the spec can drive
// the mode — the sweep reader's contract — without a subprocess.
var leafStdin io.Reader = os.Stdin

// leafVaultRefs resolves the configured vaults. A package variable for the same reason
// as `leafStdin`, and one more: CI has no `vault-cli` on PATH, so a spec that lets the
// verb shell out passes on a developer's machine and fails in CI — measured 2026-12-12,
// where three specs went red for exactly that.
var leafVaultRefs = func(ctx context.Context) ([]pkg.VaultRef, error) {
	return readVaultRefs(ctx)
}

// runResolveTaskFile dispatches one invocation:
// `resolve-task-file --subject <name> [--json]`.
func runResolveTaskFile(argv []string, out, errOut io.Writer) int {
	fs := flag.NewFlagSet("resolve-task-file", flag.ContinueOnError)
	fs.SetOutput(errOut)
	subject := fs.String("subject", "", "task or goal name to resolve")
	fromStdin := fs.Bool("stdin", false, "read names from stdin, one per line")
	tsv := fs.Bool("tsv", false, "emit `<name>\\t<path>` per name — the Python CLI's shape")
	asJSON := fs.Bool("json", false, "emit one JSON object instead of plain text")

	// `flag` stops at the first non-flag token, and the documented shape is
	// `resolve-task-file <name> --tsv` — so the flags are hoisted in front of it.
	// `--subject` TAKES A VALUE; naming it keeps the hoist from putting a following
	// flag in front of it.
	if err := fs.Parse(flagsFirst(argv, "--subject")); err != nil {
		return 2
	}

	names := fs.Args()
	if *subject != "" {
		names = append([]string{*subject}, names...)
	}
	if *fromStdin {
		scanner := bufio.NewScanner(leafStdin)
		for scanner.Scan() {
			if line := strings.TrimSpace(scanner.Text()); line != "" {
				names = append(names, line)
			}
		}
		if err := scanner.Err(); err != nil {
			fmt.Fprintf(errOut, "resolve-task-file: %v\n", err)
			return 1
		}
	}
	if len(names) == 0 {
		fmt.Fprintln(errOut,
			"usage: claude-wrapper resolve-task-file <name>… | --subject <name> | --stdin [--tsv] [--json]")
		return 2
	}

	ctx := context.Background()
	vaults, err := leafVaultRefs(ctx)
	// ⚠️ A degraded read is ANNOUNCED, never silent — and never a failure exit. The
	// Python carried the reason on stderr as `DEGRADED <reason>` and the `UNKNOWN` value
	// on STDOUT, because a caller reading one stream (`| cut -f2`) would otherwise see an
	// empty path and render the session unowned: the false-unowned defect this whole
	// change exists to remove, reached through a stream the caller was not watching.
	// Two live docs branch on exactly this — `commands/fleet-status.md` and
	// `agents/fleet-sweep-reader.md` both render `UNKNOWN (pass not run)`.
	degraded := err != nil
	if degraded {
		fmt.Fprintf(errOut, "DEGRADED %v\n", err)
	}

	// One index for the whole batch: each task and goal folder is listed once per call,
	// however many names arrive on stdin.
	index := pkg.NewResolveIndex(vaults)
	for _, name := range names {
		if degraded {
			if *asJSON {
				result := resolveTaskFileResult{Path: degradedResolveValue}
				if err := json.NewEncoder(out).Encode(result); err != nil {
					fmt.Fprintf(errOut, "resolve-task-file: %v\n", err)
					return 1
				}
				continue
			}
			if *tsv {
				fmt.Fprintf(out, "%s\t%s\n", name, degradedResolveValue)
			} else {
				fmt.Fprintln(out, degradedResolveValue)
			}
			continue
		}

		path, candidates := index.Resolve(name)
		switch {
		case *asJSON:
			result := resolveTaskFileResult{Path: path, Candidates: candidates}
			if err := json.NewEncoder(out).Encode(result); err != nil {
				fmt.Fprintf(errOut, "resolve-task-file: %v\n", err)
				return 1
			}
		case *tsv:
			// The Python printed `<name>\t<path>` — and `UNKNOWN` rather than an empty
			// path when the vault list could not be read, so a `| cut -f2` caller never
			// renders an unresolved row as unowned.
			fmt.Fprintf(out, "%s\t%s\n", name, path)
		case path != "":
			fmt.Fprintln(out, path)
		}
		// Every candidate is named, one `AMBIGUOUS <name>\t<path>` line each — the shape
		// `agents/fleet-sweep-reader.md` reads to list the candidates in NOTES. A bare
		// count would leave the caller with nothing to render.
		for _, candidate := range candidates {
			fmt.Fprintf(errOut, "AMBIGUOUS %s\t%s\n", name, candidate)
		}
		if path == "" && len(candidates) == 0 {
			fmt.Fprintf(errOut, "resolve-task-file: no page named %q\n", name)
		}
	}
	// The Python returned 0 for both "no resolution" and "ambiguous" — only usage was
	// non-zero. A non-zero here would make a mixed batch read as a failed call, and a
	// degraded read indistinguishable from a missing page.
	return 0
}

// degradedResolveValue is what a caller sees when the vault list itself could not be
// read. It is deliberately not a path, so it can never be rendered as one.
const degradedResolveValue = "UNKNOWN"

// readVaultRefs reads the configured vaults through vault-cli.
//
// Three behaviours here are the Python's and each of them prevents a false-*unowned*
// reading, which is the defect this whole change exists to remove:
//   - a row that is not an object is SKIPPED, not fatal — one malformed entry must not
//     take the whole vault list away;
//   - a vault listed twice (or twice through a symlink) is DEDUPED on its resolved path,
//     because `Resolve` reads two identical hits as an ambiguity and every name in that
//     vault would resolve to nothing;
//   - an empty list is a DEGRADATION, not an empty answer — zero vaults resolves every
//     name to nothing, which is indistinguishable from "this session owns no task".
func readVaultRefs(ctx context.Context) ([]pkg.VaultRef, error) {
	output, err := exec.CommandContext(ctx, "vault-cli", "config", "list", "--output", "json").
		Output()
	if err != nil {
		return nil, errors.Wrap(ctx, err, "run vault-cli config list")
	}
	return vaultRefsFromConfig(output)
}

// vaultRefsFromConfig turns `vault-cli config list --output json` into refs. Split out
// from the exec so the dedupe / skip / empty-list rules can be pinned without a
// `vault-cli` on PATH — CI has none, and a spec that shells out there measures the
// host, not the rule.
func vaultRefsFromConfig(output []byte) ([]pkg.VaultRef, error) {
	var rows []json.RawMessage
	if err := json.Unmarshal(output, &rows); err != nil {
		return nil, errors.Wrap(context.Background(), err, "parse vault-cli config list")
	}

	vaults := make([]pkg.VaultRef, 0, len(rows))
	seen := make(map[string]struct{}, len(rows))
	for _, raw := range rows {
		var row vaultConfigRow
		if err := json.Unmarshal(raw, &row); err != nil {
			continue
		}
		path := expandHome(row.Path)
		if path == "" {
			continue
		}
		key := resolvedPath(path)
		if _, duplicate := seen[key]; duplicate {
			continue
		}
		seen[key] = struct{}{}
		vaults = append(vaults, pkg.VaultRef{
			Path:     path,
			TasksDir: row.TasksDir,
			GoalsDir: row.GoalsDir,
		})
	}
	if len(vaults) == 0 {
		return nil, errors.New(context.Background(), "vault-cli config list yielded no usable vault")
	}
	return vaults, nil
}

// resolvedPath is the dedupe key: the symlink-resolved absolute path when it can be
// resolved, else the absolute path, else the raw value.
func resolvedPath(path string) string {
	if resolved, err := filepath.EvalSymlinks(path); err == nil {
		return resolved
	}
	if abs, err := filepath.Abs(path); err == nil {
		return abs
	}
	return path
}
