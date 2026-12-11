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
	"sort"
	"strings"
	"time"
)

// Wake misses — ported from `scripts/wake-misses.py`.
//
// The sweep gate wakes a subject's manager on every actionable tick and records the
// outcome in the subject's ledger as one tab-separated column:
//
//	wake=<result> session=<sid8> live=<yes|no|unknown>
//
// `wake=none` marks a tick that ran no wake. This reports each subject's LAST line
// that ran a wake as a miss unless the result is `WOKEN` or a guard refusal
// (`SKIP:<reason>`) — the two outcomes where the wake path worked.
//
// It exists because `/supervisor:fleet-triage` § 3.6 checks the manager of every live
// manager session, so a subject with NO live manager was never enumerated. Measured
// 2026-11-14/15: 58 of 126 wakes read `NO-PANE` and six subjects had no `WOKEN` in
// more than 20 hours while every fleet check read green.
const (
	// WakeMissesLedgerSuffix is the ledger file name suffix.
	WakeMissesLedgerSuffix = ".ledger.txt"
	// WakeMissesNone marks a tick that ran no wake.
	WakeMissesNone = "wake=none"
	// WakeMissesReached is the one result where the wake path worked.
	WakeMissesReached = "WOKEN"
	// WakeMissesGuardPrefix marks a deliberate guard refusal.
	WakeMissesGuardPrefix = "SKIP:"
	// WakeMissesDefaultMaxAgeHours is the window a miss is counted in.
	WakeMissesDefaultMaxAgeHours = 48.0
)

// WakeMissesDefaultStateDir is the sweep-gate loop state directory under the user's
// home. It lives under attention-controller's Application Support root because that
// service's notify job is the folder's writer — reading `~/.claude/state` here would
// scan a tree nothing writes any more and report every wake as a miss. The
// `SWEEP_GATE_LOOP_STATE_DIR` override belongs to the CLI, not to this package: a
// library that reads the environment cannot be tested or reused.
func WakeMissesDefaultStateDir() string {
	home, err := os.UserHomeDir()
	if err != nil {
		return filepath.Join("Library", "Application Support", "attention-controller", "sweep-gate-loop")
	}
	return filepath.Join(home, "Library", "Application Support", "attention-controller", "sweep-gate-loop")
}

// WakeMissesConfig is one scan's input.
type WakeMissesConfig struct {
	StateDir    string
	MaxAgeHours float64
	Now         func() time.Time
}

// WakeMissesWake is one parsed `wake=… session=… live=…` column.
type WakeMissesWake struct {
	Result  string
	Session string
	Live    string
}

// WakeMissesCounts is the summary line's four counters, in the Python's key order.
type WakeMissesCounts struct {
	Misses     int
	Stale      int
	Measured   int
	Unmeasured int
}

// parseWake reads a `wake=… session=… live=…` column.
func parseWake(column string) WakeMissesWake {
	wake := WakeMissesWake{Session: "-", Live: "unknown"}
	for _, field := range strings.Fields(column) {
		key, value, found := strings.Cut(field, "=")
		if !found {
			continue
		}
		switch key {
		case "wake":
			wake.Result = value
		case "session", "live":
			if key == "session" {
				wake.Session = value
			} else {
				wake.Live = value
			}
		}
	}
	return wake
}

// lastWake returns the timestamp and wake of the last line that ran a wake, plus
// whether any line carried the column at all.
func lastWake(lines []string) (string, *WakeMissesWake, bool) {
	var timestamp string
	var found *WakeMissesWake
	hasField := false
	for _, line := range lines {
		columns := strings.Split(strings.TrimSuffix(line, "\n"), "\t")
		column := ""
		for _, candidate := range columns {
			if strings.HasPrefix(candidate, "wake=") {
				column = candidate
				break
			}
		}
		if column == "" {
			continue
		}
		hasField = true
		if strings.TrimSpace(column) == WakeMissesNone {
			continue
		}
		wake := parseWake(column)
		found = &wake
		timestamp = columns[0]
	}
	return timestamp, found, hasField
}

// isWakeMiss reports whether a result is neither reached nor a guard refusal.
func isWakeMiss(result string) bool {
	return !(result == WakeMissesReached || strings.HasPrefix(result, WakeMissesGuardPrefix))
}

// parseEpoch is `datetime.fromisoformat(ts.replace("Z", "+00:00")).timestamp()`.
func parseEpoch(timestamp string) (float64, bool) {
	parsed, err := time.Parse(time.RFC3339, strings.Replace(timestamp, "Z", "+00:00", 1))
	if err != nil {
		return 0, false
	}
	return float64(parsed.UnixNano()) / 1e9, true
}

// subjectName is the subject's own name from the gate's `<slug>.json` (`topic`),
// else the slug.
func subjectName(directory, slug string) string {
	body, err := os.ReadFile(filepath.Join(directory, slug+".json"))
	if err != nil {
		return slug
	}
	var record map[string]interface{}
	if err := json.Unmarshal(body, &record); err != nil {
		return slug
	}
	if topic, ok := record["topic"].(string); ok && topic != "" {
		return topic
	}
	return slug
}

// RunWakeMisses scans every `<vault>/<slug>.ledger.txt` and prints one line per
// finding, then the summary. Exit 0 when the directory was read (with or without
// misses); 2 when it could not be read at all — an unreadable directory is never
// "0 misses".
func RunWakeMisses(cfg WakeMissesConfig, out, errOut io.Writer) int {
	now := time.Now
	if cfg.Now != nil {
		now = cfg.Now
	}
	nowSeconds := float64(now().UnixNano()) / 1e9
	maxAgeSeconds := cfg.MaxAgeHours * 3600

	vaults, err := os.ReadDir(cfg.StateDir)
	if err != nil {
		fmt.Fprintf(errOut, "wake-misses: cannot read %s: %v\n", cfg.StateDir, err)
		return 2
	}
	names := make([]string, 0, len(vaults))
	for _, entry := range vaults {
		if entry.IsDir() {
			names = append(names, entry.Name())
		}
	}
	sort.Strings(names)

	counts := WakeMissesCounts{}
	for _, vault := range names {
		directory := filepath.Join(cfg.StateDir, vault)
		entries, err := os.ReadDir(directory)
		if err != nil {
			counts.Unmeasured++
			continue
		}
		ledgers := make([]string, 0, len(entries))
		for _, entry := range entries {
			if !entry.IsDir() && strings.HasSuffix(entry.Name(), WakeMissesLedgerSuffix) {
				ledgers = append(ledgers, entry.Name())
			}
		}
		sort.Strings(ledgers)
		for _, name := range ledgers {
			slug := strings.TrimSuffix(name, WakeMissesLedgerSuffix)
			body, err := os.ReadFile(filepath.Join(directory, name))
			if err != nil {
				counts.Unmeasured++
				continue
			}
			timestamp, wake, hasField := lastWake(strings.Split(string(body), "\n"))
			if !hasField {
				counts.Unmeasured++
				continue
			}
			counts.Measured++
			if wake == nil || !isWakeMiss(wake.Result) {
				continue
			}
			when, ok := parseEpoch(timestamp)
			kind := "STALE"
			if ok && nowSeconds-when <= maxAgeSeconds {
				kind = "MISS"
				counts.Misses++
			} else {
				counts.Stale++
			}
			fmt.Fprintln(out, strings.Join([]string{
				kind, vault, subjectName(directory, slug), timestamp,
				wake.Result, wake.Session, wake.Live,
			}, "\t"))
		}
	}
	fmt.Fprintf(out, "wake-misses=%d stale=%d measured=%d unmeasured=%d\n",
		counts.Misses, counts.Stale, counts.Measured, counts.Unmeasured)
	return 0
}
