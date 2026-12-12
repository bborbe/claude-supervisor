// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

// Package fleetkeeper is the in-process port of `fleet-keeper`: the
// fleet tier's keeper, which REPORTS a lapsed fleet round to the operator and acts
// only on their answer.
//
// ⚠️ **Report-only, by operator decision (2026-11-01, card efc771fb)**, with the
// two answer-gated exceptions the Python carries (`resume it` on the dead card,
// 2026-11-06; `restart fresh` on the lapse card, 2026-11-10). Nothing here starts,
// kills or resumes anything without the operator's answer to the card that offered
// it. See the Python module docstring for the full ruling; this port keeps its
// verdict words, exit codes, `keeper.log` line format, card dedup keys and options.
//
// What is still a subprocess, behind an interface: the card post/poll
// (`attention-ask.py`), the session-liveness check (`session-liveness.py`) and the
// answer-gated restart (`claude-wrapper --restart-session`, or the daemon's own
// in-process client when the caller injects one).
package fleetkeeper

import (
	"os"
	"path/filepath"
	"strings"
	"time"
)

// Subject and Branch name the fleet manager's loop and its registration.
const (
	Subject = "Fleet Manager"
	Branch  = "fleet"
)

const (
	// ProducerID is the keeper's identity on the attention board. A stable string,
	// because a launchd job has no Claude session to borrow one from.
	ProducerID = "fleet-keeper"
	// ProbeTimeout bounds every probe: a hung probe must not wedge the tick.
	ProbeTimeout = 30 * time.Second
	// ReportAfter is how long `stale` must hold before it is a lapse rather than a
	// slow round: above the longest healthy round measured on 2026-11-01.
	ReportAfter = 40 * 60
	// ResumeOption is the one answer that may resume a DEAD manager.
	ResumeOption = "resume it"
	// FreshOption is the lapse card's answer-gated recovery.
	FreshOption = "restart fresh"
	// FreshPrompt is the opening turn a fresh manager works.
	FreshPrompt = "/supervisor:fleet-loop"
	// ResumeSettle is how long the dead session's transcript must have been silent.
	ResumeSettle = 300
	// ResumeDeferMax bounds how long an answered `resume it` may wait.
	ResumeDeferMax = 1800
	// RestartTimeout bounds either restart call.
	RestartTimeout = 400 * time.Second
)

// managerStates are the words `manager-liveness --state` may print. A word
// missing here reads as an unreadable probe.
var managerStates = []string{
	"OK", "WORKING", "LAPSED", "IDLE", "STALE", "STOPPED", "SLEEPING", "UNARMED", "INVALID",
}

// Config names every directory the keeper reads or writes. Every field has the
// Python module's environment override.
type Config struct {
	// StateDir holds heartbeat, keeper.log, lapse.json and episodes.json.
	StateDir string
	// RegisterDir holds one record per fleet session.
	RegisterDir string
	// SessionsDir is the Claude session registry.
	SessionsDir string
	// ProjectsDir holds the transcripts.
	ProjectsDir string
	// ScriptsDir holds attention-ask.py and session-liveness.py.
	ScriptsDir string
	// Python runs those scripts.
	Python string
	// WrapperBin is the claude-wrapper binary the restart executes.
	WrapperBin string
}

func (c Config) heartbeat() string { return filepath.Join(c.StateDir, "heartbeat") }
func (c Config) keeperLog() string { return filepath.Join(c.StateDir, "keeper.log") }
func (c Config) lapse() string     { return filepath.Join(c.StateDir, "lapse.json") }
func (c Config) episodes() string  { return filepath.Join(c.StateDir, "episodes.json") }

// defaultFleetKeeperDir is this service's own state root — outside `~/.claude/state`,
// which belongs to the claude-wrapper daemon — and honours `XDG_STATE_HOME` exactly as
// `scripts/fleet-keeper.py` does, so the daemon and the script never split the store.
func defaultFleetKeeperDir(lookup func(string) (string, bool)) string {
	if base, ok := lookup("XDG_STATE_HOME"); ok && base != "" {
		return filepath.Join(base, "claude-supervisor", "fleet-keeper")
	}
	return expandUser("~/.local/state/claude-supervisor/fleet-keeper")
}

// ConfigFromEnv reads the Python module's environment overrides. Like Python's
// `os.environ.get(X) or default`, an empty value falls through to the default.
func ConfigFromEnv(lookup func(string) (string, bool)) Config {
	pick := func(names []string, fallback string) string {
		for _, name := range names {
			if value, ok := lookup(name); ok && value != "" {
				return expandUser(value)
			}
		}
		return expandUser(fallback)
	}
	return Config{
		StateDir: pick([]string{"SUPERVISOR_FLEET_KEEPER_DIR"},
			defaultFleetKeeperDir(lookup)),
		RegisterDir: pick([]string{"SUPERVISOR_WORKER_MANAGER_DIR", "WORKER_MANAGER_STATE_DIR"}, "~/.claude/state/worker-manager"),
		SessionsDir: pick([]string{"SUPERVISOR_SESSIONS_DIR"}, "~/.claude/sessions"),
		ProjectsDir: pick([]string{"SUPERVISOR_PROJECTS_DIR"}, "~/.claude/projects"),
		ScriptsDir: pick(
			[]string{"FLEET_KEEPER_SCRIPTS_DIR", "MANAGER_LIVENESS_SCRIPTS_DIR"},
			"~/.claude/plugins/marketplaces/claude-supervisor/scripts",
		),
		Python:     pick([]string{"FLEET_KEEPER_PYTHON"}, "/opt/homebrew/bin/python3"),
		WrapperBin: pick([]string{"CLAUDE_WRAPPER_BIN"}, "~/.local/bin/claude-wrapper"),
	}
}

func expandUser(path string) string {
	if path != "~" && !strings.HasPrefix(path, "~/") {
		return path
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return path
	}
	return filepath.Join(home, strings.TrimPrefix(path, "~"))
}
