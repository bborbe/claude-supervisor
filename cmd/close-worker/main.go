// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

// Command close-worker is the Go close path — `close-worker.py`'s replacement.
//
// ⚠️ It refuses today. The anchor and liveness readers are not built, and
// RunClose refuses `not-wired` rather than running with those guards disabled.
// That is deliberate: a close that looks guarded and is not is the worst failure
// this path can have. The binary exists so the wiring can be checked from outside
// the daemon, the same reason `cmd/session-holds` exists.
package main

import (
	"context"
	"os"

	"github.com/bborbe/claude-supervisor/pkg/closeworker"
	"github.com/bborbe/claude-supervisor/pkg/managerfleet"
)

func main() {
	deps := managerfleet.CloseDeps{
		// Empty values fall back to the defaults the Python used: the registry at
		// ~/.claude/sessions, and the projects root for transcript reads.
		RegistryDir:   os.Getenv("SUPERVISOR_SESSIONS_DIR"),
		HoldStore:     os.Getenv("SUPERVISOR_SESSION_HOLDS"),
		ProjectsDir:   os.Getenv("PROJECTS_DIR"),
		SelfSessionID: os.Getenv("CLAUDE_CODE_SESSION_ID"),
		// Anchor and Lister are NOT wired yet, so RunClose refuses `not-wired`.
		// Wiring them is the next unit; until then this command cannot close.
	}
	os.Exit(closeworker.Run(context.Background(), os.Args[1:], os.Stdout, os.Stderr, deps))
}
