// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package main

import (
	"os"

	"github.com/bborbe/claude-supervisor/pkg/declaredwait"
)

// init registers the `claude-wrapper declared-wait` subcommand — the shared
// `⏰ Ends:` reader ported from `scripts/declared-wait.py`. The fleet board, the
// manager pre-dispatch gate and the sweep's `parked-on-watcher` class all read it;
// the arguments, stdout and exit codes are identical.
func init() {
	registerSubcommand("declared-wait", func(argv []string) int {
		return declaredwait.Run(argv, os.Stdout, os.Stderr)
	})
}
