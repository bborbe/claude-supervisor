// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

// Package answerpath answers whether THIS session has an answer path for a
// headless worker's parked prompt.
//
// A headless worker's permission gates park with the session that spawned it; no
// other session can answer them. A spawner that cannot answer must not open one,
// because the prompt outlives the spawner and dies on the 15-minute deny.
//
// This adds no new counter. It asks the instrument the fleet already runs:
// `claude-wrapper manager-liveness --state` answers whether a subject's manager
// loop is alive, from evidence the manager leaves on disk at every re-arm.
//
// ⚠️ EVERY branch refuses. No registration, an unreadable registration, a missing
// or broken manager-liveness, and any state that is not OK/WORKING all refuse. A
// check that failed open would open a headless worker whose every gate dies
// unanswered.
//
// Ported from `scripts/answer-path-check.py` (all but its argparse `main`, which
// stays in the Python until the CLI slice lands).
package answerpath

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// reachSlack and reachDefaultPeriod bound the reach window when the loop's own
// cadence is unknown.
const (
	reachSlack         = 180
	reachDefaultPeriod = 900
)

// reachLegs are the two answer routes, and the reach records that prove they were
// reached.
var reachLegs = []string{"mcp", "wrapper"}

// periodPattern reads `period=<n>s` from a `--state` line.
var periodPattern = regexp.MustCompile(`period=(\d+)s`)

// execLiveness runs `claude-wrapper manager-liveness --state` for one subject. It
// is a package var so a test can exercise every branch without spawning the binary.
var execLiveness = defaultExecLiveness

// livenessStateFn lets a test drive Check's liveness step without a subprocess.
var livenessStateFn = LivenessState

// nowFunc is the clock, overridable so reach ages are deterministic in a test.
var nowFunc = time.Now

// expandUser applies the leading `~` expansion the Python applies to its defaults.
func expandUser(p string) string {
	if p == "~" || strings.HasPrefix(p, "~/") {
		home, err := os.UserHomeDir()
		if err == nil {
			return filepath.Join(home, strings.TrimPrefix(strings.TrimPrefix(p, "~"), "/"))
		}
	}
	return p
}

// claudeWrapper is the binary path, honouring `CLAUDE_WRAPPER_BIN`.
func claudeWrapper() string {
	if v := os.Getenv("CLAUDE_WRAPPER_BIN"); v != "" {
		return expandUser(v)
	}
	home, _ := os.UserHomeDir()
	return filepath.Join(home, ".local", "bin", "claude-wrapper")
}

// managerDir is the registration directory, honouring the repo's established
// overrides in the Python's order.
func managerDir() string {
	if v := os.Getenv("SUPERVISOR_WORKER_MANAGER_DIR"); v != "" {
		return expandUser(v)
	}
	if v := os.Getenv("WORKER_MANAGER_STATE_DIR"); v != "" {
		return expandUser(v)
	}
	home, _ := os.UserHomeDir()
	return filepath.Join(home, ".claude", "state", "worker-manager")
}

// reachDir is the answer-route reach directory, honouring the writer's own env var.
func reachDir() string {
	if v := os.Getenv("SUPERVISOR_ANSWER_REACH_DIR"); v != "" {
		return expandUser(v)
	}
	base := os.Getenv("XDG_STATE_HOME")
	if base == "" {
		home, _ := os.UserHomeDir()
		base = filepath.Join(home, ".local", "state")
	}
	return filepath.Join(base, "claude-supervisor", "answer-reach")
}

// Registration returns (subject, branch) for this session, or ("", "", reason).
//
// The id is JOINED INTO A PATH, so it must be a bare filename; an id carrying a
// separator or `..` is refused rather than sanitised, because a stripped id would
// address a registration the caller did not name.
func Registration(sessionID string) (subject, branch, reason string) {
	if sessionID == "" {
		return "", "", fmt.Sprintf(
			"no session id to resolve (%s) — cannot read a registration", pyRepr(sessionID))
	}
	if sessionID == "." || sessionID == ".." || strings.ContainsAny(sessionID, "/\\\x00") {
		return "", "", fmt.Sprintf(
			"session id %s is not a bare filename — refusing to join it into a path", pyRepr(sessionID))
	}
	path := filepath.Join(managerDir(), sessionID+".json")
	data, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return "", "", fmt.Sprintf(
				"no manager registration at %s — this session is not a manager, so it "+
					"has no answer path to serve a headless worker's parked prompt", path)
		}
		return "", "", fmt.Sprintf("%s is unreadable (%v) — cannot prove an answer path exists", path, err)
	}
	value, err := decodeJSON(data)
	if err != nil {
		return "", "", fmt.Sprintf("%s is unreadable (%v) — cannot prove an answer path exists", path, err)
	}
	obj, ok := value.(map[string]any)
	if !ok {
		return "", "", fmt.Sprintf(
			"%s is not a JSON object (%s) — cannot read subject/branch", path, jsonTypeName(value))
	}
	sub, subOK := obj["subject"].(string)
	br, brOK := obj["branch"].(string)
	if !subOK || !brOK || sub == "" || br == "" {
		return "", "", fmt.Sprintf(
			"%s carries no subject/branch (%s/%s) — cannot name the loop to check",
			path, jsonTypeName(obj["subject"]), jsonTypeName(obj["branch"]))
	}
	return sub, br, ""
}

// LivenessState returns the subject's manager-liveness state word, or a reason.
// period is the observed cadence from the same line; hasPeriod is false when the
// line does not say.
func LivenessState(subject, branch string) (state, reason string, period int, hasPeriod bool) {
	stdout, stderr, code, err := execLiveness(subject, branch)
	if err != nil {
		return "", fmt.Sprintf("manager-liveness could not run (%v)", err), 0, false
	}
	if code != 0 {
		msg := strings.TrimSpace(stderr)
		if msg == "" {
			msg = strings.TrimSpace(stdout)
		}
		if len(msg) > 200 {
			msg = msg[:200]
		}
		return "", fmt.Sprintf("manager-liveness --state exited %d: %s", code, msg), 0, false
	}
	first := strings.TrimSpace(stdout)
	if i := strings.IndexByte(first, '\n'); i >= 0 {
		first = first[:i]
	}
	if first == "" {
		return "", "manager-liveness --state printed nothing", 0, false
	}
	state = strings.TrimSpace(strings.SplitN(first, "\t", 2)[0])
	p, ok := LivenessPeriod(first)
	return state, "", p, ok
}

// defaultExecLiveness runs the Go `manager-liveness --state` subcommand.
func defaultExecLiveness(subject, branch string) (string, string, int, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, claudeWrapper(),
		"manager-liveness", "--state", "--subject", subject, "--branch", branch)
	var stdout, stderr strings.Builder
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	err := cmd.Run()
	if err != nil {
		if exitErr, ok := err.(*exec.ExitError); ok {
			return stdout.String(), stderr.String(), exitErr.ExitCode(), nil
		}
		return stdout.String(), stderr.String(), -1, err
	}
	return stdout.String(), stderr.String(), 0, nil
}

// LivenessPeriod reads the observed period in seconds from a `--state` line.
func LivenessPeriod(line string) (int, bool) {
	m := periodPattern.FindStringSubmatch(line)
	if m == nil {
		return 0, false
	}
	n, err := strconv.Atoi(m[1])
	if err != nil {
		return 0, false
	}
	return n, true
}

// ReachAgeSeconds is the age of a reach record, or false when its timestamp does
// not parse. A negative age is clamped to 0, because a clock ahead of this host
// would otherwise print `-3s` and read as a probe bug.
func ReachAgeSeconds(ts string) (float64, bool) {
	return ReachAgeSecondsAt(ts, nowFunc())
}

// ReachAgeSecondsAt is ReachAgeSeconds against an explicit clock.
func ReachAgeSecondsAt(ts string, now time.Time) (float64, bool) {
	when, ok := parseTimestamp(ts)
	if !ok {
		return 0, false
	}
	age := now.Sub(when).Seconds()
	if age < 0 {
		age = 0
	}
	return age, true
}

// parseTimestamp accepts the ISO shapes the Python's fromisoformat accepts for
// these records. A naive timestamp is taken as UTC.
func parseTimestamp(ts string) (time.Time, bool) {
	s := strings.Replace(ts, "Z", "+00:00", 1)
	layouts := []string{
		time.RFC3339Nano,
		"2006-01-02T15:04:05.999999999",
		"2006-01-02T15:04:05",
		"2006-01-02 15:04:05.999999999",
		"2006-01-02 15:04:05",
	}
	for _, layout := range layouts {
		if t, err := time.Parse(layout, s); err == nil {
			return t, true
		}
	}
	return time.Time{}, false
}

// ReachAllowedAge is the reach window for a loop ticking at period. A non-positive
// or unknown period falls back to the default.
func ReachAllowedAge(period int) int {
	if period <= 0 {
		period = reachDefaultPeriod
	}
	return 2*period + reachSlack
}

// ReachReport renders this session's answer-route reaches. ALWAYS a string: every
// leg is `present(<outcome>,<age>)`, `absent` or `broken(<reason>)`, so a caller
// can branch on all three and never read an unreadable leg as a fresh one.
func ReachReport(sessionID string) string {
	return ReachReportAt(sessionID, nowFunc())
}

// ReachReportAt is ReachReport against an explicit clock.
func ReachReportAt(sessionID string, now time.Time) string {
	parts := make([]string, 0, len(reachLegs))
	for _, leg := range reachLegs {
		path := filepath.Join(reachDir(), sessionID+"."+leg+".json")
		data, err := os.ReadFile(path)
		if err != nil {
			if os.IsNotExist(err) {
				parts = append(parts, leg+"=absent")
				continue
			}
			parts = append(parts, fmt.Sprintf("%s=broken(%v)", leg, err))
			continue
		}
		value, err := decodeJSON(data)
		if err != nil {
			parts = append(parts, fmt.Sprintf("%s=broken(%v)", leg, err))
			continue
		}
		obj, ok := value.(map[string]any)
		if !ok {
			parts = append(parts, leg+"=broken(no string ts)")
			continue
		}
		ts, ok := obj["ts"].(string)
		if !ok {
			parts = append(parts, leg+"=broken(no string ts)")
			continue
		}
		age, ok := ReachAgeSecondsAt(ts, now)
		ageText := "unknown-age"
		if ok {
			ageText = strconv.Itoa(int(age)) + "s"
		}
		outcome := "no-outcome"
		if o, ok := obj["outcome"].(string); ok && o != "" {
			outcome = o
		}
		parts = append(parts, fmt.Sprintf("%s=present(%s,%s)", leg, outcome, ageText))
	}
	return strings.Join(parts, " ")
}

// ReachVerdict is (ok, reason) for the WRAPPER leg only. The `mcp` leg is
// reported, never gated: the origin case was measured on the wrapper route, and
// gating on mcp as well would refuse a manager for a route it may never use.
func ReachVerdict(sessionID string, allowed int) (bool, string) {
	return ReachVerdictAt(sessionID, allowed, nowFunc())
}

// ReachVerdictAt is ReachVerdict against an explicit clock.
func ReachVerdictAt(sessionID string, allowed int, now time.Time) (bool, string) {
	path := filepath.Join(reachDir(), sessionID+".wrapper.json")
	data, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return false, "it carries no wrapper reach record"
		}
		return false, fmt.Sprintf("its wrapper reach record is unreadable (%v)", err)
	}
	value, err := decodeJSON(data)
	if err != nil {
		return false, fmt.Sprintf("its wrapper reach record is unreadable (%v)", err)
	}
	obj, ok := value.(map[string]any)
	if !ok {
		return false, "its wrapper reach record has no string ts"
	}
	ts, ok := obj["ts"].(string)
	if !ok {
		return false, "its wrapper reach record has no string ts"
	}
	age, ok := ReachAgeSecondsAt(ts, now)
	if !ok {
		return false, "its wrapper reach record's timestamp does not parse"
	}
	if age > float64(allowed) {
		return false, fmt.Sprintf("its wrapper reach is %ds old, past the %ds window", int(age), allowed)
	}
	return true, ""
}

// Check is (ok, subject, branch, detail) — never panics.
func Check(sessionID string) (bool, string, string, string) {
	return CheckAt(sessionID, nowFunc())
}

// CheckAt is Check against an explicit clock.
func CheckAt(sessionID string, now time.Time) (bool, string, string, string) {
	subject, branch, reason := Registration(sessionID)
	if reason != "" {
		return false, "", "", reason
	}
	state, reason, period, hasPeriod := livenessStateFn(subject, branch)
	if reason != "" {
		return false, subject, branch, reason
	}
	// WORKING passes as OK did: the session is live and mid-turn, so it is present
	// to answer a park.
	if state != "OK" && state != "WORKING" {
		if state == "IDLE" {
			return false, subject, branch, fmt.Sprintf(
				"this session's manager loop on %s '%s' reads IDLE, not OK — "+
					"the record shows no round and no work (its work signal, the manager "+
					"transcript's age, has not moved), so nothing here is producing work to "+
					"answer a headless worker's parked prompt", branch, subject)
		}
		return false, subject, branch, fmt.Sprintf(
			"this session's manager loop on %s '%s' reads %s, not OK — "+
				"nothing is armed to answer a headless worker's parked prompt", branch, subject, state)
	}
	reach := ReachReportAt(sessionID, now)
	if !hasPeriod {
		period = 0
	}
	allowed := ReachAllowedAge(period)
	verdict, reason := ReachVerdictAt(sessionID, allowed, now)
	if !verdict {
		return false, subject, branch, fmt.Sprintf(
			"this session's manager loop on %s '%s' reads OK, but %s — "+
				"the answer route has not been shown to return 404/409 within %ds. "+
				"Arming the loop writes the reach: `claude-wrapper manager-liveness --arm` "+
				"runs a sentinel probe and records it when the route answers 404/409. "+
				"reach: %s", branch, subject, reason, allowed, reach)
	}
	return true, subject, branch, fmt.Sprintf(
		"%s '%s' loop is OK; reach: %s (wrapper required, mcp reported only)", branch, subject, reach)
}

// decodeJSON decodes with UseNumber so a type name matches the Python's int/float
// split.
func decodeJSON(data []byte) (any, error) {
	dec := json.NewDecoder(strings.NewReader(string(data)))
	dec.UseNumber()
	var value any
	if err := dec.Decode(&value); err != nil {
		return nil, err
	}
	return value, nil
}

// jsonTypeName names a decoded JSON value the way Python's type(...).__name__ does
// for the shapes these files carry.
func jsonTypeName(value any) string {
	switch v := value.(type) {
	case nil:
		return "NoneType"
	case string:
		return "str"
	case bool:
		return "bool"
	case json.Number:
		if strings.ContainsAny(v.String(), ".eE") {
			return "float"
		}
		return "int"
	case []any:
		return "list"
	case map[string]any:
		return "dict"
	default:
		return fmt.Sprintf("%T", value)
	}
}

// pyRepr renders a string the way Python's repr does for the ids these messages
// carry: single quotes, with backslash and control characters escaped.
func pyRepr(s string) string {
	var b strings.Builder
	b.WriteByte('\'')
	for _, r := range s {
		switch r {
		case '\\':
			b.WriteString(`\\`)
		case '\'':
			b.WriteString(`\'`)
		case '\n':
			b.WriteString(`\n`)
		case '\r':
			b.WriteString(`\r`)
		case '\t':
			b.WriteString(`\t`)
		default:
			if r < 0x20 || r == 0x7f {
				fmt.Fprintf(&b, `\x%02x`, r)
			} else {
				b.WriteRune(r)
			}
		}
	}
	b.WriteByte('\'')
	return b.String()
}
