// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package main

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	libtime "github.com/bborbe/time"
	"github.com/bborbe/errors"

	"github.com/bborbe/claude-supervisor/pkg"
	"github.com/bborbe/claude-supervisor/pkg/closeworker"
	"github.com/bborbe/claude-supervisor/pkg/deferteardown"
	"github.com/bborbe/claude-supervisor/pkg/managerfleet"
)

// `claude-wrapper defer-teardown` — the reads `/supervisor:defer` needs beyond the cascade,
// ported from the Python member it replaced.
//
// ⚠️ The Python member it replaced is retained until its SC3 probes pass.

// init registers the helper with the subcommand dispatcher.
func init() {
	registerSubcommand("defer-teardown", func(argv []string) int {
		return deferteardown.Main(argv, deferTeardownDeps())
	})
}

// deferTeardownDeps wires the three subcommands to the live system.
func deferTeardownDeps() deferteardown.MainDeps {
	home, _ := os.UserHomeDir()
	scripts := pluginScriptsDir()
	return deferteardown.MainDeps{
		Stdout: os.Stdout,
		Stderr: os.Stderr,
		Env:    os.Getenv,
		Now:    time.Now,
		ResolveSubject: func(sessionID, vaultRoot string) []string {
			return deferteardown.ResolveSubject(
				sessionID,
				func(sid string) map[string]any {
					dir := os.Getenv(deferteardown.ManagerDirEnv)
					if dir == "" {
						dir = filepath.Join(home, ".claude", "state", "manager")
					}
					raw, err := os.ReadFile(filepath.Join(dir, sid+".json"))
					if err != nil {
						return nil
					}
					var rec map[string]any
					if err := json.Unmarshal(raw, &rec); err != nil {
						return nil
					}
					return rec
				},
				newVaultAPIPages(vaultRoot),
			)
		},
		Pages: func(vaultRoot string) deferteardown.PageReader {
			return newVaultAPIPages(vaultRoot)
		},
		IsLive: func(sessionID string) (bool, bool) {
			return deferteardown.IsLive(func(sid string) (string, string, error) {
				cmd := exec.Command("python3", filepath.Join(scripts, "liveness-oracle.py"), "--check", sid)
				var stdout, stderr strings.Builder
				cmd.Stdout = &stdout
				cmd.Stderr = &stderr
				if err := cmd.Run(); err != nil {
					if _, ok := err.(*exec.ExitError); !ok {
						return "", "", err
					}
				}
				return stdout.String(), stderr.String(), nil
			}, sessionID)
		},
		Close: func(sessionID string, dryRun bool) (string, string) {
			vaultAPIURL := strings.TrimSpace(os.Getenv("VAULT_API_URL"))
			if vaultAPIURL == "" {
				vaultAPIURL = pkg.DefaultVaultAPIURL
			}
			deps := managerfleet.NewEnvCloseDeps(
				vaultAPIURL,
				pkg.NewWeztermPaneJoiner(""),
				pkg.NewTabClient(""),
				libtime.NewCurrentDateTime(),
			)
			args := []string{sessionID}
			if dryRun {
				args = append(args, "--dry-run")
			}
			var stdout, stderr strings.Builder
			code := closeworker.Run(context.Background(), args, &stdout, &stderr, deps)
			return deferteardown.ClassifyClose(stdout.String(), stderr.String(), code, dryRun)
		},
	}
}

// vaultAPIPages is the defer-teardown's vault reader, backed by vault-api.
//
// Rows are listed once per kind and cached for the run; each resolved page is
// fetched as its typed document, so no frontmatter fence is parsed on this side.
type vaultAPIPages struct {
	client    pkg.HTTPVaultAPIClient
	vaultRoot string
	ctx       context.Context

	rowsByKind    map[string][]pkg.VaultAPIRow
	vaultResolved bool
	vaultName     string
	vaultErr      error
	err           error
}

// Err reports the first vault-api failure this reader hit.
//
// A read that failed must never read as "no page": the teardown would then
// walk an empty tree and report `all closed` with exit 0. closeCommand checks
// this after the tree walk and fails closed.
func (p *vaultAPIPages) Err() error { return p.err }

func (p *vaultAPIPages) fail(err error) {
	if err != nil && p.err == nil {
		p.err = err
	}
}

func newVaultAPIPages(vaultRoot string) *vaultAPIPages {
	return &vaultAPIPages{
		client:     pkg.VaultAPIClientFromEnv(*flaggedTickVaultAPIURL),
		vaultRoot:  vaultRoot,
		ctx:        context.Background(),
		rowsByKind: map[string][]pkg.VaultAPIRow{},
	}
}

// Page returns the named subject's fields.
func (p *vaultAPIPages) Page(kind, name string) (deferteardown.PageInfo, bool) {
	rows, err := p.rows(kind)
	if err != nil {
		return deferteardown.PageInfo{}, false
	}
	for _, row := range rows {
		if row.Title != name {
			continue
		}
		doc, err := p.client.Page(p.ctx, kind, row.ID, row.Vault)
		if err != nil {
			p.fail(err)
			return deferteardown.PageInfo{}, false
		}
		return deferteardown.PageInfo{
			SessionID: row.SessionID,
			Status:    row.Status,
			Topics:    strings.Join(row.Topics, " "),
			Body:      doc.Body,
		}, true
	}
	return deferteardown.PageInfo{}, false
}

// PageNames returns every page name of one kind.
func (p *vaultAPIPages) PageNames(kind string) []string {
	rows, err := p.rows(kind)
	if err != nil {
		return nil
	}
	names := make([]string, 0, len(rows))
	for _, row := range rows {
		names = append(names, row.Title)
	}
	return names
}

// SessionTasks returns every task page that records a claude_session_id.
func (p *vaultAPIPages) SessionTasks() []deferteardown.SessionTask {
	rows, err := p.rows("task")
	if err != nil {
		return nil
	}
	out := make([]deferteardown.SessionTask, 0, len(rows))
	for _, row := range rows {
		if row.SessionID == "" {
			continue
		}
		out = append(out, deferteardown.SessionTask{
			Name:      row.Title,
			SessionID: row.SessionID,
			Status:    row.Status,
		})
	}
	return out
}

func (p *vaultAPIPages) rows(kind string) ([]pkg.VaultAPIRow, error) {
	if cached, ok := p.rowsByKind[kind]; ok {
		return cached, nil
	}
	vault, err := p.vaultNameForRoot()
	if err != nil {
		p.fail(err)
		return nil, err
	}
	rows, err := p.client.ListVault(p.ctx, kind, vault)
	if err != nil {
		p.fail(err)
		return nil, err
	}
	p.rowsByKind[kind] = rows
	return rows, nil
}

// vaultNameForRoot resolves the vault NAME for the --vault-root PATH.
//
// ListVault filters on a vault name, so passing the path straight through
// returns an empty row set that reads as "no page here" — which would silently
// disarm the teardown. An unmatched root is an error, never an empty vault.
func (p *vaultAPIPages) vaultNameForRoot() (string, error) {
	if p.vaultResolved {
		return p.vaultName, p.vaultErr
	}
	p.vaultResolved = true
	vaults, err := pkg.NewVaultAPILister(p.client).List(p.ctx)
	if err != nil {
		p.vaultErr = err
		return "", err
	}
	want := realPath(p.vaultRoot)
	for _, vault := range vaults {
		if realPath(vault.Path) == want {
			p.vaultName = vault.Name
			return p.vaultName, nil
		}
	}
	p.vaultErr = errors.Errorf(p.ctx, "no configured vault is rooted at %q", p.vaultRoot)
	return "", p.vaultErr
}

// realPath resolves a path through symlinks so a vault configured under ~ or a
// symlinked root still matches the path a caller passed.
func realPath(path string) string {
	abs, err := filepath.Abs(path)
	if err != nil {
		abs = path
	}
	if resolved, err := filepath.EvalSymlinks(abs); err == nil {
		return resolved
	}
	return abs
}
