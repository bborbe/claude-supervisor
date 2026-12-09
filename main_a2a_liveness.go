// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package main

import (
	"context"
	"flag"
	"os"

	"github.com/bborbe/claude-supervisor/pkg"
)

// a2a-liveness is a one-shot read the goal-sweep reader calls. It is a flag mode on the
// installed binary rather than a separate binary, so a command step names the binary it
// already has — the same shape `-crashed-managers-mode` takes.
//
// The mode is a pure read: it never builds the supervisor, binds no listener and writes
// no state.

var (
	a2aLivenessTask = flag.String("a2a-liveness-task", "",
		"resolve one task's remote row to LIVE / FINISHED / ORPHAN / UNVERIFIED / NOT-REMOTE and exit")
	a2aLivenessEndpoint = flag.String("a2a-liveness-endpoint", "",
		"attention store base URL (default: $ATTENTION_STORE_URL or http://localhost:18080)")
	a2aLivenessScriptsDir = flag.String("a2a-liveness-scripts-dir", "",
		"directory holding session-ids.py and session-liveness.py (default: the deployed marketplace clone)")
)

// maybeRunA2ALiveness runs the one-shot resolution and exits when its task flag is set.
func maybeRunA2ALiveness(ctx context.Context) {
	if *a2aLivenessTask == "" {
		return
	}
	os.Exit(runA2ALivenessMode(ctx))
}

func runA2ALivenessMode(ctx context.Context) int {
	return pkg.RunA2ALiveness(ctx, pkg.A2ALivenessConfig{
		TaskFile:    *a2aLivenessTask,
		Endpoint:    *a2aLivenessEndpoint,
		EndpointEnv: os.Getenv("ATTENTION_STORE_URL"),
		ScriptsDir:  *a2aLivenessScriptsDir,
	}, os.Stdout, os.Stderr)
}
