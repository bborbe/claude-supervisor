// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package main

import (
	"os"

	"github.com/bborbe/claude-supervisor/pkg/driveledger"
)

// init registers the `claude-wrapper drive-ledger` subcommand — the fleet-drive
// ledger's one writer, ported from `scripts/drive-ledger.py`. The fleet-drive
// agent runs it twice a round (`read`, then `merge` with the round's entries on
// stdin); the arguments, stdout and exit codes are identical.
func init() {
	registerSubcommand("drive-ledger", func(argv []string) int {
		return driveledger.Run(argv, os.Stdin, os.Stdout, os.Stderr)
	})
}
