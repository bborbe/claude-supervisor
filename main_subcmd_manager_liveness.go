// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package main

import (
	"context"
	"os"

	"github.com/bborbe/claude-supervisor/pkg"
	"github.com/bborbe/claude-supervisor/pkg/managerliveness"
)

// init registers the `claude-wrapper manager-liveness` subcommand — the model-free
// liveness layer for manager loops, ported from `manager-liveness`
// with the same arguments, stdout, stderr wording and exit codes. The daemon's
// Go callers run the port in-process; the Python script remains only for non-Go
// callers until a follow-up re-points them.
func init() {
	registerSubcommand("manager-liveness", func(argv []string) int {
		client := pkg.VaultAPIClientFromEnv(pkg.DefaultVaultAPIURL)
		return managerliveness.NewRunner(os.Stdout, os.Stderr,
			managerliveness.WithWorkers(pkg.NewEnvLiveWorkerLister()),
			// The defer-date gate reads the index, not the page: `defer_date` is a
			// typed row field, and the adapter resolves the `--vault PATH` the flag
			// carries to the NAME the index filters on.
			managerliveness.WithVaultSubjectRows(
				pkg.NewVaultSubjectRows(client, pkg.NewVaultAPILister(client)),
			)).Run(context.Background(), argv)
	})
}
