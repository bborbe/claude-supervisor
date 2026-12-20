// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package main

import (
	"context"
	"os"

	"github.com/bborbe/claude-supervisor/pkg/gateanswercheck"
)

// init registers the gate-answer-check subcommand with the shared dispatcher.
func init() {
	registerSubcommand("gate-answer-check", func(argv []string) int {
		return gateanswercheck.Main(context.Background(), argv, os.Stdout, os.Stderr)
	})
}
