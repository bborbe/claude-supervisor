// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package main

import (
	"os"

	"github.com/bborbe/claude-supervisor/pkg/answerpath"
)

// init registers the `claude-wrapper answer-path-check` subcommand — the
// answer-path gate for a headless spawn, ported from
// `scripts/answer-path-check.py` with the same arguments, stdout and exit codes.
// The Go callers can run the port in-process; the Python script remains for
// non-Go callers until a follow-up re-points them.
func init() {
	registerSubcommand("answer-path-check", func(argv []string) int {
		return answerpath.Main(os.Stdout, argv)
	})
}
