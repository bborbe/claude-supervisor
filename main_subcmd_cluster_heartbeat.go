// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package main

import (
	"os"

	"github.com/bborbe/claude-supervisor/pkg/clusterheartbeat"
)

// `claude-wrapper cluster-heartbeat` — read the cluster heartbeat store.
// Registered through the shared dispatcher in `main_subcommands.go`.

// init registers the helper with the subcommand dispatcher.
func init() {
	registerSubcommand("cluster-heartbeat", func(argv []string) int {
		return clusterheartbeat.Run(argv, os.Stdout, os.Stderr)
	})
}
