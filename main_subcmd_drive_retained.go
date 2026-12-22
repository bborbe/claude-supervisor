// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package main

import (
	"os"

	"github.com/bborbe/claude-supervisor/pkg/driveretained"
)

// `claude-wrapper drive-retained` — the round's re-probe of the drive ledger's
// retained rows (`scripts/drive-retained.py`). Registered through the shared
// dispatcher in `main_subcommands.go`.

func init() {
	registerSubcommand("drive-retained", func(argv []string) int {
		return driveretained.Run(argv, os.Stdout, os.Stderr, driveretained.Deps{})
	})
}
