// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/bborbe/claude-supervisor/pkg/statehome"
	"github.com/bborbe/claude-supervisor/pkg/transportreadcheck"
)

// `claude-wrapper stop-probe` — read-only state probe for `/supervisor:stop`, the Go home
// of `scripts/stop-probe.py`. Four reads and nothing else: the session's registration, the
// sweep-gate loop processes (plus the launchd-hosted gate's heartbeat), the tick file and
// ledger, and the session's open-items ledger.
func init() {
	registerSubcommand("stop-probe", func(argv []string) int {
		return runStopProbe(argv, os.Stdout, os.Stderr)
	})
	transportreadcheck.RegisterSite(transportreadcheck.Site{
		Name:  "stop-probe.gateProcesses",
		Probe: probeStopProbeGateProcesses,
	})
}

// probeStopProbeGateProcesses drives stopProbeGateProcesses into the three states through
// the stopProbeExec seam: a failed `ps` must stay (nil, false), never an empty list.
func probeStopProbeGateProcesses(
	ctx context.Context, state transportreadcheck.State,
) (any, bool) {
	original := stopProbeExec
	defer func() { stopProbeExec = original }()
	switch state {
	case transportreadcheck.Broken:
		stopProbeExec = func(context.Context, time.Duration, string, ...string) (string, int, bool) {
			return "", 0, false
		}
	case transportreadcheck.HealthyEmpty:
		stopProbeExec = func(context.Context, time.Duration, string, ...string) (string, int, bool) {
			return "", 0, true
		}
	default:
		stopProbeExec = func(context.Context, time.Duration, string, ...string) (string, int, bool) {
			return "101 00:01 python3 sweep-gate.py\n", 0, true
		}
	}
	rows, ok := stopProbeGateProcesses(ctx)
	if !ok {
		return nil, true
	}
	return rows, false
}

// Stop-probe constants, mirrored from the Python script.
var stopProbeInterpreters = map[string]bool{
	"bash": true, "sh": true, "zsh": true, "dash": true, "python": true, "python3": true,
}

var stopProbeGateScripts = map[string]bool{
	"sweep-gate.py": true, "sweep-gate-ledger-loop.sh": true,
}

const (
	stopProbeLaunchdLabel    = "com.bborbe.sweep-gate-notify"
	stopProbeDefaultInterval = 900
)

// stopProbeNow is the clock, a package variable so a spec can pin the ages.
var stopProbeNow = time.Now

// stopProbeExec runs one command and returns stdout, the exit code, and whether it ran.
// A package variable so a spec can drive the ps/launchctl reads without them.
var stopProbeExec = func(
	ctx context.Context, timeout time.Duration, name string, args ...string,
) (string, int, bool) {
	cmdCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	out, err := exec.CommandContext(cmdCtx, name, args...).Output()
	if cmdCtx.Err() != nil {
		// A deadline or cancel kill is not an answer: the Python original treats
		// TimeoutExpired as a failed read (None), never as empty output.
		return "", 0, false
	}
	if err == nil {
		return string(out), 0, true
	}
	if exitErr, ok := err.(*exec.ExitError); ok {
		return string(out), exitErr.ExitCode(), true
	}
	return "", 0, false
}

// stopProbeStateDir resolves the state root: STOP_PROBE_STATE_DIR, else ~/.claude/state.
func stopProbeStateDir() string {
	if override := os.Getenv("STOP_PROBE_STATE_DIR"); override != "" {
		return expandHome(override)
	}
	return expandHome("~/.claude/state")
}

// stopProbeSlug mirrors the Python `slug()` — lowercase, non-alphanumeric runs to `-`,
// trimmed.
var stopProbeSlugRe = regexp.MustCompile(`[^a-z0-9]+`)

func stopProbeSlug(topic string) string {
	return strings.Trim(stopProbeSlugRe.ReplaceAllString(strings.ToLower(topic), "-"), "-")
}

// stopProbeGateLoopDir is the gate-loop tree: the attention-controller notify job owns it,
// or MANAGER_GATE_LOOP_STATE_DIR when set.
func stopProbeGateLoopDir() string {
	if override := os.Getenv("MANAGER_GATE_LOOP_STATE_DIR"); override != "" {
		return expandHome(override)
	}
	return expandHome("~/Library/Application Support/attention-controller/sweep-gate-loop")
}

// stopProbeGateFile is `<gate-loop>/<vault>/<subject>.<ext>`, or "" when either is
// unresolved. The vault is lowercased; a partial join is never rendered.
func stopProbeGateFile(vault, subject, ext string) string {
	if vault == "" || subject == "" {
		return ""
	}
	return filepath.Join(stopProbeGateLoopDir(), strings.ToLower(vault),
		stopProbeSlug(subject)+"."+ext)
}

// stopProbeOpenItemsDir is the open-items ledger directory: SUPERVISOR_OPEN_ITEMS_DIR,
// else this service's own state root. The legacy root is read only when the default
// moved dir is in use and the moved ledger does not exist.
func stopProbeOpenItemsDir() (string, bool) {
	if override := os.Getenv("SUPERVISOR_OPEN_ITEMS_DIR"); override != "" {
		return expandHome(override), false
	}
	return statehome.ServiceStateDir("open-items"), true
}

// stopProbeLedgerPath resolves one session's open-items ledger with the pre-move fallback.
func stopProbeLedgerPath(sid string) string {
	dir, isDefault := stopProbeOpenItemsDir()
	ledger := filepath.Join(dir, sid+".json")
	if isDefault {
		if _, err := os.Stat(ledger); os.IsNotExist(err) {
			legacy := expandHome("~/.claude/state/open-items/" + sid + ".json")
			if _, lerr := os.Stat(legacy); lerr == nil {
				return legacy
			}
		}
	}
	return ledger
}

// stopProbeReadJSON reads one JSON object; an unreadable or invalid file is an empty map.
func stopProbeReadJSON(path string) map[string]any {
	raw, err := os.ReadFile(path)
	if err != nil {
		return map[string]any{}
	}
	var data map[string]any
	if err := json.Unmarshal(raw, &data); err != nil || data == nil {
		return map[string]any{}
	}
	return data
}

// stopProbeGateRow is one live sweep-gate loop process.
type stopProbeGateRow struct {
	PID     string
	Elapsed string
	Command string
}

// stopProbeGateProcesses returns (rows, ok). ok=false is `ps` unreadable — NEVER an empty
// slice, which would read as "no gate loop is armed".
func stopProbeGateProcesses(ctx context.Context) ([]stopProbeGateRow, bool) {
	stdout, _, ok := stopProbeExec(ctx, 15*time.Second, "ps", "-eo", "pid=,etime=,command=")
	if !ok {
		return nil, false
	}
	rows := []stopProbeGateRow{}
	for _, line := range strings.Split(stdout, "\n") {
		fields := strings.Fields(line)
		if len(fields) < 3 {
			continue
		}
		pid, elapsed := fields[0], fields[1]
		command := strings.TrimSpace(strings.Join(fields[2:], " "))
		tokens := strings.Fields(command)
		if len(tokens) < 2 {
			continue
		}
		if !stopProbeInterpreters[filepath.Base(tokens[0])] {
			continue
		}
		if !stopProbeGateScripts[filepath.Base(tokens[1])] {
			continue
		}
		rows = append(rows, stopProbeGateRow{PID: pid, Elapsed: elapsed, Command: command})
	}
	return rows, true
}

// stopProbeLaunchdLoaded reports whether the launchd gate job is loaded.
func stopProbeLaunchdLoaded(ctx context.Context, label string) bool {
	_, code, ok := stopProbeExec(ctx, 15*time.Second, "launchctl", "print",
		fmt.Sprintf("gui/%d/%s", os.Getuid(), label))
	return ok && code == 0
}

// stopProbeLaunchdInterval reads the job's StartInterval from its plist, defaulting to 900.
var stopProbeStartIntervalRe = regexp.MustCompile(
	`(?s)<key>StartInterval</key>\s*<integer>\s*(\d+)\s*</integer>`)

func stopProbeLaunchdInterval(plistPath string) int {
	raw, err := os.ReadFile(plistPath)
	if err != nil {
		return stopProbeDefaultInterval
	}
	match := stopProbeStartIntervalRe.FindSubmatch(raw)
	if match == nil {
		return stopProbeDefaultInterval
	}
	interval, err := strconv.Atoi(string(match[1]))
	if err != nil || interval <= 0 {
		return stopProbeDefaultInterval
	}
	return interval
}

// stopProbeHeartbeatAge returns the seconds since the heartbeat's epoch, or nil.
func stopProbeHeartbeatAge(path string, now time.Time) *int64 {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil
	}
	fields := strings.Fields(string(raw))
	if len(fields) == 0 {
		return nil
	}
	epoch, err := strconv.ParseInt(fields[0], 10, 64)
	if err != nil {
		return nil
	}
	age := now.Unix() - epoch
	return &age
}

// stopProbeLaunchdGate returns (present, detail) for the launchd-hosted gate.
func stopProbeLaunchdGate(loaded bool, age *int64, interval int, heartbeatPath string) (bool, string) {
	limit := 2 * interval
	if !loaded {
		return false, fmt.Sprintf("launchd %s not loaded", stopProbeLaunchdLabel)
	}
	if heartbeatPath == "" {
		return false, fmt.Sprintf("launchd %s loaded, heartbeat UNRESOLVED — no subject record",
			stopProbeLaunchdLabel)
	}
	if age == nil {
		return false, fmt.Sprintf("launchd %s loaded, heartbeat MISSING %s",
			stopProbeLaunchdLabel, heartbeatPath)
	}
	if *age > int64(limit) {
		return false, fmt.Sprintf("launchd %s loaded, heartbeat STALE %ds > %ds",
			stopProbeLaunchdLabel, *age, limit)
	}
	return true, fmt.Sprintf("launchd %s loaded, heartbeat %ds ago (limit %ds)",
		stopProbeLaunchdLabel, *age, limit)
}

// stopProbeFileMtime returns the file's mtime, or nil when it cannot be stat'd.
func stopProbeFileMtime(path string) *time.Time {
	info, err := os.Stat(path)
	if err != nil {
		return nil
	}
	mtime := info.ModTime()
	return &mtime
}

// stopProbeLastLine returns the file's last non-blank line, or "".
func stopProbeLastLine(path string) string {
	raw, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	last := ""
	for _, line := range strings.Split(string(raw), "\n") {
		if strings.TrimSpace(line) != "" {
			last = strings.TrimRight(line, "\r")
		}
	}
	return last
}

// runStopProbe is `stop-probe [--session <sid>]`.
func runStopProbe(argv []string, out, errOut io.Writer) int {
	fs := flag.NewFlagSet("stop-probe", flag.ContinueOnError)
	fs.SetOutput(errOut)
	sessionDefault := os.Getenv("CLAUDE_CODE_SESSION_ID")
	session := fs.String("session", sessionDefault,
		"session id (default: $CLAUDE_CODE_SESSION_ID)")
	if err := fs.Parse(argv); err != nil {
		return 2
	}
	sid := *session
	state := stopProbeStateDir()
	now := stopProbeNow()
	ctx := context.Background()

	st := map[string]any{}
	if sid != "" {
		st = stopProbeReadJSON(filepath.Join(state, "worker-manager", sid+".json"))
	}
	subject := stopProbeString(st["subject"])
	vault := stopProbeString(st["vault"])
	branch := stopProbeString(st["branch"])

	sid8 := sid
	if len(sid8) > 8 {
		sid8 = sid8[:8]
	}
	if sid8 == "" {
		sid8 = "(unknown)"
	}
	fmt.Fprintf(out, "session  %s\n", sid8)
	subjectLabel := subject
	if subjectLabel == "" {
		subjectLabel = "(none recorded)"
	}
	branchLabel := branch
	if branchLabel == "" {
		branchLabel = "—"
	}
	vaultLabel := vault
	if vaultLabel == "" {
		vaultLabel = "—"
	}
	fmt.Fprintf(out, "subject  %s (%s, %s)\n", subjectLabel, branchLabel, vaultLabel)
	if subject == "" {
		fmt.Fprintln(out,
			"         ⚠️ no registration for this session — the caller passes the subject "+
				"this session manages to `manager-liveness --stop --topic` and never skips "+
				"the marker (commands/stop.md step 2b)")
	}

	rows, rowsOK := stopProbeGateProcesses(ctx)
	if !rowsOK {
		fmt.Fprintln(out,
			"gate     ⚠️ `ps` unreadable — the sweep-gate loop could not be checked. "+
				"This is not a report that none is armed.")
	} else {
		for _, row := range rows {
			fmt.Fprintf(out, "gate     pid %s  up %s  %s\n", row.PID, row.Elapsed, row.Command)
		}
	}

	heartbeat := stopProbeGateFile(vault, subject, "heartbeat")
	plist := expandHome("~/Library/LaunchAgents/" + stopProbeLaunchdLabel + ".plist")
	present, detail := stopProbeLaunchdGate(
		stopProbeLaunchdLoaded(ctx, stopProbeLaunchdLabel),
		stopProbeHeartbeatAge(heartbeat, now),
		stopProbeLaunchdInterval(plist),
		heartbeat,
	)
	if present || (rowsOK && len(rows) == 0) {
		fmt.Fprintf(out, "gate     %s\n", detail)
	}
	if rowsOK && len(rows) == 0 && !present {
		fmt.Fprintln(out, "gate     NONE — no sweep-gate loop found; it may never have been armed")
	}

	tick := stopProbeGateFile(vault, subject, "tick.txt")
	if mtime := stopProbeFileMtime(tick); mtime != nil {
		stamp := mtime.Local().Format("2006-01-02T15:04:05")
		fmt.Fprintf(out, "tick     %s  %s  (%ds ago)\n", tick, stamp, int(now.Sub(*mtime).Seconds()))
	} else {
		fmt.Fprintln(out, strings.TrimRight("tick     ABSENT "+tick, " "))
	}

	gateledger := stopProbeGateFile(vault, subject, "ledger.txt")
	if gmtime := stopProbeFileMtime(gateledger); gmtime != nil {
		fmt.Fprintf(out, "gateledger %s  %s  (%ds ago)\n",
			gateledger, stopProbeLastLine(gateledger), int(now.Sub(*gmtime).Seconds()))
	} else {
		fmt.Fprintln(out, strings.TrimRight("gateledger ABSENT "+gateledger, " "))
	}

	ledger := stopProbeLedgerPath(sid)
	items, _ := stopProbeReadJSON(ledger)["items"].([]any)
	opened := 0
	for _, item := range items {
		if record, ok := item.(map[string]any); ok && stopProbeString(record["state"]) == "open" {
			opened++
		}
	}
	fmt.Fprintf(out, "ledger   %s  open %d of %d\n", ledger, opened, len(items))
	return 0
}

// stopProbeString renders a JSON scalar as the Python's f-string would; absent is "".
func stopProbeString(value any) string {
	switch typed := value.(type) {
	case string:
		return typed
	case nil:
		return ""
	case float64:
		if typed == float64(int64(typed)) {
			return strconv.FormatInt(int64(typed), 10)
		}
		return strconv.FormatFloat(typed, 'f', -1, 64)
	case bool:
		if typed {
			return "True"
		}
		return "False"
	}
	return fmt.Sprintf("%v", value)
}
