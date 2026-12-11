// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

// Command close-worker is the Go close path — `close-worker.py`'s replacement.
//
// ⚠️ It still refuses on a real session: the guards run, but the CLOSE itself is
// not ported, so a session that passes every guard reaches the dry-run outcome
// and nothing is signalled. Do not wire it in as the close yet.
package main

import (
	"context"
	"os"

	libtime "github.com/bborbe/time"

	"github.com/bborbe/claude-supervisor/pkg"
	"github.com/bborbe/claude-supervisor/pkg/closeworker"
	"github.com/bborbe/claude-supervisor/pkg/managerfleet"
)

func main() {
	// The ledger and the heartbeat store are both served by attention-controller,
	// so one base URL serves both. SpawnLedgerEndpointBase honours
	// $ATTENTION_STORE_URL and falls back to the local default.
	storeBase := pkg.SpawnLedgerEndpointBase("")

	heartbeats := pkg.NewHeartbeatClient(storeBase, nil)
	ledger := pkg.NewLedgerClient(storeBase, nil, libtime.NewCurrentDateTime())

	// The verdicts are registry ∪ heartbeat — the same join `live_session_ids`
	// makes. The child table `main.go` also passes is NOT part of that join, so an
	// empty source here is faithful rather than a shortcut.
	verdicts := pkg.NewKeepaliveVerdicts(
		pkg.NewSessionRegistry(""),
		func(context.Context) ([]pkg.Session, error) { return nil, nil },
		heartbeats.Rows,
	)

	deps := managerfleet.CloseDeps{
		// Empty values fall back to the defaults the Python used: the registry at
		// ~/.claude/sessions, and the projects root for transcript reads.
		RegistryDir:   os.Getenv("SUPERVISOR_SESSIONS_DIR"),
		HoldStore:     os.Getenv("SUPERVISOR_SESSION_HOLDS"),
		ProjectsDir:   os.Getenv("PROJECTS_DIR"),
		SelfSessionID: os.Getenv("CLAUDE_CODE_SESSION_ID"),
		Anchor:        &managerfleet.VaultAnchor{Client: pkg.VaultAPIClientFromEnv("")},
		Lister:        pkg.NewLiveWorkerLister(ledger, verdicts),
	}
	os.Exit(closeworker.Run(context.Background(), os.Args[1:], os.Stdout, os.Stderr, deps))
}
