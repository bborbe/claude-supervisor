// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package main

import (
	"github.com/bborbe/claude-supervisor/pkg/statehome"
)

// serviceStateDir is this service's own state root for name — outside `~/.claude/state`,
// which belongs to the claude-wrapper daemon — honouring `XDG_STATE_HOME` exactly as the
// Python scripts do, so the daemon and the scripts never read different trees.
func serviceStateDir(name string) string {
	return statehome.ServiceStateDir(name)
}
