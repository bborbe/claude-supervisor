// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package main

import (
	"context"
	"os"

	"github.com/bborbe/claude-supervisor/pkg/ownershipclaim"
)

// `claude-wrapper ownership-claim` — the Go port of `scripts/ownership-claim.py`:
// claim | release | list over the ownership-claim store, same argv, stdout and
// exit codes (0 ok, 3 held, 2 usage, 1 no manager id).
func init() {
	registerSubcommand("ownership-claim", func(argv []string) int {
		return ownershipclaim.Run(
			context.Background(), argv, ownershipclaim.DefaultDeps(os.Stdout, os.Stderr))
	})
}
