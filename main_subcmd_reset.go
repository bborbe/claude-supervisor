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

	"github.com/bborbe/errors"
	"github.com/golang/glog"

	"github.com/bborbe/claude-supervisor/pkg"
	"github.com/bborbe/claude-supervisor/pkg/openitems"
	"github.com/bborbe/claude-supervisor/pkg/reset"
	"github.com/bborbe/claude-supervisor/pkg/statehome"
)

// `claude-wrapper reset` — re-discovers a manager's state from disk; never deletes.

func init() {
	registerSubcommand("reset", func(argv []string) int {
		return reset.Main(argv, resetDeps())
	})
}

// resetDeps wires the entry point to the real system.
func resetDeps() reset.MainDeps {
	stateDir := func() string {
		home, _ := os.UserHomeDir()
		return filepath.Join(home, ".claude", "state")
	}
	now := func() string { return time.Now().Format(time.RFC3339) }
	run := func() (string, error) {
		// One `vault-cli config list` call, shared by both config readers.
		return runVaultConfigList()
	}

	return reset.MainDeps{
		Stdout:    os.Stdout,
		Stderr:    os.Stderr,
		SessionID: os.Getenv("CLAUDE_CODE_SESSION_ID"),
		ReadState: func(path string) map[string]any {
			raw, err := os.ReadFile(path)
			if err != nil {
				return nil
			}
			var data map[string]any
			if json.Unmarshal(raw, &data) != nil {
				return nil
			}
			return data
		},
		WriteState: func(path string, data map[string]any) error {
			encoded, err := json.MarshalIndent(data, "", "  ")
			if err != nil {
				return err
			}
			if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
				return err
			}
			tmp := path + ".tmp"
			if err := os.WriteFile(tmp, append(encoded, '\n'), 0o600); err != nil {
				return err
			}
			return os.Rename(tmp, path)
		},
		VaultConfig: func(name string) (*reset.VaultConfig, error) {
			return reset.VaultConfigByName(name, run)
		},
		Resolve: func(sid, subject string, explicit bool, cfg reset.VaultConfig) (reset.Resolved, bool) {
			source := "conversation"
			if explicit {
				source = "explicit"
			}
			state := map[string]any{}
			if raw, err := os.ReadFile(filepath.Join(stateDir(), "worker-manager",
				sid+".json")); err == nil {
				_ = json.Unmarshal(raw, &state)
			}
			sessionSubject, _ := state["subject"].(string)
			if vault, _ := state["vault"].(string); vault == "" ||
				!equalFold(vault, cfg.Name) {
				sessionSubject = ""
			}
			held, heldLabel := "", ""
			matches, _ := filepath.Glob(filepath.Join(stateDir(), "worker-manager", "last-*.json"))
			for _, match := range matches {
				name := strings.TrimSuffix(strings.TrimPrefix(filepath.Base(match), "last-"), ".json")
				if equalFold(name, cfg.Name) {
					heldLabel = filepath.Base(match)
					if raw, err := os.ReadFile(match); err == nil {
						lastState := map[string]any{}
						if json.Unmarshal(raw, &lastState) == nil {
							held, _ = lastState["subject"].(string)
						}
					}
					break
				}
			}
			paneName := ""
			if pid := os.Getenv("CLAUDE_PID"); pid != "" {
				home, _ := os.UserHomeDir()
				if raw, err := os.ReadFile(filepath.Join(home, ".claude", "sessions", pid+".json")); err == nil {
					var pane map[string]any
					if json.Unmarshal(raw, &pane) == nil {
						paneName, _ = pane["name"].(string)
					}
				}
			}
			return reset.ResolveSubject(reset.SubjectDeps{
				Explicit: subject, ExplicitFrom: source,
				SessionSubject: sessionSubject,
				PaneName:       paneName,
				Held:           held,
				HeldLabel:      heldLabel,
				VaultName:      cfg.Name,
				PageFor: func(name string) (string, string) {
					return reset.PageFor(name, cfg)
				},
			})
		},
		Digest: func(subject, vault string, dry bool) ([]string, error) {
			dir, err := gateLoopStateDir()
			if err != nil {
				return nil, err
			}
			return reset.ResetDigest(dir, subject, vault, dry, time.Now())
		},
		Revalidate: func(sid string, dry bool) ([]string, error) {
			return reset.Revalidate(sid, dry, reset.RevalidateDeps{
				Load: func(s string) (map[string]any, error) {
					return openitems.Load(s, now)
				},
				Save: func(data map[string]any) error {
					return openitems.Save(data, now)
				},
				TaskDirs: func() []string {
					return openitems.ConfiguredTaskDirs(run)
				},
				Exists: openitems.OsExists,
				Now:    now,
			})
		},
		Tracked: func(subject, branch, page string, cfg reset.VaultConfig) ([]string, error) {
			return reset.TrackedSet(subject, branch, page, cfg, reset.TrackedDeps{
				MembersOf: reset.MembersOf,
				TaskRows: func() ([]reset.TaskRow, error) {
					return resetTaskRows(pkg.VaultAPIClientFromEnv(pkg.DefaultVaultAPIURL), cfg)
				},
			})
		},
		StateDir: stateDir,
		Now:      now,
	}
}

// gateLoopStateDir is the sweep-gate loop's state directory: the controller's own root
// (its notify job writes the folder), or MANAGER_GATE_LOOP_STATE_DIR when set.
func gateLoopStateDir() (string, error) {
	if dir := os.Getenv("MANAGER_GATE_LOOP_STATE_DIR"); dir != "" {
		return expandHome(dir), nil
	}
	home, err := statehome.HomeDir()
	if err != nil {
		return "", errors.Wrapf(context.Background(), err, "resolve home dir")
	}
	if home == "" {
		return "", errors.Errorf(context.Background(), "resolve home dir: empty home")
	}
	return filepath.Join(home, "Library", "Application Support", "attention-controller", "sweep-gate-loop"), nil
}

// resetTaskRows reads the vault's task rows from the vault-api list projection:
// each row's task name and its declared `goals:`. One audit log line per list
// call (success or failure); an error is returned, never read as "no tasks".
func resetTaskRows(client pkg.VaultAPIClient, cfg reset.VaultConfig) ([]reset.TaskRow, error) {
	ctx := context.Background()
	fields := []string{"vault", "path", "title", "goals"}
	start := time.Now()
	rows, err := client.ListFields(ctx, "task", fields)
	if err != nil {
		glog.Warningf(
			"vault-api list task rows fields=%s rows=0 elapsed_ms=%d err=%v",
			strings.Join(fields, ","), time.Since(start).Milliseconds(), err,
		)
		return nil, err
	}
	glog.Infof(
		"vault-api list task rows fields=%s rows=%d elapsed_ms=%d",
		strings.Join(fields, ","), len(rows), time.Since(start).Milliseconds(),
	)
	vaultName := strings.TrimSpace(cfg.Name)
	wantDir := strings.Trim(filepath.ToSlash(filepath.Clean(cfg.TasksDir)), "/")
	if wantDir == "." {
		wantDir = ""
	}
	out := make([]reset.TaskRow, 0, len(rows))
	for _, row := range rows {
		if vaultName != "" && row.Vault != "" && row.Vault != vaultName {
			continue
		}
		dir := strings.Trim(filepath.ToSlash(filepath.Dir(filepath.FromSlash(row.Path))), "/")
		if dir == "." {
			dir = ""
		}
		if dir != wantDir {
			continue
		}
		name := strings.TrimSuffix(filepath.Base(filepath.FromSlash(row.Path)), ".md")
		if name == "" {
			continue
		}
		out = append(out, reset.TaskRow{Name: name, Goals: row.Goals})
	}
	return out, nil
}

// equalFold is a case-insensitive compare without the strings import churn.
func equalFold(a, b string) bool {
	return len(a) == len(b) && stringsEqualFold(a, b)
}

// stringsEqualFold compares two strings case-insensitively.
func stringsEqualFold(a, b string) bool {
	for index := 0; index < len(a); index++ {
		ca, cb := a[index], b[index]
		if 'A' <= ca && ca <= 'Z' {
			ca += 'a' - 'A'
		}
		if 'A' <= cb && cb <= 'Z' {
			cb += 'a' - 'A'
		}
		if ca != cb {
			return false
		}
	}
	return true
}

// runVaultConfigList reads vault-cli's own config as JSON.
//
// ⚠️ **A failure returns an error, and every caller turns that into "unknown", never
// "absent".** A missing vault-cli and a vault that does not exist must not read the same.
func runVaultConfigList() (string, error) {
	var stdout, stderr strings.Builder
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "vault-cli", "--output", "json", "config", "list")
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		return "", err
	}
	return stdout.String(), nil
}

// itoa is strconv.Itoa without the import churn.
func itoa(value int) string {
	if value == 0 {
		return "0"
	}
	digits := ""
	for value > 0 {
		digits = string(rune('0'+value%10)) + digits
		value /= 10
	}
	return digits
}
