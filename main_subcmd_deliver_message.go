// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package main

import (
	"os"

	"github.com/bborbe/claude-supervisor/pkg/delivermessage"
)

// `claude-wrapper deliver-message` — deliver one message or gate answer to a live session.
// Registered through the shared dispatcher in `main_subcommands.go`.

func init() {
	registerSubcommand("deliver-message", func(argv []string) int {
		return delivermessage.Run(argv, os.Stdout, os.Stderr)
	})
}
