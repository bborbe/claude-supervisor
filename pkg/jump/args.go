// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package jump

import (
	"strconv"
	"strings"
)

const progName = "jump.py"

const usageLine = "usage: jump.py [-h] [--list] [--dry-run] [--cooldown MIN] [--reset] [target]\n"

const helpText = usageLine + `
Jump to a Claude Code session's WezTerm tab.

positional arguments:
  target          a number (tab if tab N exists, else pane N), tab:<N>,
                  pane:<N>, a tab-title substring, or a sessionId prefix

options:
  -h, --help      show this help message and exit
  --list          print the attention queue, activate nothing
  --dry-run       print the resolved target, activate nothing
  --cooldown MIN  minutes a skipped session stays out of the bare-jump
                  rotation (default 15)
  --reset         clear the rotation state, so every blocked session is
                  offered again
`

// Args are the parsed command-line arguments.
type Args struct {
	Target      string
	HasTarget   bool
	List        bool
	DryRun      bool
	Cooldown    float64
	Reset       bool
	PaneJoin    string
	HasPaneJoin bool
}

// parseArgs parses argv the way the Python's argparse does: the same flags, the
// same defaults, `--flag=value` as well as `--flag value`, and argparse's own
// error wording (so the exit-2 stderr text matches).
func parseArgs(args []string) (Args, string, bool) {
	parsed := Args{Cooldown: CooldownDefaultMin}
	positional := make([]string, 0, 1)
	for i := 0; i < len(args); i++ {
		arg := args[i]
		switch {
		case arg == "-h" || arg == "--help":
			return parsed, "", true
		case arg == "--list":
			parsed.List = true
		case arg == "--dry-run":
			parsed.DryRun = true
		case arg == "--reset":
			parsed.Reset = true
		case arg == "--cooldown":
			if i+1 >= len(args) {
				return parsed, "argument --cooldown: expected one argument", false
			}
			i++
			value, err := strconv.ParseFloat(args[i], 64)
			if err != nil {
				return parsed, "argument --cooldown: invalid float value: '" + args[i] + "'", false
			}
			parsed.Cooldown = value
		case strings.HasPrefix(arg, "--cooldown="):
			value, err := strconv.ParseFloat(strings.TrimPrefix(arg, "--cooldown="), 64)
			if err != nil {
				return parsed, "argument --cooldown: invalid float value: '" + strings.TrimPrefix(arg, "--cooldown=") + "'", false
			}
			parsed.Cooldown = value
		case arg == "--pane-join":
			if i+1 >= len(args) {
				return parsed, "argument --pane-join: expected one argument", false
			}
			i++
			parsed.PaneJoin = args[i]
			parsed.HasPaneJoin = true
		case strings.HasPrefix(arg, "--pane-join="):
			parsed.PaneJoin = strings.TrimPrefix(arg, "--pane-join=")
			parsed.HasPaneJoin = true
		case strings.HasPrefix(arg, "-") && arg != "-":
			return parsed, "unrecognized arguments: " + arg, false
		default:
			positional = append(positional, arg)
		}
	}
	if len(positional) > 1 {
		return parsed, "unrecognized arguments: " + strings.Join(positional[1:], " "), false
	}
	if len(positional) == 1 {
		parsed.Target = positional[0]
		parsed.HasTarget = true
	}
	return parsed, "", false
}
