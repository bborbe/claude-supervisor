// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package main

import (
	"context"
	"os"

	"github.com/bborbe/claude-supervisor/pkg/goalstall"
)

// init registers the `claude-wrapper goal-stall` subcommand — the goal round's
// stall detector and its dedup-keyed recheck card.
func init() {
	registerSubcommand("goal-stall", func(argv []string) int {
		return goalstall.Run(context.Background(), argv, os.Stdout, os.Stderr)
	})
}
