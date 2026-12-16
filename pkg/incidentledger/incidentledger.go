// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

// Package incidentledger is the Go port of `scripts/incident-ledger.py`: which worker
// blocker was opened, whose it is, and whether it ever closed. Slice 1 holds the pure
// helpers, the liveness probe readers and the locked JSON store.
package incidentledger

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/bborbe/claude-supervisor/pkg"
)

// Exit code for a ledger this script will not touch: unparseable on disk.
const REFUSED = 2

// KINDS are the incident kinds.
var KINDS = []string{"permission", "question", "stall"}

// Outcomes.
const (
	PENDING      = "pending"
	TIMED_OUT    = "timed-out"
	SKIPPED_GONE = "skipped-gone"
)

var (
	CLOSE_OUTCOMES = []string{"manager", "operator", "self-cleared"}
	ALL_OUTCOMES   = []string{PENDING, "manager", "operator", "self-cleared", TIMED_OUT, SKIPPED_GONE}
)

// RESOLVED_BY_MANAGER is the only outcome that counts as resolved by the owning manager.
const RESOLVED_BY_MANAGER = "manager"

// TS_FORMAT is the ledger timestamp format.
const TS_FORMAT = "2006-01-02T15:04:05Z"

// Registry statuses and heartbeat activity that mean a prompt is open.
var (
	MID_COMMAND_STATUSES = []string{"busy", "shell"}
)

const (
	PARKED_STATE  = "waiting-on-operator"
	PARKED_STATUS = "waiting"
)

// Now returns the current UTC timestamp in TS_FORMAT.
func Now() string {
	return time.Now().UTC().Format(TS_FORMAT)
}

// ParseTS parses a TS_FORMAT timestamp, returning nil on failure (Python's parse_ts).
func ParseTS(value string) *time.Time {
	stamp, err := time.Parse(TS_FORMAT, value)
	if err != nil {
		return nil
	}
	utc := stamp.UTC()
	return &utc
}

func envInt(name string, def int) int {
	raw := os.Getenv(name)
	value, err := strconv.Atoi(raw)
	if err != nil {
		return def
	}
	if value <= 0 {
		return def
	}
	return value
}

// DeadlineSeconds is the default deadline for a new incident.
func DeadlineSeconds() int {
	return envInt("SUPERVISOR_INCIDENT_DEADLINE_SECONDS", 900)
}

// StallRounds is the consecutive rounds without progress before a session reads stalled.
func StallRounds() int {
	return envInt("SUPERVISOR_INCIDENT_STALL_ROUNDS", 2)
}

// IncidentBudget is how many incidents one round may act on.
func IncidentBudget() int {
	return envInt("SUPERVISOR_INCIDENT_STALL_BUDGET", 3)
}

// AsSessionID returns a comparable lowercase id, or "" when the value is not a string.
func AsSessionID(value any) string {
	text, ok := value.(string)
	if !ok {
		return ""
	}
	return strings.ToLower(text)
}

// BoundedNames renders the first limit names, then a remainder count.
func BoundedNames(names []string, limit int) string {
	if limit > len(names) {
		limit = len(names)
	}
	shown := strings.Join(names[:limit], ", ")
	if len(names) > limit {
		shown += fmt.Sprintf(", … (+%d more)", len(names)-limit)
	}
	return shown
}

// WarnLivenessUnavailable writes the one warning both legs emit when the probe fails.
func WarnLivenessUnavailable(verb string, errOut io.Writer) {
	fmt.Fprintf(errOut, "warning: session liveness unavailable, so a gone session cannot be "+
		"told from a stalled one; %s without that filter\n", verb)
}

// IDKeys returns both key forms one id answers to, lower-cased.
func IDKeys(sessionID any) []string {
	text, ok := sessionID.(string)
	if !ok || text == "" {
		return nil
	}
	lower := strings.ToLower(text)
	short := lower
	if len(short) > 8 {
		short = short[:8]
	}
	return []string{lower, short}
}

var livenessProbe = defaultLivenessProbe

func defaultLivenessProbe() (int, string, string) {
	script := expandHome(filepath.Join(pkg.SupervisorScriptsDir, "liveness-oracle.py"))
	cmd := exec.Command(pkg.PythonBin, script, "--list", "--json") //nolint:gosec // fixed interpreter, fixed script
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	done := make(chan error, 1)
	if err := cmd.Start(); err != nil {
		return 1, "", ""
	}
	go func() { done <- cmd.Wait() }()
	select {
	case err := <-done:
		code := 0
		if err != nil {
			var exitErr *exec.ExitError
			if errors.As(err, &exitErr) {
				code = exitErr.ExitCode()
			} else {
				code = 1
			}
		}
		return code, stdout.String(), stderr.String()
	case <-time.After(60 * time.Second):
		_ = cmd.Process.Kill()
		<-done
		return 1, "", ""
	}
}

func expandHome(path string) string {
	if strings.HasPrefix(path, "~/") {
		home := os.Getenv("HOME")
		if home == "" {
			home, _ = os.UserHomeDir()
		}
		return filepath.Join(home, path[2:])
	}
	return path
}

// LiveRows returns the probe's parsed rows, or nil when the read could not run.
func LiveRows(errOut io.Writer) []any {
	code, stdout, _ := livenessProbe()
	if code != 0 {
		return nil
	}
	lines := splitLines(stdout)
	start := -1
	for i, line := range lines {
		if strings.HasPrefix(strings.TrimLeft(line, " \t"), "[") {
			start = i
			break
		}
	}
	if start < 0 {
		return nil
	}
	decoded, ok := decodeJSON(strings.Join(lines[start:], "\n"))
	if !ok {
		return nil
	}
	rows, ok := decoded.([]any)
	if !ok {
		return nil
	}
	listed := 0
	corroborated := false
	for _, raw := range rows {
		row, ok := raw.(map[string]any)
		if !ok {
			continue
		}
		if len(IDKeys(row["sessionId"])) == 0 {
			continue
		}
		listed++
		if !truthy(row["degraded"]) {
			corroborated = true
		}
	}
	if listed == 0 {
		return nil
	}
	if !corroborated {
		fmt.Fprintf(errOut, "note: the liveness probe listed %d session(s) and the endpoint "+
			"corroborated none of them; reading the fleet as unmeasured rather than "+
			"as absent\n", listed)
		return nil
	}
	return rows
}

func truthy(value any) bool {
	switch v := value.(type) {
	case nil:
		return false
	case bool:
		return v
	case string:
		return v != ""
	case json.Number:
		f, err := v.Float64()
		return err == nil && f != 0
	case float64:
		return v != 0
	case map[string]any:
		return len(v) > 0
	case []any:
		return len(v) > 0
	default:
		return true
	}
}

// LiveSessions returns every session the heartbeat store lists, or nil when the probe failed.
func LiveSessions(errOut io.Writer) map[string]bool {
	rows := LiveRows(errOut)
	if rows == nil {
		return nil
	}
	live := map[string]bool{}
	for _, raw := range rows {
		if row, ok := raw.(map[string]any); ok {
			for _, key := range IDKeys(row["sessionId"]) {
				live[key] = true
			}
		}
	}
	return live
}

// LiveStates returns {id: (status, state)} over both key forms, or nil when the probe failed.
func LiveStates(errOut io.Writer) map[string][2]string {
	rows := LiveRows(errOut)
	if rows == nil {
		return nil
	}
	states := map[string][2]string{}
	for _, raw := range rows {
		row, ok := raw.(map[string]any)
		if !ok {
			continue
		}
		keys := IDKeys(row["sessionId"])
		if len(keys) == 0 {
			continue
		}
		reading := [2]string{
			strings.ToLower(pyStrOrEmpty(row["status"])),
			strings.ToLower(pyStrOrEmpty(row["state"])),
		}
		for _, key := range keys {
			states[key] = reading
		}
	}
	return states
}

func pyStrOrEmpty(value any) string {
	if value == nil {
		return ""
	}
	return fmt.Sprint(value)
}

// ParkedOnAHuman reports whether an answer could still reach a waiting session.
func ParkedOnAHuman(sessionID any, states map[string][2]string) bool {
	if states == nil {
		return true
	}
	keys := IDKeys(sessionID)
	if len(keys) == 0 {
		return true
	}
	var reading [2]string
	found := false
	for _, key := range keys {
		if value, ok := states[key]; ok {
			reading, found = value, true
			break
		}
	}
	if !found {
		return false
	}
	status, state := reading[0], reading[1]
	if state == PARKED_STATE || status == PARKED_STATUS {
		return true
	}
	if containsString(MID_COMMAND_STATUSES, status) || state == "busy" {
		return false
	}
	return true
}

// CallerID returns the calling session's id, or "unattributed".
func CallerID() string {
	for _, name := range []string{"CLAUDE_CODE_SESSION_ID", "CLAUDE_SESSION_ID"} {
		if value := os.Getenv(name); value != "" {
			return value
		}
	}
	return "unattributed"
}

// DedupKey is the stable identity for one blocker on one session.
func DedupKey(sessionID, kind string) string {
	return "incident:" + sessionID + ":" + kind
}

// Refuse writes the refusal line and returns REFUSED.
func Refuse(reason string, errOut io.Writer) int {
	fmt.Fprintf(errOut, "refused: %s\n", reason)
	return REFUSED
}

func containsString(values []string, needle string) bool {
	for _, value := range values {
		if value == needle {
			return true
		}
	}
	return false
}

func splitLines(text string) []string {
	text = strings.ReplaceAll(strings.ReplaceAll(text, "\r\n", "\n"), "\r", "\n")
	return strings.Split(strings.TrimSuffix(text, "\n"), "\n")
}

func decodeJSON(text string) (any, bool) {
	decoder := json.NewDecoder(strings.NewReader(text))
	decoder.UseNumber()
	var value any
	if err := decoder.Decode(&value); err != nil {
		return nil, false
	}
	var extra any
	if err := decoder.Decode(&extra); err != io.EOF {
		return nil, false
	}
	return value, true
}
