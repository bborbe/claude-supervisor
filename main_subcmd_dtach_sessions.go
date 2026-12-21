// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"

	"github.com/bborbe/claude-supervisor/pkg"
)

// `claude-wrapper dtach-sessions` — one `ps` snapshot, resolved into the dtach join
// maps `jump.py` and `who-needs-me.py` read. The Go port of the former
// `scripts/dtach_sessions.py` module: the parsing and the join live in `pkg/dtach.go`,
// and the callers do plain map lookups on the printed JSON instead of loading a
// Python module. Registered through the shared dispatcher in `main_subcommands.go`.

// init registers the helper with the subcommand dispatcher.
func init() {
	registerSubcommand("dtach-sessions", runDtachSessions)
}

// runDtachSessions prints the dtach join maps as one JSON object on stdout.
// Exit 0 on a successful `ps` read, 1 when the read failed (never an empty answer).
func runDtachSessions(_ []string) int {
	snapshot, err := pkg.ReadDtachSnapshot(context.Background())
	if err != nil {
		fmt.Fprintln(os.Stderr, "dtach-sessions: "+err.Error())
		return 1
	}
	body, err := json.Marshal(snapshot.SessionMaps())
	if err != nil {
		fmt.Fprintln(os.Stderr, "dtach-sessions: "+err.Error())
		return 1
	}
	fmt.Println(string(body))
	return 0
}
