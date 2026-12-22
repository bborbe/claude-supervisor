// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package main

import (
	"context"
	"os"

	"github.com/bborbe/claude-supervisor/pkg/restartworker"
)

// `claude-wrapper restart-worker` — the Go home of `scripts/restart-worker.py`, the
// session GUARD library the fleet's scripts share: the dry-run refusal probe with the
// script's own arguments, stdout and exit codes, plus the JSON query verbs the four
// Python consumers call instead of loading the script by path.
func init() {
	registerSubcommand("restart-worker", func(argv []string) int {
		return restartworker.Run(context.Background(), argv, os.Stdout, os.Stderr)
	})
}
