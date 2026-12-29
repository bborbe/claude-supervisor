// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package main

import (
	"os"
	"time"

	"github.com/bborbe/claude-supervisor/pkg"
	"github.com/bborbe/claude-supervisor/pkg/topicstart"
)

// `claude-wrapper topic-start` — decides which approved goals a topic manager
// starts a goal manager for (docs/design.md R10).
//
// Registered through the shared dispatcher in `main_subcommands.go`.

func init() {
	registerSubcommand("topic-start", func(argv []string) int {
		return topicstart.Run(
			subcommandContext(), argv, pkg.VaultAPIClientFromEnv(pkg.VaultAPIURL()),
			time.Now, os.Stdin, os.Stdout, os.Stderr)
	})
}
