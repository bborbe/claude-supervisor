// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package fleetboard

import (
	"context"
	"fmt"
	"strconv"
	"strings"

	"github.com/bborbe/errors"
)

// ParseArgs parses the command line the way the Python argparse does.
//
// Hand-parsed rather than with the stdlib `flag` package: the repo's CLI rule
// (go-cli/cobra-not-stdlib-flag) forbids `flag` because its process-global
// FlagSet is polluted by any transitive dependency's `init()`. The other commands
// in this repo parse os.Args the same way and the repo carries no cobra dependency.
//
// The mode precedence is the Python's, not the argument order: --manager-count
// beats --mismatches beats --json beats the default board.
func ParseArgs(args []string) (Options, error) {
	opts := Options{Mode: ModeBoard, StuckMin: 20}
	var (
		jsonOut      bool
		mismatches   bool
		managerCount bool
	)
	for i := 0; i < len(args); i++ {
		arg := args[i]
		switch {
		case arg == "--json":
			jsonOut = true
		case arg == "--mismatches":
			mismatches = true
		case arg == "--manager-count":
			managerCount = true
		case arg == "--stuck-min" || strings.HasPrefix(arg, "--stuck-min="):
			value := ""
			if arg == "--stuck-min" {
				if i+1 >= len(args) {
					return opts, errors.New(context.Background(), "--stuck-min needs a value")
				}
				i++
				value = args[i]
			} else {
				value = strings.TrimPrefix(arg, "--stuck-min=")
			}
			n, err := strconv.Atoi(value)
			if err != nil {
				return opts, errors.Wrapf(context.Background(), err, "invalid --stuck-min %q", value)
			}
			opts.StuckMin = n
		default:
			return opts, errors.New(context.Background(), fmt.Sprintf("unknown argument %q", arg))
		}
	}
	switch {
	case managerCount:
		opts.Mode = ModeManagerCount
	case mismatches:
		opts.Mode = ModeMismatches
	case jsonOut:
		opts.Mode = ModeJSON
	}
	return opts, nil
}

// Usage is the one-line help the command prints on a bad argument.
func Usage() string {
	return "usage: fleet-board [--stuck-min N] [--json] [--mismatches] [--manager-count]"
}
