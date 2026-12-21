// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package main

import (
	"github.com/bborbe/claude-supervisor/pkg/goalcondition"
)

// `claude-wrapper goal-condition` — emit the `/goal` condition for a task row,
// with its Success Criteria inlined. Registered through the shared dispatcher in
// `main_subcommands.go`.

// init registers the helper with the subcommand dispatcher.
func init() {
	registerSubcommand("goal-condition", func(argv []string) int {
		return goalcondition.NewEmitter(subcommandContext()).Run(argv)
	})
}
