// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"bufio"
	"encoding/json"
	"math"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"
)

// The session-exit coverage reading measures what share of the headless sessions
// that exited in a window have a wrapper exit record.
//
// It exists because the wrapper is retiring the Python exit observers and must
// prove its own record covers the population the observers used to cover before
// deleting them. The numerator is read from the exit-record store; the
// denominator is an independent population — the spawn ledger's headless rows
// whose `ended_at` falls inside the window and whose child is no longer alive —
// so a record the wrapper failed to write shows up as numerator < denominator
// rather than a self-referential 100%.
//
// ⚠️ `ended_at` is the TURN end, not proof the session exited: a headless worker
// kept alive between turns has `ended_at` set while its child still runs. Those
// sessions are excluded from the denominator via the wrapper's durable
// `record.json` child pid, so a live worker is never counted as exited-and-missing.

const (
	// SessionExitCoverageJobName is the name this reading writes in its `job=` lines.
	SessionExitCoverageJobName = "session-exit-coverage"
	// SessionExitCoverageDefaultWindow is the 24 h window the reading covers.
	SessionExitCoverageDefaultWindow = 24 * time.Hour
)

// SessionExitCoverage is one coverage reading.
type SessionExitCoverage struct {
	// Window is the length of the window the reading covers.
	Window time.Duration
	// Exited is the denominator: headless sessions whose spawn-ledger row ended
	// inside the window and whose child is no longer alive.
	Exited int
	// Recorded is the numerator: exited sessions with a session-<sid>.log exit record.
	Recorded int
	// Missing lists the exited session ids with no exit record, sorted.
	Missing []string
}

// Percent renders the coverage as a one-decimal percentage.
func (c SessionExitCoverage) Percent() string {
	percent := 0.0
	if c.Exited > 0 {
		percent = math.Round(1000*float64(c.Recorded)/float64(c.Exited)) / 10
	}
	return strconv.FormatFloat(percent, 'f', 1, 64)
}

// Line renders the reading as the job line a probe quotes.
func (c SessionExitCoverage) Line() string {
	window := c.Window
	if window <= 0 {
		window = SessionExitCoverageDefaultWindow
	}
	return JobLine(
		SessionExitCoverageJobName, "coverage",
		"window_hours", strconv.FormatFloat(window.Hours(), 'f', -1, 64),
		"exited", strconv.Itoa(c.Exited),
		"recorded", strconv.Itoa(c.Recorded),
		"missing", strconv.Itoa(len(c.Missing)),
		"coverage_pct", c.Percent(),
	)
}

// ComputeSessionExitCoverage measures coverage over the window ending at now.
//
// ⚠️ A nil ledger is an unreadable spawn store, not an empty fleet: the caller
// must refuse the reading rather than report 100% of nothing.
func ComputeSessionExitCoverage(
	ledger SpawnLedger,
	dir string,
	sessionsRoot string,
	now time.Time,
	window time.Duration,
) SessionExitCoverage {
	if window <= 0 {
		window = SessionExitCoverageDefaultWindow
	}
	coverage := SessionExitCoverage{Window: window}
	cutoff := now.Add(-window)
	if dir == "" {
		dir = DefaultSessionExitDir()
	}
	store := expandedDir(dir)
	for key, row := range ledger {
		if sessionExitCoverageString(row, "mode") != SpawnModeHeadless {
			continue
		}
		endedAt, ok := sessionExitCoverageEndedAt(row)
		if !ok || endedAt.Before(cutoff) || endedAt.After(now) {
			continue
		}
		sessionID := sessionExitCoverageString(row, "session_id")
		if sessionID == "" {
			sessionID = key
		}
		if sessionID == "" {
			continue
		}
		if sessionExitChildAlive(sessionsRoot, sessionID) {
			continue
		}
		coverage.Exited++
		if !validSessionExitCoverageID(sessionID) {
			coverage.Missing = append(coverage.Missing, sessionID)
			continue
		}
		if hasSessionExitRecord(filepath.Join(store, "session-"+sessionID+".log")) {
			coverage.Recorded++
		} else {
			coverage.Missing = append(coverage.Missing, sessionID)
		}
	}
	sort.Strings(coverage.Missing)
	return coverage
}

// sessionExitChildAlive reports whether the wrapper's durable session record for
// sessionID still names a live child process.
//
// A missing or unreadable record is NOT alive: the record is written at spawn,
// so its absence means no live child is held under this id (the conservative
// reading counts the session as exited, which can only lower coverage).
func sessionExitChildAlive(sessionsRoot, sessionID string) bool {
	if sessionsRoot == "" || !validSessionExitCoverageID(sessionID) {
		return false
	}
	//nolint:gosec // G703: sessionsRoot is the wrapper-owned session record root and sessionID passed validSessionExitCoverageID.
	data, err := os.ReadFile(filepath.Join(sessionsRoot, sessionID, "record.json"))
	if err != nil {
		return false
	}
	var record struct {
		ChildPID int `json:"child_pid"`
	}
	if err := json.Unmarshal(data, &record); err != nil || record.ChildPID <= 0 {
		return false
	}
	return processAlive(record.ChildPID)
}

// validSessionExitCoverageID reports whether a ledger session id is a safe file
// name component: non-empty and free of path separators and traversal segments.
func validSessionExitCoverageID(sessionID string) bool {
	if sessionID == "" || strings.ContainsAny(sessionID, `/\`) {
		return false
	}
	return !strings.Contains(sessionID, "..")
}

// sessionExitCoverageString reads one string field of a wire ledger row.
func sessionExitCoverageString(row SpawnLedgerRow, key string) string {
	value, ok := row[key].(string)
	if !ok {
		return ""
	}
	return strings.TrimSpace(value)
}

// sessionExitCoverageEndedAt parses a row's `ended_at`; an absent or malformed
// value is not an ended session.
func sessionExitCoverageEndedAt(row SpawnLedgerRow) (time.Time, bool) {
	raw := sessionExitCoverageString(row, "ended_at")
	if raw == "" {
		return time.Time{}, false
	}
	parsed, err := time.Parse(time.RFC3339, raw)
	if err != nil {
		return time.Time{}, false
	}
	return parsed, true
}

// hasSessionExitRecord reports whether the file holds at least one parseable
// exit record line — an empty or unreadable file does not count as covered.
func hasSessionExitRecord(path string) bool {
	//nolint:gosec // G703: path is the exit-record store dir plus a session id validated by validSessionExitCoverageID.
	file, err := os.Open(path)
	if err != nil {
		return false
	}
	defer func() { _ = file.Close() }()
	scanner := bufio.NewScanner(file)
	scanner.Buffer(make([]byte, 0, 64*1024), 1024*1024)
	for scanner.Scan() {
		if isSessionExitRecordLine(scanner.Text()) {
			return true
		}
	}
	if err := scanner.Err(); err != nil {
		return false
	}
	return false
}

// isSessionExitRecordLine reports whether a line is a tab-separated record with an
// RFC3339 timestamp and a `kind=` field.
func isSessionExitRecordLine(line string) bool {
	fields := strings.Split(strings.TrimSpace(line), "\t")
	if len(fields) < 2 {
		return false
	}
	if _, err := time.Parse(time.RFC3339, fields[0]); err != nil {
		return false
	}
	for _, field := range fields[1:] {
		if name, value, ok := strings.Cut(field, "="); ok && name == "kind" {
			_, isEnd := sessionExitEndBucket(value)
			return isEnd
		}
	}
	return false
}
