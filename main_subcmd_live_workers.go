// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package main

import (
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
	if err := flags.Parse(argv); err != nil {
		return 2
	}
	_ = list // the default mode; kept so a caller may pass it explicitly

	directory := *dir
	if directory == "" {
		directory = liveworkers.HeartbeatDir()
	}
	workers, ok := liveworkers.ReadLive(
		directory, time.Duration(*ttl)*time.Second, time.Now())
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
