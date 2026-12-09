// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package main

import (
	"flag"
	"fmt"
	"io"
	"os"

	"github.com/bborbe/claude-supervisor/pkg"
)

// `claude-wrapper opened-recently` — the batch's per-run memory, read from the
// spawn ledger. Registered through the shared dispatcher in `main_subcommands.go`.

// init registers the helper with the subcommand dispatcher.
func init() {
	registerSubcommand("opened-recently", func(argv []string) int {
		return runOpenedRecently(argv, os.Stdout, os.Stderr)
	})
}

// runOpenedRecently is
// `opened-recently --subject <name> [--minutes 60] [--endpoint URL] [--now ISO] [--json]`.
func runOpenedRecently(argv []string, out, errOut io.Writer) int {
	flags := flag.NewFlagSet("opened-recently", flag.ContinueOnError)
	flags.SetOutput(errOut)
	subject := flags.String("subject", "", "the row's subject — the label the spawn would carry")
	minutes := flags.Int("minutes", pkg.OpenedRecentlyDefaultWindowMinutes,
		"window length in minutes")
	endpoint := flags.String("endpoint", "", "attention-store base URL override")
	now := flags.String("now", "", "ISO-8601 instant to measure the window from")
	asJSON := flags.Bool("json", false, "emit the row as JSON")
	if err := flags.Parse(argv); err != nil {
		return 2
	}
	if *subject == "" {
		fmt.Fprintln(errOut, "usage: opened-recently --subject <name> [--minutes 60] "+
			"[--endpoint URL] [--now ISO] [--json]")
		return 2
	}
	return pkg.RunOpenedRecently(pkg.OpenedRecentlyConfig{
		Subject:  *subject,
		Minutes:  *minutes,
		Endpoint: spawnLedgerEndpoint(*endpoint),
		Now:      *now,
		AsJSON:   *asJSON,
	}, out, errOut)
}
