// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package main

import (
	"flag"
	"time"

	"github.com/bborbe/claude-supervisor/pkg"
)

// mainFlags holds every flag main parses, so the flag block stays out of the
// daemon wiring and main stays within the length limit.
type mainFlags struct {
	listen                  *string
	claudeBin               *string
	mcpStdio                *bool
	mcpLog                  *string
	wrapperURL              *string
	sessionID               *string
	mcpTurnTimeout          *time.Duration
	mcpHold                 *time.Duration
	permissionTimeout       *time.Duration
	permissionLog           *string
	attentionURL            *string
	heartbeatInterval       *time.Duration
	flagged                 flaggedTickFlags
	open                    openFlags
	fleetPusher             fleetPusherFlags
	sweepGate               sweepGateFlags
	sessionCensus           sessionCensusFlags
	sessionCensusDaily      sessionCensusDailyFlags
	stateDir                *string
	keepalive               *bool
	drainBound              *time.Duration
	closeOnTerminalTaskDirs *string
	showVersion             *bool
}

// registerMainFlags declares every flag main parses. main calls flag.Parse
// after this returns.
func registerMainFlags() mainFlags {
	return mainFlags{
		listen:     flag.String("listen", "localhost:18090", "HTTP listen address"),
		claudeBin:  flag.String("claude-bin", "claude", "path to the claude binary"),
		mcpStdio:   flag.Bool("mcp-stdio", false, "serve the permission MCP tool on stdio instead of HTTP"),
		mcpLog:     flag.String("mcp-log", "", "path to append raw permission requests to"),
		wrapperURL: flag.String("wrapper-url", "", "base URL of the wrapper this tool reports to"),
		sessionID:  flag.String("session-id", "", "session id this tool answers for"),
		mcpTurnTimeout: flag.Duration("mcp-turn-timeout", 120*time.Second,
			"how long an MCP send_message waits for the child's turn to close"),
		mcpHold: flag.Duration("mcp-hold", 90*time.Second,
			"how long the child-facing permission tool waits for an answer before returning its default"),
		permissionTimeout: flag.Duration("permission-timeout", pkg.DefaultPermissionTimeout,
			"how long an unanswered headless park waits before it is denied; 0 disables the timeout"),
		permissionLog: flag.String("permission-log", "",
			"path to append permissions.jsonl to; defaults to $SUPERVISOR_PERMISSION_LOG or ~/.local/state/claude-supervisor/permissions.jsonl"),
		attentionURL: flag.String("attention-url", "http://localhost:18080",
			"base URL of attention-controller, which serves the spawn ledger and the session-heartbeat store"),
		heartbeatInterval: flag.Duration("heartbeat-interval", pkg.DefaultHeartbeatInterval,
			"how often to stamp a heartbeat for every live session"),
		flagged:            registerFlaggedTickFlags(),
		open:               registerOpenFlags(),
		fleetPusher:        registerFleetPusherFlags(),
		sweepGate:          registerSweepGateFlags(),
		sessionCensus:      registerSessionCensusFlags(),
		sessionCensusDaily: registerSessionCensusDailyFlags(),
		stateDir: flag.String("state-dir", "",
			"directory holding session state; defaults to ~/.claude/state/claude-wrapper/sessions"),
		keepalive: flag.Bool("keepalive", false, "run the keepalive tick; only :18090 sets this"),
		drainBound: flag.Duration("drain-bound", 4*time.Second,
			"overall budget a SIGTERM waits for children to reach a turn boundary before recording each as interrupted; must stay under launchd's ExitTimeOut (5 s) or launchd SIGKILLs the drain before it can report"),
		closeOnTerminalTaskDirs: flag.String("close-on-terminal-task-dirs", "", closeOnTerminalTaskDirsUsage),
		showVersion:             flag.Bool("version", false, "print the release version and exit"),
	}
}
