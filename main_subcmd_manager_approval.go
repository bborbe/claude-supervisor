// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package main

import (
	"os"

	"github.com/bborbe/claude-supervisor/pkg/managerapproval"
)

func init() {
	registerSubcommand("manager-approval", func(argv []string) int {
		return managerapproval.Run(subcommandContext(), argv, os.Stdin, os.Stdout, os.Stderr)
	})
}
