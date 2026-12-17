// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package notifygate

import (
	"context"
	"strings"

	"github.com/bborbe/errors"
)

// ProgName is the name argparse rendered in its usage block.
//
// Pinned rather than taken from `os.Args[0]`: the Python's `prog` was the script's own filename,
// so a caller that greps the refusal reads `notify-gate.py` either way. Taking the Go binary's
// argv[0] would render `claude-wrapper` and change the text a caller matches on.
const ProgName = "notify-gate.py"

// UsageLine is argparse's one-line usage for this parser.
const UsageLine = "usage: " + ProgName + " [-h] --layer LAYER\n"

// ParseArgs reads the one argument this command takes.
//
// `--layer` is REQUIRED, and its value namespaces the cadence ledger — the layers see different
// slices of the world, so a shared ledger would have one prune the other's gates and re-notify
// them forever. A missing or unknown argument is refused with argparse's own text and exit 2,
// because the commands surface this message verbatim.
//
// `--layer=""` is ACCEPTED, deliberately: argparse treats an empty string as a supplied value,
// and the Python did too. Refusing it here would be a behaviour change in a pure port.
func ParseArgs(ctx context.Context, argv []string) (string, error) {
	layer := ""
	haveLayer := false
	for index := 0; index < len(argv); index++ {
		arg := argv[index]
		switch {
		case arg == "--layer":
			if index+1 >= len(argv) {
				return "", errors.Errorf(ctx, "%s%s: error: argument --layer: expected one argument\n", UsageLine, ProgName)
			}
			layer = argv[index+1]
			haveLayer = true
			index++
		case strings.HasPrefix(arg, "--layer="):
			layer = strings.TrimPrefix(arg, "--layer=")
			haveLayer = true
		default:
			return "", errors.Errorf(ctx, "%s%s: error: unrecognized arguments: %s\n", UsageLine, ProgName, arg)
		}
	}
	if !haveLayer {
		return "", errors.Errorf(ctx, "%s%s: error: the following arguments are required: --layer\n", UsageLine, ProgName)
	}
	return layer, nil
}
