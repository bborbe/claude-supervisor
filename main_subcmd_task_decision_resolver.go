// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package main

import (
	"context"
	stderrors "errors"
	"io/fs"
	"os"
	"os/signal"
	"path/filepath"
	"sort"
	"strings"
	"syscall"

	"github.com/bborbe/errors"

	"github.com/bborbe/claude-supervisor/pkg"
	"github.com/bborbe/claude-supervisor/pkg/decisionresolve"
)

// `claude-wrapper task-decision-resolver resolve --task <path> [--root <dir>]` — whether a
// task has a wide-reach decision pending and whether it is accepted, ported from
// `scripts/task-decision-resolver.py`.
//
// Exit codes are the Python's own: 0 when the status allows the caller to proceed
// (`accepted`, `none`), 2 for every status that must block it, 64 for a usage error.
// Registered through the shared dispatcher in `main_subcommands.go`.
//
// ⚠️ The `.py` stays until its two outside callers move: `vault-cli`'s close path (a
// different repository) and `scripts/attention-ask.py`'s `resolve_task()` import (the
// sibling task). This subcommand is the close path's replacement, not its deletion.

// init registers the helper with the subcommand dispatcher.
func init() {
	registerSubcommand("task-decision-resolver", func(argv []string) int {
		ctx, cancel := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
		defer cancel()
		return decisionresolve.Run(ctx, newDecisionVaultClient(), argv, os.Stdout, os.Stderr)
	})
}

// decisionTaskFields is the projection the resolver reads off the task list: the
// nine row fields the resolver consumes, named so the download stays small.
var decisionTaskFields = []string{
	"id", "title", "path", "vault", "status", "claude_session_id",
	"task_identifier", "required_decision", "wide_reach_decision",
}

// decisionVaultClient is decisionresolve's vault-api reader.
//
// Rows come from the vault-scoped task list, the task body from the typed record
// endpoint, and each decision record from GET /api/v1/decisions/{name}?vault=…
// The record NAMES are the one thing vault-api cannot list yet, so they are read
// from the vaults' `40 Decisions` directories under the root — the same directory
// walk the resolver made, now used only to learn which names to ask for.
//
// The vault list and the task rows are cached per root: one resolve calls TaskRows
// twice (the session scan, then Resolve), and re-downloading the rows would double
// the read.
type decisionVaultClient struct {
	client pkg.HTTPVaultAPIClient
	// vaultsRoot and vaults cache the vaults rooted under the last root asked
	// about, sorted by name.
	vaultsRoot string
	vaults     []vaultRoot
	// rowsRoot and rows cache the task rows for the last root asked about.
	rowsRoot string
	rows     []decisionresolve.TaskRow
}

// vaultRoot is one configured vault rooted under the resolver's root.
type vaultRoot struct {
	Name string
	Path string
}

// newDecisionVaultClient builds the reader pointed at the local vault-api.
//
// VAULT_API_URL overrides the index root, as it does for close-worker; the
// subcommand runs before the daemon's flags are parsed, so it has no flag of its
// own.
func newDecisionVaultClient() *decisionVaultClient {
	baseURL := strings.TrimSpace(os.Getenv("VAULT_API_URL"))
	if baseURL == "" {
		baseURL = pkg.DefaultVaultAPIURL
	}
	return &decisionVaultClient{client: pkg.VaultAPIClientFromEnv(baseURL)}
}

// TaskRows returns every task row across the vaults rooted under root.
func (c *decisionVaultClient) TaskRows(
	ctx context.Context,
	root string,
) ([]decisionresolve.TaskRow, error) {
	want := realPath(root)
	if c.rows != nil && c.rowsRoot == want {
		return c.rows, nil
	}
	vaults, err := c.vaultsUnderRoot(ctx, root)
	if err != nil {
		return nil, err
	}
	out := make([]decisionresolve.TaskRow, 0)
	for _, vault := range vaults {
		rows, err := c.client.ListVaultFields(ctx, "task", vault.Name, decisionTaskFields)
		if err != nil {
			return nil, err
		}
		for _, row := range rows {
			out = append(out, decisionresolve.TaskRow{
				ID:                row.ID,
				Title:             row.Title,
				Path:              row.Path,
				Vault:             row.Vault,
				Status:            row.Status,
				SessionID:         row.SessionID,
				TaskIdentifier:    row.TaskIdentifier,
				RequiredDecision:  row.RequiredDecision,
				WideReachDecision: row.WideReachDecision,
			})
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Vault != out[j].Vault {
			return out[i].Vault < out[j].Vault
		}
		return out[i].Path < out[j].Path
	})
	c.rowsRoot, c.rows = want, out
	return out, nil
}

// TaskBody returns the body of the task page carrying id in vault.
func (c *decisionVaultClient) TaskBody(ctx context.Context, id, vault string) (string, error) {
	page, err := c.client.Page(ctx, "task", id, vault)
	if err != nil {
		return "", err
	}
	return page.Body, nil
}

// Decisions returns every decision record across the vaults rooted under root.
//
// ⚠️ A record name discovered in a vault's `40 Decisions` directory that the
// decisions route answers 404 for is an ERROR, never a silently skipped record:
// the route serves only vault-api's primary vault, so a record in another vault is
// unreadable — and dropping it would let a task whose pending state is established
// only by that record resolve to `none` (allow) on incomplete evidence. Every other
// failure is returned for the same reason.
func (c *decisionVaultClient) Decisions(
	ctx context.Context,
	root string,
) ([]decisionresolve.DecisionRecord, error) {
	vaults, err := c.vaultsUnderRoot(ctx, root)
	if err != nil {
		return nil, err
	}
	out := make([]decisionresolve.DecisionRecord, 0)
	for _, vault := range vaults {
		names, err := decisionRecordNames(ctx, vault.Path)
		if err != nil {
			return nil, err
		}
		for _, name := range names {
			decision, found, err := c.client.Decision(ctx, name, vault.Name)
			if err != nil {
				return nil, err
			}
			if !found {
				return nil, errors.Errorf(ctx,
					"decision record %q in vault %q answered 404 — the decisions route serves only vault-api's primary vault, so the record cannot be read",
					name, vault.Name)
			}
			out = append(out, decisionresolve.DecisionRecord{
				Name:          decision.Name,
				RelatedTask:   decision.RelatedTask,
				AckedRevision: decision.AckedRevision,
				Body:          decision.Body,
			})
		}
	}
	return out, nil
}

// decisionRecordNames lists the `40 Decisions` record names of one vault, sorted.
//
// ⚠️ Only a MISSING decision directory (or a vault path that is not a directory)
// is skipped: a directory that exists but cannot be stat'ed or listed is an ERROR,
// never an empty record set. Skipping it would drop that vault's records from the
// candidate set and let a task whose accepted record lives there resolve to `none`
// (allow) on incomplete evidence — the fail-open this package exists to close.
func decisionRecordNames(ctx context.Context, vaultPath string) ([]string, error) {
	dir := filepath.Join(vaultPath, "40 Decisions")
	info, statErr := os.Stat(dir)
	if statErr != nil {
		// ENOTDIR means the vault path is a regular file: it holds no decision
		// directory, the same answer as a missing one.
		if stderrors.Is(statErr, fs.ErrNotExist) || stderrors.Is(statErr, syscall.ENOTDIR) {
			return nil, nil
		}
		return nil, errors.Wrapf(ctx, statErr, "cannot stat %s", dir)
	}
	if !info.IsDir() {
		return nil, nil
	}
	files, readErr := os.ReadDir(dir)
	if readErr != nil {
		return nil, errors.Wrapf(ctx, readErr, "cannot list %s", dir)
	}
	names := make([]string, 0, len(files))
	for _, file := range files {
		if strings.HasSuffix(file.Name(), ".md") {
			names = append(names, strings.TrimSuffix(file.Name(), ".md"))
		}
	}
	sort.Strings(names)
	return names, nil
}

// vaultsUnderRoot returns the configured vaults whose root lies under root, sorted
// by name.
//
// The task list serves every attached vault on the machine, including vaults
// configured outside the resolver's root. The old directory walk saw only root's
// own subdirectories, so the rows and decision records are scoped to the same
// population: a title count or session match must not pick up a vault the resolver
// was never pointed at.
func (c *decisionVaultClient) vaultsUnderRoot(
	ctx context.Context,
	root string,
) ([]vaultRoot, error) {
	want := realPath(root)
	if c.vaults != nil && c.vaultsRoot == want {
		return c.vaults, nil
	}
	list, err := pkg.NewVaultAPILister(c.client).List(ctx)
	if err != nil {
		return nil, err
	}
	vaults := make([]vaultRoot, 0, len(list))
	for _, vault := range list {
		path := realPath(vault.Path)
		if path == want || strings.HasPrefix(path, want+string(filepath.Separator)) {
			vaults = append(vaults, vaultRoot{Name: vault.Name, Path: path})
		}
	}
	// An existing root with NO configured vault under it is an incomplete scan, not
	// an empty vault: returning zero rows would make ResolveForSession answer
	// `no-task` (allow) where the old directory walk answered `scan-failed`
	// (refuse) — the fail-open this package exists to close.
	if len(vaults) == 0 {
		return nil, errors.Errorf(ctx, "incomplete scan: no configured vault under %s", want)
	}
	sort.Slice(vaults, func(i, j int) bool { return vaults[i].Name < vaults[j].Name })
	c.vaultsRoot, c.vaults = want, vaults
	return vaults, nil
}
