// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package main

import (
	"os"

	"github.com/bborbe/claude-supervisor/pkg/resourcelock"
)

// `claude-wrapper resource-lock` — the topic-page resource lock
// (`scripts/resource-lock.py`). Registered through the shared dispatcher in
// `main_subcommands.go`.

func init() {
	registerSubcommand("resource-lock", func(argv []string) int {
		return resourcelock.Run(argv, os.Stdout, os.Stderr, resourcelock.Deps{})
	})
}
