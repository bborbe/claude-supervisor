// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package main

import (
	"context"
	"os"

	"github.com/bborbe/claude-supervisor/pkg/gateadmit"
)

// init registers the gate-admit subcommand with the shared dispatcher.
func init() {
	registerSubcommand("gate-admit", func(argv []string) int {
		return gateadmit.Main(context.Background(), argv, os.Stdout, os.Stderr)
	})
}
