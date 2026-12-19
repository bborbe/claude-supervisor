// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"sort"
	"time"

	"github.com/bborbe/claude-supervisor/pkg/liveworkers"
)

// `claude-wrapper live-workers` — read the headless-worker heartbeat store. Registered
// through the shared dispatcher in `main_subcommands.go`.

// init registers the helper with the subcommand dispatcher.
func init() {
	registerSubcommand("live-workers", func(argv []string) int {
		return runLiveWorkers(argv, os.Stdout, os.Stderr)
	})
}

// runLiveWorkers is `live-workers [--list | --count | --check <sid>] [--dir D] [--ttl N]`.
func runLiveWorkers(argv []string, out, errOut io.Writer) int {
	flags := flag.NewFlagSet("live-workers", flag.ContinueOnError)
	flags.SetOutput(errOut)
	list := flags.Bool("list", false, "print every live headless worker")
	count := flags.Bool("count", false, "print only the number of live workers")
	check := flags.String("check", "", "LIVE / STALE / UNKNOWN for one session id")
	dir := flags.String("dir", "", "override the store path")
	ttl := flags.Int("ttl", liveworkers.TTLSeconds, "staleness bound in seconds")
	asJSON := flags.Bool("json", false,
		"emit the store read as one JSON object — the Python `read_live()` shape")
	if err := flags.Parse(argv); err != nil {
		return 2
	}
	_ = list // the default mode; kept so a caller may pass it explicitly

	directory := *dir
	if directory == "" {
		directory = liveworkers.HeartbeatDir()
	}
	now := time.Now()
	ttlDuration := time.Duration(*ttl) * time.Second
	workers, ok := liveworkers.ReadLive(directory, ttlDuration, now)
	if *asJSON {
		return emitLiveWorkersJSON(out, errOut, directory, workers, ok, ttlDuration, now)
	}
	if !ok {
		fmt.Fprintf(errOut, "UNKNOWN — cannot read %s\n", directory)
		return 2
	}

	if *count {
		// The integer and nothing else: `$(... --count)` is written straight into a
		// comparison, so any prose on stdout would be captured as the value. The
		// unreadable case already reports on stderr and exits 2, which is the only
		// channel a counter may use.
		fmt.Fprintln(out, len(workers))
		return 0
	}

	if *check != "" {
		for _, worker := range workers {
			if worker.SessionID != *check {
				continue
			}
			if worker.State == liveworkers.StateUnknown {
				fmt.Fprintf(errOut, "UNKNOWN — %s is a cluster worker and the cluster store could not be read\n",
					worker.SessionID)
				return 2
			}
			fmt.Fprintf(out, "LIVE — %s stamped %ss ago (pid %s)\n",
				worker.SessionID, trimAge(worker.AgeSeconds), render(worker.PID))
			return 0
		}
		fmt.Fprintf(out, "STALE — %s has no fresh stamp in %s\n", *check, directory)
		return 1
	}

	if len(workers) == 0 {
		fmt.Fprintf(out, "no live headless workers in %s\n", directory)
		return 0
	}
	sort.Slice(workers, func(i, j int) bool { return workers[i].SessionID < workers[j].SessionID })
	for _, worker := range workers {
		suffix := fmt.Sprintf("  pid %s", render(worker.PID))
		if worker.State == liveworkers.StateUnknown {
			suffix = "  UNKNOWN (cluster unreachable)"
		}
		fmt.Fprintf(out, "%s  age %ss%s\n", worker.SessionID, trimAge(worker.AgeSeconds), suffix)
	}
	return 0
}

// render prints a JSON value the way the Python's f-string did: a number bare, a missing
// value as `None`, anything else as its own text.
func render(value interface{}) string {
	switch typed := value.(type) {
	case nil:
		return "None"
	case float64:
		if typed == float64(int64(typed)) {
			return fmt.Sprintf("%d", int64(typed))
		}
		return fmt.Sprintf("%v", typed)
	case string:
		return typed
	}
	return fmt.Sprintf("%v", value)
}

// trimAge renders the age as the Python's `round(age, 1)` prints it: `5.0`, not `5`.
func trimAge(age float64) string {
	return fmt.Sprintf("%.1f", age)
}

// liveWorkerRecord is one worker as `scripts/live-workers.py`'s `read_live()` returns it —
// the JSON shape the Python importers read, so a caller re-pointed onto the Go path decodes
// the same fields it read from the module.
type liveWorkerRecord struct {
	SessionID  string  `json:"session_id"`
	AgeSeconds float64 `json:"age_seconds"`
	PID        any     `json:"pid"`
	Mode       any     `json:"mode"`
	State      string  `json:"state"`
}

// liveWorkersPayload is the `--json` answer. `ok` is the Python's `None`/`[]` distinction
// carried over JSON: false means the store could not be read, true with an empty `workers`
// means it was read and nothing is live.
type liveWorkersPayload struct {
	OK                bool               `json:"ok"`
	Dir               string             `json:"dir"`
	ClusterReachable  bool               `json:"cluster_reachable"`
	Workers           []liveWorkerRecord `json:"workers"`
}

// emitLiveWorkersJSON writes the store read as one JSON object on stdout.
func emitLiveWorkersJSON(
	out, errOut io.Writer,
	directory string,
	workers []liveworkers.Worker,
	ok bool,
	ttl time.Duration,
	now time.Time,
) int {
	payload := liveWorkersPayload{
		OK:               ok,
		Dir:              directory,
		ClusterReachable: liveworkers.ClusterReachable(directory, ttl, now),
		Workers:          []liveWorkerRecord{},
	}
	if !ok {
		fmt.Fprintf(errOut, "UNKNOWN — cannot read %s\n", directory)
	}
	if ok {
		sorted := append([]liveworkers.Worker(nil), workers...)
		sort.Slice(sorted, func(i, j int) bool { return sorted[i].SessionID < sorted[j].SessionID })
		for _, worker := range sorted {
			payload.Workers = append(payload.Workers, liveWorkerRecord{
				SessionID:  worker.SessionID,
				AgeSeconds: worker.AgeSeconds,
				PID:        worker.PID,
				Mode:       worker.Mode,
				State:      string(worker.State),
			})
		}
	}
	if err := json.NewEncoder(out).Encode(payload); err != nil {
		fmt.Fprintf(errOut, "live-workers: %v\n", err)
		return 1
	}
	if !ok {
		return 2
	}
	return 0
}
