// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package main

import (
	"os"

	"github.com/bborbe/claude-supervisor/pkg/incidentledger"
)

// `claude-wrapper incident-ledger` — the worker-blocker incident ledger (open | close |
// escalate | share | list | prune). Registered through the shared dispatcher in
// `main_subcommands.go`.

// init registers the helper with the subcommand dispatcher.
func init() {
	registerSubcommand("incident-ledger", func(argv []string) int {
		return incidentledger.Run(argv, os.Stdout, os.Stderr)
	})
}
