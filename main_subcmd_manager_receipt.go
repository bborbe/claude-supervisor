// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package main

import (
	"context"
	"os"

	"github.com/bborbe/claude-supervisor/pkg/managerreceipt"
)

// init registers the `claude-wrapper manager-receipt` subcommand — the per-round
// receipt for manager loops, ported from the retired Python helper with the same
// arguments, stdout, stderr wording and exit codes.
func init() {
	registerSubcommand("manager-receipt", func(argv []string) int {
		return managerreceipt.Run(context.Background(), argv, os.Stdout, os.Stderr)
	})
}
