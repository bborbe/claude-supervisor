// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/bborbe/claude-supervisor/pkg/sessionidentity"
)

// Worker sessions — the fleet-wide worker target's unit. A faithful port of
// `scripts/worker-sessions.py`.
//
// A worker session is one that is (a) present in the supervisor spawn ledger, so
// it is a session the supervisor opened rather than a manager or one of the
// operator's own, and (b) live.
//
// ⚠️ Both halves are load-bearing, and each fixes a different error direction.
// Without the registry a headless local worker is invisible: it writes a ledger
// record and holds a live pid but never stamps a heartbeat. Without the `state`
// requirement the store's ghost rows are counted — a placeholder it keeps serving
// after its session exited. A counter that fixes one direction only trades an
// under-count for an over-count.
//
// ⚠️ An unreadable store is UNKNOWN, never 0. Both endpoints are the same
// attention store, so one unreachable controller fails both reads. Folding an I/O
// error into "no workers" is how a broken instrument reads as an idle fleet.

const (
	// WorkerSessionsCountCacheFile is the last successful count, shared with the
	// server. It is a FILE because this process exits after printing, so an
	// in-memory cache could never outlive it.
	WorkerSessionsCountCacheFile = "last-worker-count.json"

	// WorkerSessionsCountCacheTTL is how long a cached count stays usable. A count
	// from minutes ago is not evidence about the fleet now; past the window the
	// refusal stands. It is never a fabricated 0.
	WorkerSessionsCountCacheTTL = 60 * time.Second
)

// WorkerSession is one live worker session.
type WorkerSession struct {
	SessionID string
	// Status is the store row's `source` — `mcp-timer` for a self-posting
	// session, `cluster` for a mirrored one. Descriptive only; nothing decides
	// on it.
	Status string
	Label  interface{}
}

// WorkerPopulations is the manager/worker split, by worker mode.
//
// ⚠️ `Total` is the cap's unit, so managers are NOT in it: the refusal prints this
// split beside a count that excludes them, and two irreconcilable numbers in one
// sentence is worse than no split at all.
type WorkerPopulations struct {
	Managers    int
	Interactive int
	Headless    int
	Cluster     int
	A2A         int
	Total       int
}

// WorkerSessionsConfig is one invocation's arguments.
type WorkerSessionsConfig struct {
	List        bool
	Count       bool
	Populations bool
	Endpoint    string
	// The three below are ACCEPTED AND IGNORED, kept because callers still pass
	// them. Removing them breaks those callers; accepting them in silence would
	// let a reader believe a path or a window is in force when neither is.
	LedgerDir    string
	Dir          string
	HeartbeatDir string
}

// WorkerSessionsLive returns `{session_id: source}` for every live session, or nil
// when the heartbeat endpoint failed.
//
// The union of two channels: the session-heartbeat endpoint (a row with `live`
// true AND a non-empty `state`), and the identity registry's pid check — the only
// channel that answers for a headless local worker.
func WorkerSessionsLive(endpoint string, onFailure func(string)) map[string]string {
	// ⚠️ The default belongs here, exactly as it does on the ledger read: the Python
	// passed its (possibly None) endpoint to `session-liveness.read_endpoint`, which
	// resolved the same base URL. Handing the raw value to the client instead makes
	// the no-env path build a URL from "" and exit 2 on every default invocation —
	// a behaviour change the port did not intend.
	rows, err := NewHeartbeatClient(SpawnLedgerEndpointBase(endpoint), nil).Rows(context.Background())
	if err != nil {
		if onFailure != nil {
			onFailure(err.Error())
		}
		return nil
	}
	// ⚠️ A JSON `null` body decodes into a nil slice with no error, so it must be
	// refused here: the deleted Python rejected every non-list body as
	// `unparseable body` and answered UNKNOWN, and the whole port rests on an
	// unreadable store being UNKNOWN rather than a fabricated 0. `[]` is a
	// different answer — an empty fleet — and decodes non-nil.
	if rows == nil {
		if onFailure != nil {
			onFailure("unparseable body: null")
		}
		return nil
	}

	live := make(map[string]string, len(rows))
	for _, row := range rows {
		if row.SessionID == "" || !row.Live {
			continue
		}
		// A live row with no `state` is a ghost: a placeholder the store keeps
		// stamping after its session exited. The test is deliberately narrow —
		// `state` only. A wider rule would drop a real cluster worker during the
		// seconds before it reports one.
		if row.State == "" {
			continue
		}
		live[row.SessionID] = row.Source
	}

	// An unreadable registry adds nothing rather than failing the count — the
	// endpoint already answered, and a missing second channel is not an unknown
	// first one.
	if entries, ok := sessionidentity.NewRegistry("").Read(); ok {
		for sessionID, entry := range entries {
			if _, seen := live[sessionID]; seen {
				continue
			}
			if entry.Alive != nil && *entry.Alive {
				live[sessionID] = "registry"
			}
		}
	}
	return live
}

// WorkerSessionsLiveWorkers returns the live worker sessions, sorted by label.
//
// ⚠️ ONLY an explicit `manager` role excludes. A record with no `role` is one
// written before the field existed, and those are workers and managers alike, so
// treating absence as "manager" would drop every pre-field worker out of the
// count this cap exists to enforce. A resumed worker IS counted: it is a live
// process consuming exactly the load the cap bounds.
func WorkerSessionsLiveWorkers(ledger SpawnLedger, live map[string]string) []WorkerSession {
	workers := make([]WorkerSession, 0, len(ledger))
	for sessionID, record := range ledger {
		source, seen := live[sessionID]
		if !seen {
			continue
		}
		if record == nil {
			continue
		}
		if role, _ := record["role"].(string); role == "manager" {
			continue
		}
		workers = append(workers, WorkerSession{
			SessionID: sessionID,
			Status:    source,
			Label:     record["label"],
		})
	}
	sort.SliceStable(workers, func(i, j int) bool {
		return pyLabel(workers[i].Label) < pyLabel(workers[j].Label)
	})
	return workers
}

// WorkerSessionsPopulations returns the manager/worker split over the same
// identity store and liveness union; what differs is the classification, and that
// managers are counted here rather than excluded.
//
// ⚠️ Four worker modes, not two. A binary headless-vs-else classifier reports live
// cluster and a2a workers as "interactive". An absent `mode` reads as interactive,
// the same rule `role` follows: a pre-`mode` record is a worker.
func WorkerSessionsPopulations(ledger SpawnLedger, live map[string]string) WorkerPopulations {
	counts := WorkerPopulations{}
	for sessionID, record := range ledger {
		if _, seen := live[sessionID]; !seen {
			continue
		}
		if record == nil {
			continue
		}
		if role, _ := record["role"].(string); role == "manager" {
			counts.Managers++
			continue
		}
		mode, _ := record["mode"].(string)
		switch mode {
		case "headless":
			counts.Headless++
		case "cluster":
			counts.Cluster++
		case "a2a":
			counts.A2A++
		default:
			counts.Interactive++
		}
	}
	counts.Total = counts.Interactive + counts.Headless + counts.Cluster + counts.A2A
	return counts
}

// workerSessionsCause renders ` — <cause>` when a reader named one, else "".
func workerSessionsCause(failures []string) string {
	if len(failures) == 0 {
		return ""
	}
	return " — " + strings.Join(failures, "; ")
}

// workerSessionsStateDir is the per-user state directory the count cache lives in.
func workerSessionsStateDir() string {
	home := os.Getenv("XDG_STATE_HOME")
	if home == "" {
		userHome, err := os.UserHomeDir()
		if err != nil {
			return ""
		}
		home = filepath.Join(userHome, ".local", "state")
	}
	return filepath.Join(home, "claude-supervisor")
}

// ReadWorkerSessionsCountCache returns `(count, age)` when the cache holds a
// fresh-enough count, and reports false otherwise.
func ReadWorkerSessionsCountCache(now time.Time) (int, time.Duration, bool) {
	dir := workerSessionsStateDir()
	if dir == "" {
		return 0, 0, false
	}
	payload, err := os.ReadFile(filepath.Join(dir, WorkerSessionsCountCacheFile))
	if err != nil {
		return 0, 0, false
	}
	var parsed struct {
		Count *int   `json:"count"`
		At    string `json:"at"`
	}
	if err := json.Unmarshal(payload, &parsed); err != nil {
		return 0, 0, false
	}
	if parsed.Count == nil || *parsed.Count < 0 {
		return 0, 0, false
	}
	stamped, err := time.Parse(time.RFC3339Nano, parsed.At)
	if err != nil {
		return 0, 0, false
	}
	age := now.Sub(stamped)
	if age < 0 || age > WorkerSessionsCountCacheTTL {
		return 0, 0, false
	}
	return *parsed.Count, age, true
}

// WriteWorkerSessionsCountCache records a successful count. Best-effort: a cache
// that cannot be written must never fail the count it records.
func WriteWorkerSessionsCountCache(count int, now time.Time) {
	dir := workerSessionsStateDir()
	if dir == "" {
		return
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return
	}
	payload, err := json.Marshal(map[string]interface{}{
		"count": count,
		"at":    now.UTC().Format("2006-01-02T15:04:05.000000Z07:00"),
	})
	if err != nil {
		return
	}
	_ = os.WriteFile(filepath.Join(dir, WorkerSessionsCountCacheFile), payload, 0o644)
}

// RunWorkerSessions is the CLI: exit 0 on success, 2 when a store could not be
// read.
func RunWorkerSessions(config WorkerSessionsConfig, out, errOut io.Writer) int {
	for _, ignored := range []struct{ flag, value, reason string }{
		{"--ledger-dir", config.LedgerDir, "the ledger is read from the session-ledger endpoint"},
		{"--dir", config.Dir,
			"liveness comes from the session-heartbeat endpoint, which resolves the registry"},
		{"--heartbeat-dir", config.HeartbeatDir,
			"liveness comes from the session-heartbeat endpoint, which resolves the store and its own window"},
	} {
		if ignored.value != "" {
			fmt.Fprintf(errOut, "warning: %s is accepted and IGNORED — %s\n",
				ignored.flag, ignored.reason)
		}
	}

	// ⚠️ The causes are collected so the UNKNOWN line NAMES them: a timeout, a
	// refused socket and an unparseable body must not read as one message.
	failures := make([]string, 0, 2)
	onFailure := func(cause string) { failures = append(failures, cause) }

	failed := func(message string) int {
		// The stale path is labelled on stderr and the integer still goes to
		// stdout, so `$(… --count)` keeps its contract and a reader can tell a
		// live count from a stale one. `--list` cannot fall back: a count has no
		// rows to list, and inventing them would be worse than the refusal.
		if config.Count {
			if count, age, ok := ReadWorkerSessionsCountCache(time.Now().UTC()); ok {
				fmt.Fprintf(errOut,
					"STALE — using the last successful count (%d s old): %s\n",
					int(age/time.Second), message)
				fmt.Fprintf(out, "%d\n", count)
				return 0
			}
		}
		fmt.Fprintln(errOut, message)
		return 2
	}

	ledger := ReadSpawnLedger(config.Endpoint, SpawnLedgerDefaultTimeout, errOut, onFailure)
	if ledger == nil {
		return failed(
			"UNKNOWN — cannot read the session-ledger endpoint at " +
				SpawnLedgerEndpointBase(config.Endpoint) + workerSessionsCause(failures))
	}

	live := WorkerSessionsLive(config.Endpoint, onFailure)
	if live == nil {
		return failed("UNKNOWN — cannot read the session-heartbeat endpoint" +
			workerSessionsCause(failures))
	}

	if config.Populations {
		counts := WorkerSessionsPopulations(ledger, live)
		fmt.Fprintf(out, "managers: %d\n", counts.Managers)
		fmt.Fprintf(out, "interactive: %d\n", counts.Interactive)
		fmt.Fprintf(out, "headless: %d\n", counts.Headless)
		fmt.Fprintf(out, "cluster: %d\n", counts.Cluster)
		fmt.Fprintf(out, "a2a: %d\n", counts.A2A)
		fmt.Fprintf(out, "total: %d\n", counts.Total)
		return 0
	}

	workers := WorkerSessionsLiveWorkers(ledger, live)
	WriteWorkerSessionsCountCache(len(workers), time.Now().UTC())

	if config.Count {
		// The integer and nothing else — `$(… --count)` goes straight into a
		// comparison.
		fmt.Fprintf(out, "%d\n", len(workers))
		return 0
	}

	if len(workers) == 0 {
		fmt.Fprintln(out, "no live worker sessions")
		return 0
	}
	for _, worker := range workers {
		fmt.Fprintf(out, "%s  %-8s  %s\n",
			worker.SessionID, worker.Status, pyLabel(worker.Label))
	}
	return 0
}
