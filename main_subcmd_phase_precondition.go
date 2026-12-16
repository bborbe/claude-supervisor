// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package main

import (
	"context"
	"flag"
	"io"
	"os"

	"github.com/bborbe/claude-supervisor/pkg"
)

// `claude-wrapper phase-precondition` — the phase precondition's verdict for one
// subject page. Registered through the shared dispatcher in `main_subcommands.go`.

// init registers the helper with the subcommand dispatcher.
func init() {
	registerSubcommand("phase-precondition", func(argv []string) int {
		return runPhasePrecondition(argv, os.Stdout, os.Stderr)
	})
}

// runPhasePrecondition is `phase-precondition --page <path> --branch goal|topic`.
//
// The page is resolved to its row through vault-api, so this command reads no
// page off disk: the vault is derived from the path, and the row's `phase`,
// `flag` and `flag_set_by` are what the verdict decides on.
func runPhasePrecondition(argv []string, out, errOut io.Writer) int {
	flags := flag.NewFlagSet("phase-precondition", flag.ContinueOnError)
	flags.SetOutput(errOut)
	page := flags.String("page", "", "the subject page")
	branch := flags.String("branch", "", "goal or topic")
	if err := flags.Parse(argv); err != nil {
		return 2
	}
	if *page == "" || *branch == "" {
		io.WriteString(errOut, "usage: phase-precondition --page <path> --branch goal|topic\n")
		return 2
	}
	client := pkg.VaultAPIClientFromEnv(pkg.DefaultVaultAPIURL)
	lister := pkg.NewCachingVaultLister(pkg.NewVaultAPILister(client), pkg.VaultListCacheTTL)
	return pkg.RunPhasePrecondition(context.Background(), client, lister, *page, *branch, out, errOut)
}
