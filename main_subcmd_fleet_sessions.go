// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"math"
	"os"

	"github.com/bborbe/claude-supervisor/pkg/fleetroster"
	"github.com/bborbe/claude-supervisor/pkg/fleetsessions"
)

// `claude-wrapper fleet-sessions` — the fleet roster: every Claude Code session on
// the machine, newest first, with the task each is working on. Registered through
// the shared dispatcher in `main_subcommands.go`.

// init registers the helper with the subcommand dispatcher.
func init() {
	registerSubcommand("fleet-sessions", func(argv []string) int {
		return runFleetSessions(argv, os.Stdout, os.Stderr)
	})
}

// runFleetSessions is `fleet-sessions [ignored flags]`, plus the two helper modes the
// Python scripts that loaded `scripts/fleet-sessions.py` by path reach instead:
// `--stamps-json` (`_walk_task_stamps()`) and `--human-age <seconds>` (`human_age()`).
//
// ⚠️ `--all`, `--minutes N` and `--vault NAME` are accepted and ignored. Before
// 2026-09-19 the script scoped to the current directory's project unless `--all`
// widened it; the operator rejected that default outright — a fleet sweep must
// always cover every live session on the machine, regardless of which vault
// created it. The flags are tolerated rather than rejected so callers that still
// pass them keep working, and the parity fixture pins that they change nothing.
func runFleetSessions(argv []string, out, errOut io.Writer) int {
	flags := flag.NewFlagSet("fleet-sessions", flag.ContinueOnError)
	flags.SetOutput(errOut)
	_ = flags.Bool("all", false, "retired: accepted and ignored, the roster is always every project")
	_ = flags.Int("minutes", 0, "retired: accepted and ignored, the roster has no time filter")
	_ = flags.String("vault", "", "retired: accepted and ignored, the roster has no vault scope")
	stampsJSON := flags.Bool("stamps-json", false,
		"emit every stamped page's session id and path as a JSON array — the Python `_walk_task_stamps()` shape")
	humanAge := flags.Float64("human-age", math.NaN(),
		"print the roster's human age for this many seconds and exit — the Python `human_age()` shape")
	if err := flags.Parse(argv); err != nil {
		return 1
	}
	if *stampsJSON {
		return emitFleetSessionStamps(out, errOut)
	}
	if !math.IsNaN(*humanAge) {
		fmt.Fprintln(out, fleetsessions.HumanAge(*humanAge))
		return 0
	}
	return fleetroster.Run(context.Background(), out, fleetroster.Config{ErrOut: errOut})
}

// emitFleetSessionStamps writes `fleet-sessions --stamps-json`: one object per stamped page,
// in walk order, preserving two pages claiming one session id.
func emitFleetSessionStamps(out, errOut io.Writer) int {
	stamps := fleetsessions.TaskStamps(context.Background(), fleetsessions.Config{})
	if stamps == nil {
		stamps = []fleetsessions.TaskStamp{}
	}
	if err := json.NewEncoder(out).Encode(stamps); err != nil {
		fmt.Fprintf(errOut, "fleet-sessions: %v\n", err)
		return 1
	}
	return 0
}
