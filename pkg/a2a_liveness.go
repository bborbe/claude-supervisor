// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os/exec"
	"regexp"
	"strings"
	"time"

	"github.com/bborbe/errors"
)

// This is a port of claude-supervisor's `scripts/a2a-liveness.py`: is a remote
// (docker/k8s) worker's row LIVE, FINISHED or ORPHANED? One instrument, one answer.
//
// The sweep's liveness verdict for a remote row already exists and this port does not
// replace it: the attention store's session-heartbeat endpoint carries remote workers,
// so a liveness probe answers LIVE for a live one. What that instrument cannot answer is
// the NOT-LIVE case — a deliberately stopped remote worker and a dead one both read
// `ABSENT`, so the sweep sees an ended worker as an unowned `in_progress` row and the
// drive leg's recovery path would stop+recreate it, resurrecting work someone ended on
// purpose and burning a fleet slot.
//
// This supplies the missing discriminator: the stop the supervisor recorded when
// `stop_agent` ran, read from the ledger the attention store already serves.
//
// ⚠️ **UNVERIFIED is a fourth answer, not a flavour of ORPHAN.** An unreadable ledger, a
// non-array body, or a liveness probe that could not run means the question was not
// answered — and a caller that folds that into "orphan" turns a store outage into
// permission to stop+recreate a live worker.
//
// ⚠️ **ORPHAN is licensed only by a READABLE ledger with no stop recorded AND a liveness
// probe that positively reported every id not-live.** Nothing else may reach it.
//
// ⚠️ **NOT-REMOTE is not a failure.** A row whose target is not docker/k8s is not this
// rule's business, and the local classification stands unchanged.
//
// ⚠️ **The liveness half and the id reader are REUSED, never re-derived.** The port
// shells out to the same `session-ids.py` and `session-liveness.py` the Python did, so
// there is one definition of "is this id live" in the fleet. Both move in-process when
// those two have Go homes.

const (
	// A2ALivenessEndpointDefault is the store's base URL when neither `--endpoint` nor
	// `$ATTENTION_STORE_URL` names one.
	A2ALivenessEndpointDefault = "http://localhost:18080"
	// A2ALivenessLedgerPath is the route the ledger is served on.
	A2ALivenessLedgerPath = "/api/1.0/session-ledger"
	// A2ALivenessTimeout bounds one read and one probe, as the Python's 10 s did.
	A2ALivenessTimeout = 10 * time.Second

	// A2ALivenessStopField is the field `stop_agent` writes. Named here once; the
	// reader and the writer must agree.
	A2ALivenessStopField = "stopped_at"
	// a2aLivenessProbeLive and a2aLivenessProbeAbsent mirror `session-liveness.py`'s
	// own codes, so a change there fails here rather than silently re-mapping.
	a2aLivenessProbeLive   = 0
	a2aLivenessProbeAbsent = 1
)

// A2ALivenessVerdict is the answer for one task's remote row.
type A2ALivenessVerdict string

const (
	// A2ALivenessLive is a live remote worker.
	A2ALivenessLive A2ALivenessVerdict = "LIVE"
	// A2ALivenessFinished is a remote worker a stop record names — ended on purpose.
	A2ALivenessFinished A2ALivenessVerdict = "FINISHED"
	// A2ALivenessOrphan is a readable ledger with no stop and every id positively
	// not-live.
	A2ALivenessOrphan A2ALivenessVerdict = "ORPHAN"
	// A2ALivenessUnverified is the question not answered.
	A2ALivenessUnverified A2ALivenessVerdict = "UNVERIFIED"
	// A2ALivenessNotRemote is a row that is not this rule's business.
	A2ALivenessNotRemote A2ALivenessVerdict = "NOT-REMOTE"
)

// a2aLivenessExitCodes is the verdict → exit-code collection, so a caller reads a token
// rather than a magic number and an unknown verdict cannot invent a code.
var a2aLivenessExitCodes = map[A2ALivenessVerdict]int{
	A2ALivenessLive:       0,
	A2ALivenessFinished:   1,
	A2ALivenessOrphan:     2,
	A2ALivenessUnverified: 3,
	A2ALivenessNotRemote:  4,
}

// String renders the verdict as the token the caller prints.
func (v A2ALivenessVerdict) String() string { return string(v) }

// a2aLivenessRemoteTargets are the A2A spawn targets. A row carrying one of these is
// the row this rule owns.
var a2aLivenessRemoteTargets = map[string]bool{"docker": true, "k8s": true}

// An ISO-8601 stamp, date-only or with a time. Deliberately loose on the time half —
// the writer's format is the writer's business — and strict enough that a bool, a
// number or a dict is refused rather than read as a stamp.
var a2aLivenessStampRe = regexp.MustCompile(
	`^\d{4}-\d{2}-\d{2}([T ]\d{2}:\d{2}(:\d{2}(\.\d+)?)?(Z|[+-]\d{2}:?\d{2})?)?$`,
)

// A2ALivenessProbes are the three instruments, injected so the decision can be tested
// without a live store or a Python interpreter.
type A2ALivenessProbes struct {
	// SessionIDs reads the task's whole id set.
	SessionIDs func(ctx context.Context, taskFile string) ([]string, bool)
	// Liveness answers one id's probe exit code.
	Liveness func(ctx context.Context, sessionID string) (int, bool)
	// Ledger reads every ledger row.
	Ledger func(ctx context.Context, endpoint string) ([]map[string]interface{}, bool)
}

// A2ALivenessConfig is one resolution's inputs.
type A2ALivenessConfig struct {
	// TaskFile is the task whose row to resolve.
	TaskFile string
	// Endpoint is `--endpoint`; empty falls through to EndpointEnv, then
	// A2ALivenessEndpointDefault.
	Endpoint string
	// EndpointEnv is the caller's read of `$ATTENTION_STORE_URL`. It is passed in
	// rather than looked up so the decision layer has no process-environment
	// dependency a test cannot set per case.
	EndpointEnv string
	// ScriptsDir holds `session-ids.py` and `session-liveness.py`; empty uses the
	// deployed marketplace clone.
	ScriptsDir string
	// Probes override the live instruments; empty builds the default wiring.
	Probes A2ALivenessProbes
}

// RunA2ALiveness resolves one task's remote row and returns the process exit code.
func RunA2ALiveness(
	ctx context.Context,
	cfg A2ALivenessConfig,
	stdout io.Writer,
	stderr io.Writer,
) int {
	probes := cfg.Probes
	if probes.SessionIDs == nil || probes.Liveness == nil || probes.Ledger == nil {
		defaults := a2aLivenessDefaultProbes(cfg.ScriptsDir)
		if probes.SessionIDs == nil {
			probes.SessionIDs = defaults.SessionIDs
		}
		if probes.Liveness == nil {
			probes.Liveness = defaults.Liveness
		}
		if probes.Ledger == nil {
			probes.Ledger = defaults.Ledger
		}
	}

	ids, ok := probes.SessionIDs(ctx, cfg.TaskFile)
	if !ok || len(ids) == 0 {
		fmt.Fprintf(stdout, "%s — no session id could be read from %s\n",
			A2ALivenessUnverified, cfg.TaskFile)
		return a2aLivenessExitCodes[A2ALivenessUnverified]
	}

	rows, readable := probes.Ledger(ctx, A2ALivenessEndpoint(cfg.Endpoint, cfg.EndpointEnv))
	var ledger []map[string]interface{}
	if readable {
		ledger = rows
	}
	liveness := make(map[string]interface{}, len(ids))
	for _, id := range ids {
		code, probed := probes.Liveness(ctx, id)
		if probed {
			liveness[id] = code
			continue
		}
		liveness[id] = nil
	}

	result := A2ALivenessDecide(ledger, readable, ids, liveness)
	fmt.Fprintf(stdout, "%s — %s\n", result, cfg.TaskFile)
	return A2ALivenessExitCode(result)
}

// A2ALivenessEndpoint resolves the store's base URL, the way every other reader in this
// plugin resolves it.
//
// ⚠️ **The environment value is an argument, not a lookup.** Reading `$ATTENTION_STORE_URL`
// here would put a process-environment dependency in the decision layer, where a test
// cannot set it per case; the caller (the flag wiring) owns that read.
func A2ALivenessEndpoint(explicit string, envValue string) string {
	if explicit != "" {
		return strings.TrimRight(explicit, "/")
	}
	if envValue != "" {
		return strings.TrimRight(envValue, "/")
	}
	return A2ALivenessEndpointDefault
}

// A2ALivenessExitCode maps a verdict to its exit code.
func A2ALivenessExitCode(verdict A2ALivenessVerdict) int {
	if code, ok := a2aLivenessExitCodes[verdict]; ok {
		return code
	}
	return a2aLivenessExitCodes[A2ALivenessUnverified]
}

// A2ALivenessParseLedgerRows returns the ledger's rows, or ok=false when the read did
// not run.
//
// ⚠️ `false` is "could not read it" and is never folded into an empty slice. An empty
// list is a positive claim that the fleet has spawned nothing; a body that is not an
// array is the store answering a different question.
func A2ALivenessParseLedgerRows(body []byte) ([]map[string]interface{}, bool) {
	var parsed interface{}
	if err := json.Unmarshal(body, &parsed); err != nil {
		return nil, false
	}
	list, ok := parsed.([]interface{})
	if !ok {
		return nil, false
	}
	rows := make([]map[string]interface{}, 0, len(list))
	for _, entry := range list {
		if row, ok := entry.(map[string]interface{}); ok {
			rows = append(rows, row)
		}
	}
	return rows, true
}

// A2ALivenessRemoteRows returns the ledger rows matching this task's ids that name a
// docker/k8s target.
func A2ALivenessRemoteRows(rows []map[string]interface{}, ids []string) []map[string]interface{} {
	wanted := make(map[string]bool, len(ids))
	for _, id := range ids {
		wanted[id] = true
	}
	out := make([]map[string]interface{}, 0)
	for _, row := range rows {
		sessionID, _ := row["session_id"].(string)
		if !wanted[sessionID] {
			continue
		}
		target, _ := row["target"].(string)
		if !a2aLivenessRemoteTargets[target] {
			continue
		}
		out = append(out, row)
	}
	return out
}

// A2ALivenessStoppedState is `stopped` / `none` / `malformed` for one ledger row, from
// the row's own `stopped_at`.
//
// ⚠️ **A malformed stamp is refused rather than read as a stop.** `true`, `0` and `{}`
// are all truthy-or-present, and reading any of them as "deliberately stopped" is the
// direction that reports a dead worker as finished and suppresses its recovery.
func A2ALivenessStoppedState(row map[string]interface{}) string {
	value, present := row[A2ALivenessStopField]
	if !present {
		return "none"
	}
	if value == nil {
		return "none"
	}
	text, isString := value.(string)
	if !isString {
		return "malformed"
	}
	if text == "" {
		return "none"
	}
	// Python's `$` matches at the end of the text or just before a FINAL newline, and
	// Go's matches only at the end. Trim exactly one to keep the two agreeing.
	candidate := text
	if strings.HasSuffix(candidate, "\n") {
		candidate = candidate[:len(candidate)-1]
	}
	if !a2aLivenessStampRe.MatchString(candidate) {
		return "malformed"
	}
	return "stopped"
}

// A2ALivenessVerdict is the verdict for one task's row, from the ledger and the per-id
// liveness codes.
//
// `liveness` maps id -> exit code, or nil when that probe could not run.
//
// ⚠️ **The decision order is the whole of the safety argument, and each step is placed
// by the direction it fails in.** LIVE is checked FIRST: a stop record is durable, so a
// task stopped and later re-spawned carries a stale stop beside a live new worker, and
// letting the stop win would report a running task as finished. The stop is then checked
// BEFORE orphan, because ORPHAN is the one verdict that authorises stop+recreate —
// reading a deliberately stopped worker as an orphan resurrects work someone ended on
// purpose. Every remaining path fails to UNVERIFIED, never to ORPHAN.
func A2ALivenessDecide(
	rows []map[string]interface{},
	readable bool,
	ids []string,
	liveness map[string]interface{},
) A2ALivenessVerdict {
	if !readable || len(ids) == 0 {
		return A2ALivenessUnverified
	}

	remote := A2ALivenessRemoteRows(rows, ids)
	if len(remote) == 0 {
		return A2ALivenessNotRemote
	}

	codes := make([]interface{}, 0, len(ids))
	for _, id := range ids {
		code := liveness[id]
		if code == nil {
			return A2ALivenessUnverified
		}
		if _, ok := a2aLivenessCode(code); !ok {
			return A2ALivenessUnverified
		}
		codes = append(codes, code)
	}
	for _, code := range codes {
		if a2aLivenessIsCode(code, a2aLivenessProbeLive) {
			return A2ALivenessLive
		}
	}

	stopped := false
	for _, row := range remote {
		switch A2ALivenessStoppedState(row) {
		case "malformed":
			return A2ALivenessUnverified
		case "stopped":
			stopped = true
		}
	}
	if stopped {
		return A2ALivenessFinished
	}

	for _, code := range codes {
		if !a2aLivenessIsCode(code, a2aLivenessProbeAbsent) {
			// UNKNOWN (2) / AMBIGUOUS (3) / MALFORMED (4) — the probe ran but did not
			// answer not-live, and an unreadable source cannot prove a worker dead.
			return A2ALivenessUnverified
		}
	}
	return A2ALivenessOrphan
}

// a2aLivenessCode reads one liveness code from the several shapes it arrives in: an int
// from the live probe, a float64 from a JSON fixture.
func a2aLivenessCode(value interface{}) (int, bool) {
	switch typed := value.(type) {
	case int:
		return typed, true
	case int64:
		return int(typed), true
	case float64:
		return int(typed), true
	default:
		return 0, false
	}
}

// a2aLivenessIsCode reports whether value names the given probe code.
func a2aLivenessIsCode(value interface{}, want int) bool {
	code, ok := a2aLivenessCode(value)
	return ok && code == want
}

// a2aLivenessDefaultProbes wires the three instruments: two Python scripts and one HTTP
// read.
func a2aLivenessDefaultProbes(scriptsDir string) A2ALivenessProbes {
	dir := scriptsDir
	if dir == "" {
		dir = expandedDir(SupervisorScriptsDir)
	}
	return A2ALivenessProbes{
		SessionIDs: func(ctx context.Context, taskFile string) ([]string, bool) {
			out, ok := a2aLivenessRunPython(ctx, dir, "session-ids.py", "--task", taskFile)
			if !ok {
				return nil, false
			}
			ids := make([]string, 0)
			for _, line := range strings.Split(out, "\n") {
				if trimmed := strings.TrimSpace(line); trimmed != "" {
					ids = append(ids, trimmed)
				}
			}
			if len(ids) == 0 {
				return nil, false
			}
			return ids, true
		},
		Liveness: func(ctx context.Context, sessionID string) (int, bool) {
			return a2aLivenessRunPythonCode(ctx, dir, "session-liveness.py", "--check", sessionID)
		},
		Ledger: func(ctx context.Context, endpoint string) ([]map[string]interface{}, bool) {
			return a2aLivenessReadLedger(ctx, endpoint)
		},
	}
}

// a2aLivenessRunPython runs one script and returns its stdout, ok=false when the run
// could not start or exited non-zero.
func a2aLivenessRunPython(
	ctx context.Context,
	dir string,
	script string,
	args ...string,
) (string, bool) {
	runCtx, cancel := context.WithTimeout(ctx, A2ALivenessTimeout)
	defer cancel()
	command := exec.CommandContext(runCtx, PythonBin, append([]string{dir + "/" + script}, args...)...)
	out, err := command.Output()
	if err != nil {
		return "", false
	}
	return string(out), true
}

// a2aLivenessRunPythonCode runs one script and returns its exit code, ok=false when the
// run could not start. A non-zero exit is a RESULT here, not a failure.
func a2aLivenessRunPythonCode(
	ctx context.Context,
	dir string,
	script string,
	args ...string,
) (int, bool) {
	runCtx, cancel := context.WithTimeout(ctx, A2ALivenessTimeout)
	defer cancel()
	command := exec.CommandContext(runCtx, PythonBin, append([]string{dir + "/" + script}, args...)...)
	command.Stdout = io.Discard
	command.Stderr = io.Discard
	err := command.Run()
	if err == nil {
		return 0, true
	}
	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) {
		return exitErr.ExitCode(), true
	}
	return 0, false
}

// a2aLivenessReadLedger reads every row the store serves.
func a2aLivenessReadLedger(
	ctx context.Context,
	endpoint string,
) ([]map[string]interface{}, bool) {
	runCtx, cancel := context.WithTimeout(ctx, A2ALivenessTimeout)
	defer cancel()
	request, err := http.NewRequestWithContext(runCtx, http.MethodGet,
		endpoint+A2ALivenessLedgerPath, nil)
	if err != nil {
		return nil, false
	}
	response, err := http.DefaultClient.Do(request)
	if err != nil {
		return nil, false
	}
	defer func() { _ = response.Body.Close() }()
	if response.StatusCode != http.StatusOK {
		return nil, false
	}
	body, err := io.ReadAll(response.Body)
	if err != nil {
		return nil, false
	}
	return A2ALivenessParseLedgerRows(body)
}
