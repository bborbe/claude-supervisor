// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package main

import (
	"context"
	"os"

	"github.com/bborbe/claude-supervisor/pkg/standingpermission"
)

// `claude-wrapper standing-permission` — the asking half of the standing-grant pair:
// post one attention card for a permission key and, after `ANSWERED: yes, standing`,
// store the grant; `check` is the consuming half. A port of
// `scripts/standing-permission.py`, with the same arguments, stdout and exit codes.
//
// Registered through the shared dispatcher in `main_subcommands.go`.

// init registers the helper with the subcommand dispatcher.
func init() {
	registerSubcommand("standing-permission", func(argv []string) int {
		return standingpermission.Run(context.Background(), standingpermission.Config{
			Entries: loadPermissionTierAllowlist(),
		}, argv, os.Stdout, os.Stderr)
	})
}
