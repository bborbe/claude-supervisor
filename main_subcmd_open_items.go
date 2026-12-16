// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package main

import (
	"context"
	"os"

	"github.com/bborbe/claude-supervisor/pkg/openitems"
)

// `claude-wrapper open-items` — the per-session ledger of operator asks, ported from
// the retired Python open-items script. Registered through the shared dispatcher in
// `main_subcommands.go`.

// init registers the helper with the subcommand dispatcher.
func init() {
	registerSubcommand("open-items", func(argv []string) int {
		return openitems.Run(context.Background(), argv, os.Stdout, os.Stderr)
	})
}
