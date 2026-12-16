// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package main

import (
	"github.com/bborbe/claude-supervisor/pkg/menufooter"
)

// `claude-wrapper manager-menu-footer` — detect a Claude Code menu footer on manager panes.

func init() {
	registerSubcommand("manager-menu-footer", func(argv []string) int {
		return menufooter.Main(argv, menufooter.DefaultMainDeps())
	})
}
