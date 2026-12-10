// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package main

import (
	"context"
	"os"

	"github.com/bborbe/claude-supervisor/pkg/managerliveness"
)

// init registers the `claude-wrapper manager-liveness` subcommand — the model-free
// liveness layer for manager loops, ported from `scripts/manager-liveness.py`
// with the same arguments, stdout, stderr wording and exit codes. Callers are
// not re-pointed yet: they still run the Python script.
func init() {
	registerSubcommand("manager-liveness", func(argv []string) int {
		return managerliveness.NewRunner(os.Stdout, os.Stderr).Run(context.Background(), argv)
	})
}
