// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package main

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/bborbe/errors"
	"github.com/golang/glog"

	"github.com/bborbe/claude-supervisor/pkg"
	"github.com/bborbe/claude-supervisor/pkg/fleetreset"
)

// `claude-wrapper fleet-reset` — clear the fleet's remembered state. Destructive; the
// confirm token is checked before anything is read.

func init() {
	registerSubcommand("fleet-reset", func(argv []string) int {
		args := fleetreset.Args{Root: "~/.claude", Grace: 10}
		if env := os.Getenv("SUPERVISOR_FLEET_RESET_ROOT"); env != "" {
			args.Root = env
		}
		for i := 0; i < len(argv); i++ {
			switch argv[i] {
			case "--dry-run":
				args.DryRun = true
			case "--strip-task-links":
				args.StripTaskLinks = true
			case "--root", "--confirm", "--task-dir", "--grace":
				if i+1 >= len(argv) {
					return 2
				}
				value := argv[i+1]
				i++
				switch argv[i-1] {
				case "--root":
					args.Root = value
				case "--confirm":
					args.Confirm = value
				case "--task-dir":
					args.TaskDirs = append(args.TaskDirs, value)
				case "--grace":
					parsed, err := strconv.ParseFloat(value, 64)
					if err != nil {
						return 2
					}
					args.Grace = parsed
				}
			default:
				return 2
			}
		}
		pattern, err := fleetResetPattern()
		if err != nil {
			fmt.Fprintf(os.Stderr, "❌ fleet-reset: invalid SUPERVISOR_FLEET_RESET_PROC_PATTERN: %v\n", err)
			return 2
		}
		return fleetreset.Main(args, fleetResetDeps(pattern))
	})
}

// fleetResetDeps wires the verb to the real system.
func fleetResetDeps(pattern *regexp.Regexp) fleetreset.MainDeps {
	proc := fleetreset.ProcDeps{
		Self:   os.Getpid(),
		Parent: os.Getppid(),
		Run: func(args []string) (string, int, error) {
			out, err := runPS(args)
			if err != nil {
				return "", 1, err
			}
			return out, 0, nil
		},
		Kill0: killZero,
	}
	vaultAPI := pkg.VaultAPIClientFromEnv(pkg.DefaultVaultAPIURL)
	return fleetreset.MainDeps{
		Stores: fleetreset.NewStores,
		Lock: func(stores fleetreset.Stores, dryRun bool) (func(), error) {
			return fleetreset.Lock(fleetreset.LockDeps{Acquire: acquireLock}, stores.Lock, dryRun)
		},
		TaskVaults: func(explicit []string) []fleetreset.VaultRef {
			return fleetreset.TaskVaults(explicit, fleetreset.TaskDirDeps{
				Override: os.Getenv("SUPERVISOR_VAULT_CONFIG"),
				Run: func(args []string) (string, int, error) {
					return runVaultCLI(args)
				},
			})
		},
		Stop: func(stores fleetreset.Stores, dryRun bool, grace float64) ([]string, []fleetreset.Survivor, int) {
			return fleetreset.StopSessions(fleetreset.StopDeps{
				Proc:          proc,
				Registry:      fleetreset.RegistryEntries(stores.Sessions),
				SessionsDir:   stores.Sessions,
				SelfSessionID: os.Getenv("CLAUDE_CODE_SESSION_ID"),
				Pattern:       pattern,
				Grace:         grace,
				DryRun:        dryRun,
				Unlink:        func(path string) error { return os.Remove(path) },
				Kill:          signalProcess,
				WaitGone: func(pid int, grace float64) bool {
					return fleetreset.WaitGone(fleetreset.WaitDeps{
						Now:      monotonicSeconds,
						Sleep:    sleepSeconds,
						PidAlive: func(p int) bool { return fleetreset.PidAlive(proc, p) },
					}, pid, grace)
				},
			})
		},
		ClearDir:   fleetreset.ClearJSONDir,
		ClearFile:  fleetreset.ClearFile,
		CountHolds: fleetreset.CountHolds,
		FileCount:  fleetreset.FileCount,
		Registry:   fleetreset.RegistryEntries,
		Snapshot: func(stores fleetreset.Stores, ids []string) *fleetreset.LinkState {
			memo := map[string]fleetreset.Verdict{}
			state := &fleetreset.LinkState{
				Verdict: func(sid string) fleetreset.Verdict {
					return fleetreset.SessionVerdict(fleetreset.VerdictDeps{
						Probe: probeLiveness,
						Memo:  memo,
					}, sid)
				},
				Alive: func(sid string) bool {
					return fleetreset.IdentityAlive(proc, sid, stores.Sessions)
				},
			}
			state.Snapshot(ids)
			return state
		},
		Sessions: func(ctx context.Context, vaults []fleetreset.VaultRef) ([]string, error) {
			return fleetreset.AllSessionIDs(ctx, vaultAPI, vaults)
		},
		Strip: func(ctx context.Context, vaults []fleetreset.VaultRef, dryRun bool, state *fleetreset.LinkState) (int, int, int, error) {
			return fleetreset.StripTaskLinks(ctx, vaultAPI, vaults, dryRun, state, clearTaskField)
		},
		Out: os.Stdout,
	}
}

// clearTaskField clears one frontmatter key on one task page through vault-cli.
//
// The strip's write half goes through vault-cli rather than rewriting the page
// itself: the vault has one writer, and `task clear` removes the key and its
// indented block while leaving every other line untouched.
func clearTaskField(ctx context.Context, vault, taskName, key string) error {
	start := time.Now()
	// `--` terminates flag parsing, so a vault-controlled task name starting with
	// `-` is a positional argument and never a flag to vault-cli.
	output, err := exec.CommandContext(
		ctx, "vault-cli", "--vault", vault, "task", "clear", "--", taskName, key,
	).CombinedOutput()
	if err != nil {
		glog.Warningf(
			"exec vault-cli task clear vault=%q task=%q key=%q elapsed_ms=%d err=%v",
			vault, taskName, key, time.Since(start).Milliseconds(), err,
		)
		return errors.Wrapf(ctx, err, "vault-cli task clear %q %q on vault %q: %s",
			taskName, key, vault, strings.TrimSpace(string(output)))
	}
	glog.Infof(
		"exec vault-cli task clear vault=%q task=%q key=%q elapsed_ms=%d",
		vault, taskName, key, time.Since(start).Milliseconds(),
	)
	return nil
}

// fleetResetPattern is SUPERVISOR_FLEET_RESET_PROC_PATTERN, defaulting to `claude`.
// An invalid pattern is an error, never a silent fallback to the default.
func fleetResetPattern() (*regexp.Regexp, error) {
	pattern := os.Getenv("SUPERVISOR_FLEET_RESET_PROC_PATTERN")
	if pattern == "" {
		pattern = "claude"
	}
	compiled, err := regexp.Compile("(?i)" + pattern)
	if err != nil {
		return nil, err
	}
	return compiled, nil
}

// unusedRefs keeps the wiring honest while the four process primitives live below.
var _ = fmt.Sprint
