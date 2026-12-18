// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

// Package livenessoracle is the Go home of the liveness-oracle script — the
// liveness verdict CLI (`--check`) and the live-session roster (`--list`,
// `--list --json`).
//
// The CLI contract is the Python's: exit 0 LIVE / 1 ABSENT / 2 UNKNOWN /
// 3 AMBIGUOUS / 4 MALFORMED for `--check` (and 2 for an argparse refusal), LIVE
// on stdout and every other verdict on stderr, and the `--list` roster with its
// counts line on stderr.
package livenessoracle
