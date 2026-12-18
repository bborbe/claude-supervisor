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

	"github.com/bborbe/claude-supervisor/pkg"
	"github.com/bborbe/claude-supervisor/pkg/inbox"
	"github.com/bborbe/errors"
)

// `claude-wrapper inbox` — the unapproved inbox view, with locate and resolve.

func init() {
	registerSubcommand("inbox", func(argv []string) int {
		return inbox.Main(argv, inboxDeps())
	})
}

// inboxDeps wires the entry point to the real vaults.
func inboxDeps() inbox.MainDeps {
	return inbox.MainDeps{
		Stdout: os.Stdout,
		Stderr: os.Stderr,
		LoadVaults: func() ([]inbox.Vault, error) {
			return inbox.LoadVaults(func() (string, error) {
				return runVaultConfigListQuiet()
			})
		},
		Scan: func(ctx context.Context, vaults []inbox.Vault, only string, inboxOnly bool) ([]inbox.ScannedRow, []string) {
			client := pkg.VaultAPIClientFromEnv(*flaggedTickVaultAPIURL)
			return inbox.Scan(ctx, vaults, only, inboxOnly, inbox.ScanDeps{
				IsDir: func(path string) bool {
					info, err := os.Stat(path)
					return err == nil && info.IsDir()
				},
				Rows: func(vault inbox.Vault) ([]pkg.VaultAPIRow, error) {
					return client.ListVaultFields(
						ctx, "task", vault.Name,
						[]string{
							"id", "vault", "path", "title", "status", "phase", "flag",
							"flag_set_by", "recurring", "topics", "goals", "blocked_by",
							"blocked_by_scalar", "blocked_by_raw",
						},
					)
				},
				Body: func(vault inbox.Vault, row pkg.VaultAPIRow) (string, error) {
					page, err := client.Page(ctx, "task", row.ID, vault.Name)
					if err != nil {
						return "", err
					}
					return page.Body, nil
				},
			})
		},
		Clause7Cap: func() (int, error) {
			return inbox.Clause7Cap(func() (string, error) {
				raw, err := os.ReadFile(filepath.Join(pluginRoot(), "agents", "goal-drive.md"))
				return string(raw), err
			})
		},
		SessionSubject: func(sessionID string) string {
			if strings.ContainsAny(sessionID, `/\`) || strings.Contains(sessionID, "..") {
				return ""
			}
			managerDir := envOr("SUPERVISOR_WORKER_MANAGER_DIR",
				filepath.Join(homeDir(), ".claude", "state", "worker-manager"))
			return inbox.SessionSubject(sessionID,
				func(sid string) (map[string]any, bool) {
					if strings.ContainsAny(sid, `/\`) || strings.Contains(sid, "..") {
						return nil, false
					}
					raw, err := os.ReadFile(filepath.Join(managerDir, sid+".json"))
					if err != nil {
						return nil, false
					}
					var record map[string]any
					if json.Unmarshal(raw, &record) != nil {
						return nil, false
					}
					return record, true
				})
		},
		LiveSlugs: func(useResidual bool) map[string]bool {
			if !useResidual {
				return map[string]bool{}
			}
			stateDir := envOr("MANAGER_LIVENESS_STATE_DIR",
				filepath.Join(homeDir(), ".claude", "state", "sweep-gate"))
			entries, err := os.ReadDir(stateDir)
			if err != nil {
				return map[string]bool{}
			}
			var cadences []string
			for _, entry := range entries {
				name := entry.Name()
				if strings.HasSuffix(name, ".cadence") {
					cadences = append(cadences, strings.TrimSuffix(name, ".cadence"))
				}
			}
			return inbox.LiveSlugs(cadences, func(slug string) (map[string]any, bool) {
				raw, err := runLivenessJSON(slug)
				if err != nil {
					return nil, false
				}
				var view map[string]any
				if json.Unmarshal([]byte(raw), &view) != nil {
					return nil, false
				}
				return view, true
			})
		},
		CachedScores: func() map[string]float64 {
			dir := envOr("SUPERVISOR_PREDISPATCH_DIR",
				filepath.Join(homeDir(), ".claude", "state", "manager-predispatch"))
			entries, err := os.ReadDir(dir)
			if err != nil {
				return map[string]float64{}
			}
			files := map[string]string{}
			for _, entry := range entries {
				if !strings.HasSuffix(entry.Name(), ".verdicts.json") {
					continue
				}
				if raw, err := os.ReadFile(filepath.Join(dir, entry.Name())); err == nil {
					files[entry.Name()] = string(raw)
				}
			}
			return inbox.CachedScores(files)
		},
	}
}

// runLivenessJSON is `claude-wrapper manager-liveness --json --slug <s>`.
//
// ⚠️ Shelled out, never imported: `--check` writes liveness-notified.json, and the inbox
// writes nothing.
func runLivenessJSON(slug string) (string, error) {
	var stdout strings.Builder
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, claudeWrapperBin(), "manager-liveness", "--json", "--slug", slug)
	cmd.Stdout = &stdout
	if err := cmd.Run(); err != nil {
		return "", err
	}
	return stdout.String(), nil
}

// claudeWrapperBin resolves the claude-wrapper binary: CLAUDE_WRAPPER_BIN wins, else
// the installed path the deleted Python used — a bare name does not resolve in a
// minimal-PATH launchd session.
func claudeWrapperBin() string {
	if value := os.Getenv("CLAUDE_WRAPPER_BIN"); value != "" {
		return value
	}
	return "/opt/homebrew/bin/claude-wrapper"
}

// runVaultConfigListQuiet reads vault-cli's own config as JSON.
func runVaultConfigListQuiet() (string, error) {
	var stdout, stderr strings.Builder
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "vault-cli", "--output", "json", "config", "list")
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		if message := strings.TrimSpace(stderr.String()); message != "" {
			return "", errors.Wrapf(context.Background(), err, "%s", message)
		}
		return "", err
	}
	return stdout.String(), nil
}

// pluginRoot is CLAUDE_PLUGIN_ROOT, falling back to the marketplace clone path.
func pluginRoot() string {
	if root := os.Getenv("CLAUDE_PLUGIN_ROOT"); root != "" {
		return root
	}
	return filepath.Join(homeDir(), ".claude", "plugins", "marketplaces", "claude-supervisor")
}

// homeDir is the user's home directory, or "" when it cannot be resolved.
func homeDir() string {
	home, _ := os.UserHomeDir()
	return home
}

// envOr returns the environment value, or fallback when unset or empty.
func envOr(key, fallback string) string {
	if value := os.Getenv(key); value != "" {
		return value
	}
	return fallback
}
