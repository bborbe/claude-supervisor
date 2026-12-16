// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package main

import (
	"context"
	"os"
	"os/signal"
	"path/filepath"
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
// Rows come from the task list, the task body from the typed record endpoint, and
// each decision record from GET /api/v1/decisions/{name}. The record NAMES are the
// one thing vault-api cannot list yet, so they are read from the `40 Decisions`
// directories under the root — the same directory walk the resolver made, now used
// only to learn which names to ask for.
type decisionVaultClient struct {
	client pkg.HTTPVaultAPIClient
	// vaultsUnderRoot caches the vault names rooted under the last root asked
	// about, so one resolve issues one vault-list read rather than one per call.
	vaultsRoot string
	vaults     map[string]bool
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
	rows, err := c.client.ListFields(ctx, "task", decisionTaskFields)
	if err != nil {
		return nil, err
	}
	under, err := c.vaultsUnderRoot(ctx, root)
	if err != nil {
		return nil, err
	}
	out := make([]decisionresolve.TaskRow, 0, len(rows))
	for _, row := range rows {
		if !under[row.Vault] {
			continue
		}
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
// A 404 for a name is skipped: the decisions route serves only vault-api's primary
// vault, so a record in another vault is not readable through it. Every other
// failure is returned — a broken index must not read as "no records".
func (c *decisionVaultClient) Decisions(
	ctx context.Context,
	root string,
) ([]decisionresolve.DecisionRecord, error) {
	names, err := decisionRecordNames(ctx, root)
	if err != nil {
		return nil, err
	}
	out := make([]decisionresolve.DecisionRecord, 0, len(names))
	for _, name := range names {
		decision, found, err := c.client.Decision(ctx, name)
		if err != nil {
			return nil, err
		}
		if !found {
			continue
		}
		out = append(out, decisionresolve.DecisionRecord{
			Name:          decision.Name,
			RelatedTask:   decision.RelatedTask,
			AckedRevision: decision.AckedRevision,
			Body:          decision.Body,
		})
	}
	return out, nil
}

// decisionRecordNames lists the `40 Decisions` record names under root, sorted per
// vault directory.
//
// ⚠️ Only a missing decision directory is skipped: a directory that exists but
// cannot be listed is an ERROR, never an empty record set. Skipping it would drop
// that vault's records from the candidate set and let a task whose accepted record
// lives there resolve to `none` (allow) on incomplete evidence — the fail-open
// this package exists to close.
func decisionRecordNames(ctx context.Context, root string) ([]string, error) {
	entries, err := os.ReadDir(root)
	if err != nil {
		return nil, errors.Wrapf(ctx, err, "cannot list %s", root)
	}
	var names []string
	for _, entry := range entries {
		dir := filepath.Join(root, entry.Name(), "40 Decisions")
		info, statErr := os.Stat(dir)
		if statErr != nil || !info.IsDir() {
			continue
		}
		files, readErr := os.ReadDir(dir)
		if readErr != nil {
			return nil, errors.Wrapf(ctx, readErr, "cannot list %s", dir)
		}
		for _, file := range files {
			if strings.HasSuffix(file.Name(), ".md") {
				names = append(names, strings.TrimSuffix(file.Name(), ".md"))
			}
		}
	}
	return names, nil
}

// vaultsUnderRoot returns the vault names whose configured root lies under root.
//
// The task list serves every attached vault on the machine, including vaults
// configured outside the resolver's root. The old directory walk saw only root's
// own subdirectories, so the rows are scoped to the same population: a title count
// or session match must not pick up a vault the resolver was never pointed at.
func (c *decisionVaultClient) vaultsUnderRoot(
	ctx context.Context,
	root string,
) (map[string]bool, error) {
	want := realPath(root)
	if c.vaults != nil && c.vaultsRoot == want {
		return c.vaults, nil
	}
	list, err := pkg.NewVaultAPILister(c.client).List(ctx)
	if err != nil {
		return nil, err
	}
	names := make(map[string]bool, len(list))
	for _, vault := range list {
		path := realPath(vault.Path)
		if path == want || strings.HasPrefix(path, want+string(filepath.Separator)) {
			names[vault.Name] = true
		}
	}
	c.vaultsRoot, c.vaults = want, names
	return names, nil
}
