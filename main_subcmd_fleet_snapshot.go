// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package main

import (
	"flag"
	"fmt"
	"io"
	"os"
	"time"

	"github.com/bborbe/claude-supervisor/pkg/fleetsnapshot"
)

// `claude-wrapper fleet-snapshot` — stamp a fleet round's `.digest` marker from the
// round's roster payload. Registered through the shared dispatcher in
// `main_subcommands.go`.

// init registers the helper with the subcommand dispatcher.
func init() {
	registerSubcommand("fleet-snapshot", func(argv []string) int {
		return runFleetSnapshot(argv, os.Stdin, os.Stdout, os.Stderr)
	})
}

// runFleetSnapshot is `fleet-snapshot [--path P] [--digest-path D]`, reading the round's
// roster payload on stdin.
//
// ⚠️ `--path` is accepted and ignored: the snapshot itself is written by the wrapper's
// sweep tick, and this command stamps only the digest marker. Accepting the flag keeps
// the Python's CLI intact for a caller that still passes it.
func runFleetSnapshot(argv []string, stdin io.Reader, out, errOut io.Writer) int {
	flags := flag.NewFlagSet("fleet-snapshot", flag.ContinueOnError)
	flags.SetOutput(errOut)
	_ = flags.String("path", "", "snapshot path (accepted and ignored; the wrapper writes it)")
	digestPath := flags.String("digest-path", os.Getenv("FLEET_SNAPSHOT_DIGEST_PATH"),
		"this round's .digest; its complete first line is written there at stamp time")
	if err := flags.Parse(argv); err != nil {
		return 1
	}

	code, count, sweptAt, refusal, err := fleetsnapshot.Run(stdin, *digestPath, time.Now())
	if err != nil {
		fmt.Fprintln(errOut, err.Error())
		return 1
	}
	if refusal != "" {
		fmt.Fprintln(errOut, refusal)
		return code
	}
	fmt.Fprintln(out, "snapshot written:", sweptAt, "-", count, "sessions")
	return 0
}
