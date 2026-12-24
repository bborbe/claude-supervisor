// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package main

import (
	"context"
	"errors"
	"flag"
	"os"

	libtime "github.com/bborbe/time"

	"github.com/bborbe/claude-supervisor/pkg/selfexit"
)

// `claude-wrapper self-exit [--dry-run] [--session <id>]` ends the calling session
// when its work is finished. The Go port of vault-cli's `session-self-exit.py`: same
// arguments, `SELF-EXIT: exit|stay — …` line and exit codes (0 taken, 10 refused,
// 2 usage). The decision lives in `pkg/selfexit`.

// init registers the helper with the subcommand dispatcher.
func init() {
	registerSubcommand("self-exit", runSelfExit)
}

func runSelfExit(argv []string) int {
	flags := flag.NewFlagSet("self-exit", flag.ContinueOnError)
	flags.SetOutput(os.Stderr)
	session := flags.String("session", "", "session id (default $CLAUDE_CODE_SESSION_ID)")
	dryRun := flags.Bool("dry-run", false, "print the decision without ending the session")
	if err := flags.Parse(argv); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return selfexit.ExitTaken
		}
		return selfexit.ExitUsage
	}
	if flags.NArg() > 0 {
		flags.Usage()
		return selfexit.ExitUsage
	}
	return selfexit.Run(context.Background(), selfexit.NewDeps(libtime.NewCurrentDateTime()), *session, *dryRun)
}
