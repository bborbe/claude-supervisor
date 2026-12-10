// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package main

import (
	"context"
	"os"

	"github.com/bborbe/claude-supervisor/pkg/fleetkeepalive"
)

// init registers the `claude-wrapper fleet-keepalive` subcommand — the fleet
// tier's keep-alive detector, ported from `scripts/fleet-keepalive.py`. Its
// caller is `scripts/fleet-keeper.py`, which probes it as a subprocess.
func init() {
	registerSubcommand("fleet-keepalive", func(argv []string) int {
		runner := &fleetkeepalive.Runner{Out: os.Stdout}
		return runner.Run(context.Background(), argv)
	})
}
