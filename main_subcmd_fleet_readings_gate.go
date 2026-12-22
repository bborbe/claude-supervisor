// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package main

import (
	"context"
	"os"

	"github.com/bborbe/claude-supervisor/pkg/fleetreadingsgate"
)

func init() {
	registerSubcommand("fleet-readings-gate", runFleetReadingsGate)
}

// Ported from `scripts/fleet-readings-gate.py`: `claude-wrapper fleet-readings-gate`
// decides whether the fleet readings block would render differently. Exit codes:
// 0 NOCHANGE, 10 CHANGE, 2 failure.
func runFleetReadingsGate(argv []string) int {
	return fleetreadingsgate.Run(context.Background(), argv, os.Stdout, os.Stderr)
}
