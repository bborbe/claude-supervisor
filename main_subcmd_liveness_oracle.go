// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package main

import (
	"context"
	"os"

	"github.com/bborbe/claude-supervisor/pkg/livenessoracle"
)

func init() {
	registerSubcommand("liveness-oracle", runLivenessOracle)
}

// Ported from `scripts/liveness-oracle.py`: `claude-wrapper liveness-oracle --check <id>`
// asks the wrapper's oracle endpoint (WRAPPER_LIVENESS_ORACLE_URL, else
// 127.0.0.1:18090) and falls back to the in-process oracle when it is unreachable
// or answers `unknown`; `--list` / `--list --json` read the session-heartbeat and
// session-ledger endpoints plus the identity registry.
//
// Exit codes for `--check`: 0 LIVE / 1 ABSENT / 2 UNKNOWN / 3 AMBIGUOUS /
// 4 MALFORMED. LIVE goes to stdout and every other verdict to stderr.
func runLivenessOracle(argv []string) int {
	return livenessoracle.Run(context.Background(), argv, os.Stdout, os.Stderr)
}
