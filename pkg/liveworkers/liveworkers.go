// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

// Package liveworkers reads the headless-worker heartbeat store — the read half of
// `server/heartbeat.mjs`.
//
// Ported from `scripts/live-workers.py`.
//
// A headless worker is an in-process SDK `query()` owned by the supervisor server
// that spawned it: no process of its own, no registry entry (it holds no socket),
// no argv to match. So every probe a THIRD PARTY can run finds nothing, and a
// manager that did not spawn a worker read the same decisive "not live" for one
// genuinely mid-turn and for one that finished an hour ago. That is the defect: the
// guard acts on "not live" by ALLOWING a resume, so two writers land on one
// conversation.
//
// The owning server re-stamps a small file per live worker while the turn runs, and
// this package reads it.
//
// ⚠️ The verdict is the stamp's AGE against the TTL, never the file's existence. A
// server killed with `kill -9` never clears its stamps, so a file that exists but
// has stopped being refreshed is a DEAD worker — reading existence reports exactly
// the wrong answer for the case this store exists to catch.
//
// ⚠️ UNKNOWN is a third answer, not a flavour of STALE. An unreadable store means
// the probe could not run, and a caller that folds that into "not live" turns an
// I/O error into permission to start a second writer.
package liveworkers

import (
	"encoding/json"
	"os"
	"path/filepath"
	"sort"
	"time"
)

// TTLSeconds is the default staleness bound, mirroring HEARTBEAT_TTL_MS in
// server/heartbeat.mjs. Two copies of one number is a real cost, paid knowingly:
// this reader must run without a Node toolchain (launchd, the sweep gate), so it
// cannot import the constant.
const TTLSeconds = 60

// ReachabilityFile is the mirror's reachability marker, refreshed on every poll
// that successfully read the cluster.
//
// It lives in the store beside the stamps so it cannot drift from them, and it is
// named with a leading underscore so it can never collide with a session id.
//
// ⚠️ The mirror stops refreshing a cluster worker's stamp when the cluster cannot
// be read, so that stamp goes stale — and a stale stamp and a dead worker are
// indistinguishable in the store. Without this marker the reader would report STALE
// for a worker that is alive behind a network fault, which is the answer that
// permits a second writer onto it.
const ReachabilityFile = "_cluster-reachability.json"

// State is a stamp's verdict.
type State string

const (
	// StateLive is a fresh stamp.
	StateLive State = "live"
	// StateUnknown is a STALE stamp whose record says `source: cluster` while the
	// mirror's reachability marker is also stale: the cluster could not be read, so
	// this stamp's staleness proves nothing about the worker.
	StateUnknown State = "unknown"
)

// Worker is one stamp the store can speak for.
type Worker struct {
	// SessionID is the stamp's filename without `.json`.
	SessionID string
	// AgeSeconds is how long ago the stamp was written, to one decimal place as the
	// Python rounded it.
	AgeSeconds float64
	// PID is the stamp record's pid, whatever JSON value it carried (nil when
	// absent).
	PID any
	// Mode names the channel that answered, when the stamp carries it.
	Mode any
	// State is the verdict: live or unknown.
	State State
}

// HeartbeatDir is the store's path, resolved the same way `config.mjs` resolves it.
//
// SUPERVISOR_HEARTBEAT_DIR wins, then XDG_STATE_HOME, then `~/.local/state` — the
// same precedence the server uses. A reader that resolved a different path than the
// writer would report a healthy fleet as empty, and the empty answer is the
// dangerous direction.
func HeartbeatDir() string {
	if override := os.Getenv("SUPERVISOR_HEARTBEAT_DIR"); override != "" {
		return override
	}
	state := os.Getenv("XDG_STATE_HOME")
	if state == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			home = "~"
		}
		state = filepath.Join(home, ".local", "state")
	}
	return filepath.Join(state, "claude-supervisor", "live")
}

// ClusterReachable reports whether the mirror refreshed the cluster marker inside
// the TTL.
//
// A missing marker is false: no mirror has ever run, so no cluster stamp in the
// store can be trusted as fresh. That errs toward UNKNOWN for cluster stamps, which
// is the safe direction — UNKNOWN never authorises a resume.
func ClusterReachable(dir string, ttl time.Duration, now time.Time) bool {
	info, err := os.Stat(filepath.Join(dir, ReachabilityFile))
	if err != nil {
		return false
	}
	return now.Sub(info.ModTime()) < ttl
}

// ReadLive returns every stamp the store can speak for, and whether the store could
// be read at all.
//
// A false second return and an empty slice are different answers and must stay so:
// an empty slice is "read it, nothing to report"; false is "could not read it".
// Collapsing them is how a permissions error becomes a confident all-clear.
//
// A stale stamp that is not cluster-sourced, or a stale cluster stamp while the
// mirror is demonstrably reachable (so the worker really did stop refreshing), is
// dropped — that is the ordinary death case.
func ReadLive(dir string, ttl time.Duration, now time.Time) ([]Worker, bool) {
	names, err := os.ReadDir(dir)
	if err != nil {
		if os.IsNotExist(err) {
			// An absent store is "read it, nothing to report" — the same answer as an
			// empty one, because a directory that was never created cannot be hiding a
			// live worker.
			return []Worker{}, true
		}
		return nil, false
	}

	reachable := ClusterReachable(dir, ttl, now)

	live := make([]Worker, 0, len(names))
	for _, entry := range names {
		name := entry.Name()
		if filepath.Ext(name) != ".json" || name == ReachabilityFile {
			continue
		}
		path := filepath.Join(dir, name)
		info, err := os.Stat(path)
		if err != nil {
			continue // swept between the readdir and the stat — already gone
		}
		age := now.Sub(info.ModTime())
		sessionID := name[:len(name)-len(".json")]
		meta := readStamp(path)
		if age >= ttl {
			if asString(meta["source"]) == "cluster" && !reachable {
				live = append(live, Worker{
					SessionID:  sessionID,
					AgeSeconds: round1(age),
					PID:        meta["pid"],
					Mode:       meta["mode"],
					State:      StateUnknown,
				})
			}
			continue
		}
		live = append(live, Worker{
			SessionID:  sessionID,
			AgeSeconds: round1(age),
			PID:        meta["pid"],
			Mode:       meta["mode"],
			State:      StateLive,
		})
	}
	sort.Slice(live, func(i, j int) bool { return live[i].SessionID < live[j].SessionID })
	return live, true
}

// readStamp decodes one stamp file, returning an empty map when it is unreadable.
//
// Unreadable as JSON is not fatal: for a FRESH stamp the AGE is what the verdict
// rests on, so the worker is live and only the descriptive fields are lost —
// reporting it dead because its metadata is malformed would invert the failure into
// the dangerous one.
func readStamp(path string) map[string]any {
	data, err := os.ReadFile(path)
	if err != nil {
		return map[string]any{}
	}
	var meta map[string]any
	if err := json.Unmarshal(data, &meta); err != nil {
		return map[string]any{}
	}
	if meta == nil {
		return map[string]any{}
	}
	return meta
}

// asString returns v as a string, or "" when it is not one.
func asString(value any) string {
	if s, ok := value.(string); ok {
		return s
	}
	return ""
}

// round1 rounds a duration to seconds with one decimal place, as the Python's
// `round(age, 1)` did.
func round1(age time.Duration) float64 {
	seconds := age.Seconds()
	return float64(int(seconds*10+0.5)) / 10
}
