// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

// Command hook is the single Claude Code hook entry for the Bash guard chain.
//
// It replaces the per-call script chain: one process per event instead of
// twenty processes and sixty-odd children. Install it and register it in
// ~/.claude/settings.json as `hook || exit 2`, so a missing or crashed binary
// refuses the call rather than allowing it.
package main

import (
	"context"
	"log/slog"
	"os"

	"github.com/bborbe/claude-supervisor/pkg/hook"
	"github.com/bborbe/claude-supervisor/pkg/regressionrepair"
	"github.com/bborbe/claude-supervisor/pkg/regressionsweep"
)

func main() {
	if len(os.Args) > 1 && os.Args[1] == "regression-sweep-round" {
		os.Exit(runRegressionSweepRound(os.Args[2:]))
	}
	// No signal handler: the stdin read below cannot be cancelled by a context, so
	// trapping SIGINT and SIGTERM would only make a waiting hook ignore them. The
	// default action ends the process non-zero, which still refuses the call.
	ctx := context.Background()
	if err := hook.Run(ctx, hook.NewDefaultRegistry(), os.Stdin, os.Stdout); err != nil {
		slog.Error("hook failed", "error", err)
		// Exit 2 blocks the tool call. A broken hook must fail closed: a guard
		// that silently stops guarding is worse than a refused command.
		os.Exit(2)
	}
}

// sweepConfig and repairConfig build the round's configs; tests override them
// to point the readers at a fixture vault-api client.
var (
	sweepConfig  = regressionsweep.DefaultConfig
	repairConfig = regressionrepair.DefaultConfig
)

// runRegressionSweepRound runs the detached round the regression-sweep guard
// starts: the sweep, then the repair filer only when the sweep succeeded.
func runRegressionSweepRound(args []string) int {
	if len(args) < 6 {
		return 2
	}
	topic, vault, out, receipt, historyDir, goal := args[0], args[1], args[2], args[3], args[4], args[5]
	code := regressionsweep.Main([]string{
		"--topic", topic, "--vault", vault, "--out", out,
		"--round-receipt", receipt, "--history-dir", historyDir,
	}, sweepConfig())
	if code != 0 {
		return code
	}
	return regressionrepair.Main([]string{
		"--reading", out, "--vault", vault, "--topic", topic, "--goal", goal,
	}, repairConfig())
}
