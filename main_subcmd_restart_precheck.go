// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package main

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	libtime "github.com/bborbe/time"

	"github.com/bborbe/claude-supervisor/pkg"
	"github.com/bborbe/claude-supervisor/pkg/managerfleet"
)

// `claude-wrapper restart-precheck` — the Go home of `scripts/restart-precheck.py`,
// the read-only half of `/supervisor:restart`: `restart-precheck <session-id>
// [--sessions-dir DIR]`. Same report, refusal tokens and exit codes as the script
// (0 classified, 1 refusal, 2 usage).
func init() {
	registerSubcommand("restart-precheck", runRestartPrecheck)
}

func runRestartPrecheck(argv []string) int {
	sessionID, sessionsDir, help, ok := parseRestartPrecheckArgs(argv)
	if help {
		fmt.Fprintln(os.Stdout, "usage: restart-precheck <session-id> [--sessions-dir DIR]")
		return 0
	}
	if !ok || sessionID == "" {
		fmt.Fprintln(os.Stderr, "❌ usage: restart-precheck <session-id>")
		return 2
	}
	storeBase := pkg.SpawnLedgerEndpointBase(strings.TrimSpace(os.Getenv("ATTENTION_STORE_URL")))
	opts := managerfleet.PrecheckOptions{
		SessionID:    sessionID,
		SessionsDir:  sessionsDir,
		ProjectsRoot: restartPrecheckProjectsRoot(),
		Now:          libtime.NewCurrentDateTime().Now().Time(),
		Get:          managerfleet.NewHTTPStoreGetter(storeBase, nil),
	}
	if opts.SessionsDir == "" {
		opts.SessionsDir = restartPrecheckSessionsDir()
	}
	return managerfleet.RunPrecheck(context.Background(), os.Stdout, opts)
}

// parseRestartPrecheckArgs reads `<session-id> [--sessions-dir DIR]` the way the
// script's argparse does: one positional session id, `--sessions-dir` with a
// value, `-h`/`--help` prints usage and exits 0, anything else is a usage error.
func parseRestartPrecheckArgs(argv []string) (sessionID, sessionsDir string, help, ok bool) {
	for i := 0; i < len(argv); i++ {
		arg := argv[i]
		switch {
		case arg == "-h" || arg == "--help":
			return "", "", true, true
		case arg == "--sessions-dir":
			if i+1 >= len(argv) {
				return "", "", false, false
			}
			i++
			sessionsDir = argv[i]
		case strings.HasPrefix(arg, "--sessions-dir="):
			sessionsDir = strings.TrimPrefix(arg, "--sessions-dir=")
		case strings.HasPrefix(arg, "-"):
			return "", "", false, false
		default:
			if sessionID != "" {
				return "", "", false, false
			}
			sessionID = strings.TrimSpace(arg)
		}
	}
	return sessionID, sessionsDir, false, true
}

// restartPrecheckSessionsDir is the script's `SESSIONS_DIR`: SUPERVISOR_SESSIONS_DIR,
// else `~/.claude/sessions`.
func restartPrecheckSessionsDir() string {
	if value := strings.TrimSpace(os.Getenv("SUPERVISOR_SESSIONS_DIR")); value != "" {
		return value
	}
	return expandHome("~/.claude/sessions")
}

// restartPrecheckProjectsRoot is the script's projects root: PROJECTS_DIR, else
// `<CLAUDE_CONFIG_DIR or ~/.claude>/projects`.
func restartPrecheckProjectsRoot() string {
	if value := strings.TrimSpace(os.Getenv("PROJECTS_DIR")); value != "" {
		return value
	}
	config := strings.TrimSpace(os.Getenv("CLAUDE_CONFIG_DIR"))
	if config == "" {
		config = expandHome("~/.claude")
	}
	return filepath.Join(config, "projects")
}
