// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"github.com/bborbe/claude-supervisor/pkg"
)

// The first two `claude-wrapper <name>` helpers, ported from the Python scripts a
// command or agent runs by hand. Each runner only parses arguments and delegates to
// its pkg implementation, so the behaviour is testable without a process.

// init registers this batch with the subcommand dispatcher.
func init() {
	registerSubcommand("closure-name-safe", func(argv []string) int {
		return runClosureNameSafe(argv, os.Stdout, os.Stderr)
	})
	registerSubcommand("pane-less-report", func(argv []string) int {
		return runPaneLessReport(argv, os.Stdout, os.Stderr)
	})
	registerSubcommand("stamp-check", func(argv []string) int {
		return runStampCheck(argv, os.Stdout, os.Stderr)
	})
	registerSubcommand("wake-misses", func(argv []string) int {
		return runWakeMisses(argv, os.Stdout, os.Stderr)
	})
	registerSubcommand("undriven-plan", func(argv []string) int {
		return runUndrivenPlan(argv, os.Stdin, os.Stdout, os.Stderr)
	})
}

// stampCheckLister builds the vault-api lister the stamp-check command reads
// through; a variable so tests can inject a fake.
var stampCheckLister = func() pkg.VaultScopedTaskLister {
	return pkg.VaultAPIClientFromEnv(*flaggedTickVaultAPIURL)
}

// stampCheckVaultName resolves the registered vault name for a tasks directory
// from vault-api's vault list; a variable so tests can inject a fake.
var stampCheckVaultName = func(ctx context.Context, tasksDir string) (string, error) {
	return pkg.StampCheckVaultForTasksDir(
		ctx,
		pkg.NewVaultAPILister(pkg.VaultAPIClientFromEnv(*flaggedTickVaultAPIURL)),
		tasksDir,
	)
}

// runStampCheck is `stamp-check <tasks_dir> [--json]`. The flag may follow the
// positional (the callers write it that way and argparse accepts it), so it is
// lifted out before the FlagSet would stop at the positional.
func runStampCheck(argv []string, out, errOut io.Writer) int {
	var asJSON bool
	var positional []string
	for _, arg := range argv {
		if arg == "--json" || arg == "-json" {
			asJSON = true
			continue
		}
		positional = append(positional, arg)
	}
	if len(positional) != 1 {
		fmt.Fprintln(errOut, "usage: stamp-check <tasks_dir> [--json]")
		return 2
	}
	ctx := context.Background()
	return pkg.RunStampCheck(
		ctx,
		stampCheckLister(),
		stampCheckVaultName,
		positional[0],
		asJSON,
		out,
		errOut,
	)
}

// runClosureNameSafe is `closure-name-safe <name>`: exit 0 safe, 1 unsafe, 2 usage.
func runClosureNameSafe(argv []string, out, errOut io.Writer) int {
	if len(argv) != 1 {
		fmt.Fprintln(errOut, "usage: closure-name-safe <name>")
		return 2
	}
	name := argv[0]
	offenders := pkg.ClosureNameOffenders(name)
	if len(offenders) == 0 {
		fmt.Fprintf(out, "SAFE: %s\n", pkg.PyRepr(name))
		return 0
	}
	shown := make([]string, 0, len(offenders))
	for _, char := range offenders {
		shown = append(shown, pkg.PyReprRune(char))
	}
	fmt.Fprintf(out, "UNSAFE: %s carries %s — do not interpolate it into a shell word\n",
		pkg.PyRepr(name), strings.Join(shown, " "))
	return 1
}

// runPaneLessReport is `pane-less-report --session … --pane …`.
func runPaneLessReport(argv []string, out, errOut io.Writer) int {
	flags := flag.NewFlagSet("pane-less-report", flag.ContinueOnError)
	flags.SetOutput(errOut)
	session := flags.String("session", "", "the manager's session id")
	pane := flags.String("pane", "", "the pane the round resolved; empty = pane-less")
	stateDir := flags.String("state-dir", pkg.PaneLessStateDir(), "state directory")
	threshold := flags.Int("threshold", pkg.PaneLessDefaultThreshold,
		"consecutive pane-less rounds before reporting")
	if err := flags.Parse(argv); err != nil {
		return 2
	}
	return pkg.RunPaneLessReport(pkg.PaneLessReportConfig{
		Session:   *session,
		Pane:      *pane,
		StateDir:  *stateDir,
		Threshold: *threshold,
	}, out, errOut)
}

// wakeMissesStateDir is the flag default: the gate's own env override, else the
// per-user state directory. The env read lives here, not in pkg — a library that
// reads the environment cannot be tested or reused.
func wakeMissesStateDir() string {
	if fromEnv := os.Getenv("SWEEP_GATE_LOOP_STATE_DIR"); fromEnv != "" {
		return fromEnv
	}
	return pkg.WakeMissesDefaultStateDir()
}

// runWakeMisses is `wake-misses [--state-dir …] [--max-age-hours …] [--now …]`.
func runWakeMisses(argv []string, out, errOut io.Writer) int {
	flags := flag.NewFlagSet("wake-misses", flag.ContinueOnError)
	flags.SetOutput(errOut)
	stateDir := flags.String("state-dir", wakeMissesStateDir(), "the sweep-gate loop state dir")
	maxAgeHours := flags.Float64("max-age-hours", pkg.WakeMissesDefaultMaxAgeHours,
		"window a miss is counted in")
	now := flags.Float64("now", 0, "epoch override (tests and fixtures)")
	if err := flags.Parse(argv); err != nil {
		return 2
	}
	cfg := pkg.WakeMissesConfig{StateDir: *stateDir, MaxAgeHours: *maxAgeHours}
	if *now != 0 {
		fixed := *now
		cfg.Now = func() time.Time {
			seconds := int64(fixed)
			nanos := int64((fixed - float64(seconds)) * 1e9)
			return time.Unix(seconds, nanos)
		}
	}
	return pkg.RunWakeMisses(cfg, out, errOut)
}

// runUndrivenPlan is `undriven-plan decide`, reading the payload from stdin.
func runUndrivenPlan(argv []string, stdin io.Reader, out, errOut io.Writer) int {
	return pkg.RunUndrivenPlan(argv, stdin, out, errOut)
}
