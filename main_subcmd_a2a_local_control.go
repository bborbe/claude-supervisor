// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package main

import (
	"os"

	"github.com/bborbe/claude-supervisor/pkg/a2alocalcontrol"
)

// `claude-wrapper a2a-local-control` — drive the a2a-worker-controller's CONTROL call
// against the LOCAL backend. Registered through the shared dispatcher in
// `main_subcommands.go`.

// init registers the helper with the subcommand dispatcher.
func init() {
	registerSubcommand("a2a-local-control", func(argv []string) int {
		return a2alocalcontrol.Run(argv, os.Stdout, os.Stderr)
	})
}
