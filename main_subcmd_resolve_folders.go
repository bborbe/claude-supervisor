// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package main

import (
	"context"
	"io"
	"os"

	"github.com/bborbe/claude-supervisor/pkg/resolvefolders"
)

// `claude-wrapper resolve-folders` — the vault's three declared folders, read
// from `vault-cli config list`. Registered through the shared dispatcher in
// `main_subcommands.go`.
//
// It replaces the Python script this port deletes, keeping its arguments, stdout
// and exit codes, and adding `probe` — the producer that emits this row's own
// `action=resolve-folders result=…` line.
func init() {
	registerSubcommand("resolve-folders", func(argv []string) int {
		return runResolveFolders(argv, os.Stdout, os.Stderr)
	})
}

// runResolveFolders dispatches one invocation.
func runResolveFolders(argv []string, out, errOut io.Writer) int {
	return resolvefolders.RunCLI(
		context.Background(), resolvefolders.DefaultDeps(), argv, out, errOut,
	)
}
