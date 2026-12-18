// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package main

import (
	"os"

	"github.com/bborbe/claude-supervisor/pkg/sessionscope"
)

// `claude-wrapper session-scope` — which goal a session belongs to, read from the
// vault. Registered through the shared dispatcher in `main_subcommands.go`.

// init registers the helper with the subcommand dispatcher.
func init() {
	registerSubcommand("session-scope", func(argv []string) int {
		return sessionscope.Run(argv, sessionscope.Options{}, os.Stdout, os.Stderr)
	})
}
