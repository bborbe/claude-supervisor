// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package main

import (
	"github.com/bborbe/claude-supervisor/pkg/flaggedblockers"
)

// `claude-wrapper flagged-blockers` — the fleet round's blocker card.

func init() {
	registerSubcommand("flagged-blockers", func(argv []string) int {
		return flaggedblockers.Main(argv, flaggedblockers.DefaultMainDeps())
	})
}
