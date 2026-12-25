// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package main

import (
	"context"
	"os"

	"github.com/bborbe/claude-supervisor/pkg/flaggedtriage"
)

// `claude-wrapper flagged-triage` — one verdict per flagged row of the daemon's
// openable census, read-only. Registered through the shared dispatcher in
// `main_subcommands.go`.

func init() {
	registerSubcommand("flagged-triage", func(argv []string) int {
		return flaggedtriage.Run(
			context.Background(), argv, os.Stdout, os.Stderr, flaggedtriage.Deps{})
	})
}
