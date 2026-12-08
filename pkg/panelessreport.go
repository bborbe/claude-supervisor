// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// PaneLessReport is the per-round pane-less counter, ported from
// `scripts/pane-less-report.py`.
//
// `docs/role-mode-matrix.md` Rule 2 makes `manager` → `interactive` with no
// exceptions, but a manager started headless (or resumed after its tab died) runs
// pane-less and says so in its own round output indefinitely. Nothing turned that
// self-report into an operator-visible condition. The round render step calls this
// once per round, passing the pane it already resolved.
//
// ⚠️ The pane is an argument, not a transcript field: a first cut parsed a `pane`
// key out of the round transcript, no real transcript carries one, and every round
// looked pane-less. The caller knows the pane, so it passes it, and an absent or
// empty pane is the only thing that counts as pane-less.
//
// ⚠️ The counter lives on disk, not in the process: the render invokes this as a
// fresh process each round, so an in-memory count would reset every round and
// never reach the threshold.
const (
	// PaneLessDefaultThreshold is the consecutive pane-less rounds before the
	// report fires.
	PaneLessDefaultThreshold = 3
)

// PaneLessStateDir is the default state directory, `~/.claude/state/pane-less`.
// An unresolvable home is the empty string, which the caller's flag default
// surfaces as a path under the current directory rather than a fabricated home.
func PaneLessStateDir() string {
	home, err := os.UserHomeDir()
	if err != nil {
		return filepath.Join(".claude", "state", "pane-less")
	}
	return filepath.Join(home, ".claude", "state", "pane-less")
}

// PaneLessRecord is the on-disk counter for one session.
type PaneLessRecord struct {
	Count       int    `json:"count"`
	LastRoundAt string `json:"last_round_at"`
}

// PaneLessReportConfig is one round's input.
type PaneLessReportConfig struct {
	// Session is the manager's session id; required.
	Session string
	// Pane is the pane the round resolved for this row; empty means pane-less.
	Pane string
	// StateDir is where the per-session counter lives.
	StateDir string
	// Threshold is the consecutive pane-less rounds before the report fires.
	Threshold int
	// Now is the round's instant, injectable so a fixture pins it.
	Now func() time.Time
}

// RunPaneLessReport counts this round and prints the operator-visible line when the
// threshold is reached. It returns the process exit code: 0 for every counted round,
// 2 when the session id is missing.
func RunPaneLessReport(cfg PaneLessReportConfig, out, errOut io.Writer) int {
	session := strings.TrimSpace(cfg.Session)
	if session == "" {
		fmt.Fprintln(errOut, "❌ pane-less-report: --session must name a session id")
		return 2
	}
	now := time.Now
	if cfg.Now != nil {
		now = cfg.Now
	}
	roundAt := now().Format("2006-01-02T15:04:05-07:00")

	if strings.TrimSpace(cfg.Pane) != "" {
		// A pane resets the run: the manager is reachable again.
		writePaneLessRecord(cfg.StateDir, session, PaneLessRecord{Count: 0, LastRoundAt: roundAt})
		return 0
	}

	count := readPaneLessCount(cfg.StateDir, session) + 1
	writePaneLessRecord(cfg.StateDir, session, PaneLessRecord{Count: count, LastRoundAt: roundAt})
	if count >= cfg.Threshold {
		fmt.Fprintf(out, "pane-less manager %s — remedy: /supervisor:restart %s\n", session, session)
	}
	return 0
}

// paneLessStatePath is `<state-dir>/<session>.json` — the session id is used raw, as
// the Python did.
func paneLessStatePath(stateDir, session string) string {
	return filepath.Join(stateDir, session+".json")
}

// readPaneLessCount returns the recorded count, or 0 for an unreadable or empty
// record — the same fold the Python's `read_count` makes.
func readPaneLessCount(stateDir, session string) int {
	body, err := os.ReadFile(paneLessStatePath(stateDir, session))
	if err != nil {
		return 0
	}
	var record PaneLessRecord
	if err := json.Unmarshal(body, &record); err != nil {
		return 0
	}
	if record.Count <= 0 {
		return 0
	}
	return record.Count
}

// writePaneLessRecord writes the counter through a temporary file and a rename, so a
// reader never sees a half-written record. A write failure is swallowed on purpose:
// the counter is observability, never a gate, and a failed write must not fail the
// round that called it.
func writePaneLessRecord(stateDir, session string, record PaneLessRecord) {
	if err := os.MkdirAll(stateDir, 0o750); err != nil {
		return
	}
	body, err := json.Marshal(record)
	if err != nil {
		return
	}
	target := paneLessStatePath(stateDir, session)
	tmp := target + ".tmp"
	if err := os.WriteFile(tmp, body, 0o600); err != nil {
		return
	}
	if err := os.Rename(tmp, target); err != nil {
		_ = os.Remove(tmp)
	}
}
