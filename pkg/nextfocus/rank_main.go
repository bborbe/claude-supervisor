// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package nextfocus

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"time"

	"github.com/bborbe/claude-supervisor/pkg"
)

// rankOptions are the verb's parsed flags. `--gate-*` are the modes
// `scripts/fleet-readings-gate.py` calls: it is Python, so it reaches the four
// functions it used to import from the deleted Python ranking script (`period_keys`, `plan_path`,
// `read_alerts`, `read_capacity`) through this binary instead.
type rankOptions struct {
	vault         string
	tasksDir      string
	now           string
	live          *int
	target        *int
	plugin        string
	alertsScript  string
	stateDir      string
	asJSON        bool
	gatePlanPaths bool
	gateAlerts    bool
	gateCapacity  bool
}

// RankMain is `claude-wrapper next-focus` — the port of the deleted Python ranking script.
func RankMain(argv []string, deps MainDeps) int {
	opts, err := parseRankOptions(argv, deps.Stderr)
	if err != nil {
		return 2
	}
	ctx := context.Background()
	if opts.gatePlanPaths {
		return runGatePlanPaths(ctx, opts, deps)
	}
	if opts.gateAlerts {
		return runGateAlerts(ctx, opts, deps)
	}
	if opts.gateCapacity {
		return runGateCapacity(ctx, opts, deps)
	}
	return runRank(ctx, opts, deps)
}

func parseRankOptions(argv []string, stderr io.Writer) (rankOptions, error) {
	fs := flag.NewFlagSet("next-focus", flag.ContinueOnError)
	fs.SetOutput(stderr)
	opts := rankOptions{}
	liveFlag := fs.Int("live", 0, "live worker count override")
	targetFlag := fs.Int("target", 0, "worker target override")
	fs.StringVar(&opts.vault, "vault", "", "vault root")
	fs.StringVar(&opts.tasksDir, "tasks-dir", "25 Tasks", "vault-relative tasks directory")
	fs.StringVar(&opts.now, "now", "", "ISO date or datetime; default now (a date means its local start)")
	fs.StringVar(&opts.plugin, "plugin", defaultPluginRoot(), "plugin root")
	fs.StringVar(&opts.alertsScript, "alerts-script", "", "alert script to run; default is <vault>/.claude/scripts/prometheus-alerts.sh")
	fs.StringVar(&opts.stateDir, "state-dir", "", "dismissal state dir; default "+DefaultDismissedDir())
	fs.BoolVar(&opts.asJSON, "json", false, "emit JSON")
	fs.BoolVar(&opts.gatePlanPaths, "gate-plan-paths", false, "emit period keys and plan paths as JSON (gate mode)")
	fs.BoolVar(&opts.gateAlerts, "gate-alerts", false, "emit the alerts state and lines as JSON (gate mode)")
	fs.BoolVar(&opts.gateCapacity, "gate-capacity", false, "emit the capacity read as JSON (gate mode)")
	if err := fs.Parse(argv); err != nil {
		return opts, err
	}
	visited := map[string]bool{}
	fs.Visit(func(f *flag.Flag) { visited[f.Name] = true })
	if visited["live"] {
		opts.live = liveFlag
	}
	if visited["target"] {
		opts.target = targetFlag
	}
	return opts, nil
}

func runRank(ctx context.Context, opts rankOptions, deps MainDeps) int {
	if opts.vault == "" {
		_, _ = fmt.Fprintln(deps.Stderr, "usage: claude-wrapper next-focus --vault <vault> [--tasks-dir <dir>] [--now <ISO>] [--json]")
		return 2
	}
	if !deps.IsDir(opts.vault) {
		_, _ = fmt.Fprintf(deps.Stderr, "next-focus: REFUSED — vault not found: %s\n", opts.vault)
		return 2
	}
	moment, err := resolveRankNow(ctx, opts.now)
	if err != nil {
		_, _ = fmt.Fprintf(deps.Stderr, "next-focus: REFUSED — bad --now: %s\n", opts.now)
		return 2
	}
	result, err := Build(ctx, opts.vault, opts.tasksDir, dateOnly(moment), opts.live, opts.target,
		opts.plugin, opts.alertsScript, moment, opts.stateDir, deps.VaultAPI, deps.Stderr)
	if err != nil {
		_, _ = fmt.Fprintf(deps.Stderr, "next-focus: FAILED — %v\n", err)
		return 2
	}
	if opts.asJSON {
		raw, marshalErr := json.MarshalIndent(result, "", "  ")
		if marshalErr != nil {
			_, _ = fmt.Fprintf(deps.Stderr, "next-focus: FAILED — %v\n", marshalErr)
			return 2
		}
		_, _ = fmt.Fprintln(deps.Stdout, string(raw))
		return 0
	}
	_, _ = fmt.Fprintln(deps.Stdout, result.Render)
	return 0
}

func resolveRankNow(ctx context.Context, value string) (time.Time, error) {
	if value == "" {
		// `nil` is AsNow's own "now" — the same reading `as_now(None)` gave the Python.
		return pkg.AsNow(ctx, nil)
	}
	return pkg.AsNow(ctx, value)
}

func dateOnly(moment time.Time) time.Time {
	return time.Date(moment.Year(), moment.Month(), moment.Day(), 0, 0, 0, 0, time.UTC)
}

func defaultPluginRoot() string {
	if value := os.Getenv("CLAUDE_PLUGIN_ROOT"); value != "" {
		return value
	}
	if exe, err := os.Executable(); err == nil {
		return filepath.Dir(exe)
	}
	return ""
}

type gatePlanPathsResult struct {
	PeriodKeys map[string]string `json:"period_keys"`
	PlanPaths  map[string]string `json:"plan_paths"`
}

func runGatePlanPaths(ctx context.Context, opts rankOptions, deps MainDeps) int {
	if opts.vault == "" {
		_, _ = fmt.Fprintln(deps.Stderr, "next-focus: gate-plan-paths requires --vault")
		return 2
	}
	moment, err := resolveRankNow(ctx, opts.now)
	if err != nil {
		_, _ = fmt.Fprintf(deps.Stderr, "next-focus: REFUSED — bad --now: %s\n", opts.now)
		return 2
	}
	keys := PeriodKeys(dateOnly(moment))
	paths := map[string]string{}
	for _, period := range []string{"weekly", "monthly", "quarterly", "yearly"} {
		paths[period] = PlanPath(opts.vault, period, keys[period])
	}
	return writeJSON(deps, gatePlanPathsResult{PeriodKeys: keys, PlanPaths: paths})
}

type gateAlertsResult struct {
	State string   `json:"state"`
	Lines []string `json:"lines"`
}

func runGateAlerts(ctx context.Context, opts rankOptions, deps MainDeps) int {
	if opts.vault == "" {
		_, _ = fmt.Fprintln(deps.Stderr, "next-focus: gate-alerts requires --vault")
		return 2
	}
	state, lines := ReadAlerts(ctx, opts.vault, opts.alertsScript)
	return writeJSON(deps, gateAlertsResult{State: state, Lines: lines})
}

type gateCapacityResult struct {
	Live   *int   `json:"live"`
	Target *int   `json:"target"`
	Source string `json:"source"`
}

func runGateCapacity(ctx context.Context, opts rankOptions, deps MainDeps) int {
	live, target, source := ReadCapacity(ctx, nil, nil, opts.plugin)
	return writeJSON(deps, gateCapacityResult{Live: live, Target: target, Source: source})
}

func writeJSON(deps MainDeps, value any) int {
	raw, err := json.MarshalIndent(value, "", "  ")
	if err != nil {
		_, _ = fmt.Fprintf(deps.Stderr, "next-focus: FAILED — %v\n", err)
		return 2
	}
	_, _ = fmt.Fprintln(deps.Stdout, string(raw))
	return 0
}
