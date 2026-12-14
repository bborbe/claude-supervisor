// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package main

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/bborbe/claude-supervisor/pkg/deferteardown"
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
				sessionID, vaultRoot,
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
				func(dir string) []string {
					entries, err := os.ReadDir(dir)
					if err != nil {
						return nil
					}
					names := make([]string, 0, len(entries))
					for _, entry := range entries {
						names = append(names, entry.Name())
					}
					return names
				},
				func(path string) (map[string]string, string) {
					raw, err := os.ReadFile(path)
					if err != nil {
						return map[string]string{}, ""
					}
					return deferteardown.Frontmatter(string(raw))
				},
			)
		},
		// ⚠️ **The root is the caller's, never a constant.** This closure used to pass "/", which
		// built "//25 Tasks/<name>.md" for every lookup: nothing resolved, the tree was always
		// empty, and every teardown closed nothing while reporting `all closed`. Measured
		// 2026-12-14 — a dry-run over a topic with seven session-carrying rows returned none.
		Find: func(root, kind, name string) string {
			return deferteardown.FindPage(root, kind, name, func(path string) bool {
				info, err := os.Stat(path)
				return err == nil && !info.IsDir()
			})
		},
		ListPages: func(root, kind string) []string {
			for _, dir := range deferteardown.SubjectDirs[kind] {
				entries, err := os.ReadDir(filepath.Join(root, dir))
				if err != nil {
					continue
				}
				names := make([]string, 0, len(entries))
				for _, entry := range entries {
					if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".md") {
						continue
					}
					names = append(names, strings.TrimSuffix(entry.Name(), ".md"))
				}
				if len(names) > 0 {
					return names
				}
			}
			return nil
		},
		ReadPage: func(path string) (map[string]string, string) {
			raw, err := os.ReadFile(path)
			if err != nil {
				return map[string]string{}, ""
			}
			return deferteardown.Frontmatter(string(raw))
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
			args := []string{filepath.Join(scripts, "close-worker.py"), sessionID}
			if dryRun {
				args = append(args, "--dry-run")
			}
			cmd := exec.Command("python3", args...)
			var stdout, stderr strings.Builder
			cmd.Stdout = &stdout
			cmd.Stderr = &stderr
			code := 0
			if err := cmd.Run(); err != nil {
				if exitErr, ok := err.(*exec.ExitError); ok {
					code = exitErr.ExitCode()
				} else {
					return "error", err.Error()
				}
			}
			return deferteardown.ClassifyClose(stdout.String(), stderr.String(), code, dryRun)
		},
	}
}
