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
)

// `claude-wrapper inbox` — the unapproved inbox view, with locate and resolve.
//
// ⚠️ The `.py` stays until the SC2 diff and the three SC3 probes are quoted.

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
		Scan: func(vaults []inbox.Vault, only string, inboxOnly bool) ([]inbox.ScannedRow, []string) {
			return inbox.Scan(vaults, only, inboxOnly, inbox.ScanDeps{
				IsDir: func(path string) bool {
					info, err := os.Stat(path)
					return err == nil && info.IsDir()
				},
				ListDir: func(path string) ([]string, error) {
					entries, err := os.ReadDir(path)
					if err != nil {
						return nil, err
					}
					names := make([]string, 0, len(entries))
					for _, entry := range entries {
						names = append(names, entry.Name())
					}
					return names, nil
				},
				ReadFile: func(path string) (string, error) {
					raw, err := os.ReadFile(path)
					return string(raw), err
				},
				Approved: func(rawFrontmatter string) bool {
					return pkg.FlagAdmits(rawFrontmatter, "task")
				},
			})
		},
		Clause7Cap: func() (int, error) {
			return inbox.Clause7Cap(func() (string, error) {
				raw, err := os.ReadFile(filepath.Join(os.Getenv("CLAUDE_PLUGIN_ROOT"),
					"agents", "goal-drive.md"))
				return string(raw), err
			})
		},
		SessionSubject: func() string {
			return inbox.SessionSubject(os.Getenv("CLAUDE_CODE_SESSION_ID"),
				func(sid string) (map[string]any, bool) {
					home, _ := os.UserHomeDir()
					raw, err := os.ReadFile(filepath.Join(home, ".claude", "state",
						"worker-manager", sid+".json"))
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
			home, _ := os.UserHomeDir()
			stateDir := filepath.Join(home, ".claude", "state", "sweep-gate")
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
			home, _ := os.UserHomeDir()
			dir := filepath.Join(home, ".claude", "state", "manager-predispatch")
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
	cmd := exec.CommandContext(ctx, "claude-wrapper", "manager-liveness", "--json", "--slug", slug)
	cmd.Stdout = &stdout
	if err := cmd.Run(); err != nil {
		return "", err
	}
	return stdout.String(), nil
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
		return "", err
	}
	return stdout.String(), nil
}

// ensure filepath stays referenced for the future task-dir join.
var _ = filepath.Join
