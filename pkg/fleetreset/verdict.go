// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package fleetreset

import (
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

// Verdict is the liveness instrument's answer for one session.
type Verdict string

// The liveness instrument's verdicts.
const (
	VerdictLive      Verdict = "LIVE"
	VerdictAbsent    Verdict = "ABSENT"
	VerdictUnknown   Verdict = "UNKNOWN"
	VerdictAmbiguous Verdict = "AMBIGUOUS"
	VerdictMalformed Verdict = "MALFORMED"
)

// SessionVerdicts maps the instrument's exit code to its verdict.
var SessionVerdicts = map[int]Verdict{
	0: VerdictLive,
	1: VerdictAbsent,
	2: VerdictUnknown,
	3: VerdictAmbiguous,
	4: VerdictMalformed,
}

// ProbeTimeout bounds one probe, so a wedged endpoint cannot hang a reset.
const ProbeTimeout = 20.0

// VerdictFrom maps the instrument's exit code to a verdict, corroborated against its
// stderr word.
//
// ⚠️ **`1` is both the instrument's ABSENT code and Python's uncaught-exception code.** A
// load-time failure — a `SyntaxError` or an `ImportError` in the script or a sibling it
// imports — exits 1 without printing a verdict, and **ABSENT is the one verdict that
// authorises the destructive unlink.** An exit 1 that does not carry `ABSENT` on stderr is
// therefore UNKNOWN, never ABSENT. This is the single most consequential rule in the file:
// every other branch keeps something, and this one deletes.
func VerdictFrom(returnCode int, stderr string) Verdict {
	verdict, ok := SessionVerdicts[returnCode]
	if !ok {
		return VerdictUnknown
	}
	if verdict == VerdictAbsent && !strings.Contains(stderr, string(VerdictAbsent)) {
		return VerdictUnknown
	}
	return verdict
}

// SessionVerdict is the instrument's verdict for one id, memoized per run.
//
// ⚠️ **Read from the EXIT CODE, not the text.** The instrument prints `LIVE` on stdout and
// every other verdict on stderr, so a stdout-only reader can only ever answer `LIVE` or
// `UNKNOWN`. An unreadable probe is `UNKNOWN` — never `ABSENT`, which is a verdict about a
// session rather than about the probe.
func SessionVerdict(deps VerdictDeps, sid string) Verdict {
	if verdict, ok := deps.Memo[sid]; ok {
		return verdict
	}
	stdout, stderr, code, err := deps.Probe(sid)
	_ = stdout
	if err != nil {
		deps.Memo[sid] = VerdictUnknown
		return VerdictUnknown
	}
	verdict := VerdictFrom(code, stderr)
	deps.Memo[sid] = verdict
	return verdict
}

// VerdictDeps are the verdict probe's seams.
type VerdictDeps struct {
	// Probe runs the liveness oracle and returns stdout, stderr and the exit code.
	Probe func(sid string) (stdout, stderr string, code int, err error)
	// Memo is the per-run cache, shared across calls.
	Memo map[string]Verdict
}

// PidAliveGuarded delegates to the stop leg's zombie-aware `PidAlive`, behind a type guard.
//
// ⚠️ **A registry pid that is not an integer is not a liveness answer.** `ps -p 1234.0`
// exits non-zero, which would read as "dead" and open the strip — so a non-integer pid keeps
// the link instead.
func PidAliveGuarded(deps ProcDeps, pid any) bool {
	value, ok := strictIntField(pid)
	if !ok {
		return true
	}
	return PidAlive(deps, value)
}

// strictIntField reads a JSON number that is an exact integer. Strings and booleans are
// not pids.
func strictIntField(value any) (int, bool) {
	switch typed := value.(type) {
	case float64:
		return int(typed), typed == float64(int(typed))
	case int:
		return typed, true
	}
	return 0, false
}

// IdentityRows is `{session id: pid}` from `<directory>/*.json`, or nil when it cannot be
// read.
//
// ⚠️ **`nil` and an empty map are DIFFERENT answers, and the difference is load-bearing.**
// `filepath.Glob` on a missing directory returns no paths rather than an error, so an absent
// registry would otherwise be indistinguishable from "no session is live" — the one reading
// that permits the destructive strip.
func IdentityRows(directory string) map[string]any {
	info, err := os.Stat(directory)
	if err != nil || !info.IsDir() {
		return nil
	}
	entries, readDirErr := os.ReadDir(directory)
	if readDirErr != nil {
		return nil
	}
	rows := map[string]any{}
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".json") {
			continue
		}
		raw, readErr := os.ReadFile(filepath.Join(directory, entry.Name()))
		if readErr != nil {
			continue
		}
		var record map[string]any
		// ⚠️ A registry file that decodes to a list or a scalar is SKIPPED, not raised on.
		// The Python guards this explicitly: an AttributeError there would abort the reset
		// AFTER the fleet is stopped and the five stores cleared.
		if json.Unmarshal(raw, &record) != nil || record == nil {
			continue
		}
		sid, _ := record["sessionId"].(string)
		sid = trimSpace(sid)
		pid := record["pid"]
		if sid != "" && pid != nil && truthyValue(pid) {
			rows[sid] = pid
		}
	}
	return rows
}

// IdentityAlive reports whether the identity registry holds a RUNNING pid for this session.
//
// ⚠️ **`ABSENT` alone is not evidence of death.** Measured 2026-11-10: the oracle answered
// `ABSENT` for a session whose registry entry carried pid 26515 and whose process was
// running — the endpoint's coverage gap, not a verdict. A strip that trusted `ABSENT` alone
// would re-run the very incident this guard exists to prevent.
//
// ⚠️ **Fail-closed in both directions:** an unreadable registry answers alive, because
// keeping a link is always the safe move.
func IdentityAlive(deps ProcDeps, sid, sessionsDir string) bool {
	rows := IdentityRows(sessionsDir)
	if rows == nil {
		return true
	}
	pid, ok := rows[sid]
	if !ok || pid == nil {
		return false
	}
	return PidAliveGuarded(deps, pid)
}

// truthyValue reads a JSON-ish truthy value.
func truthyValue(value any) bool {
	switch typed := value.(type) {
	case nil:
		return false
	case bool:
		return typed
	case float64:
		return typed != 0
	case string:
		return typed != ""
	}
	return true
}

// SessionIDsOf returns every session id the row carries: `claude_session_id` plus each
// `metrics_sessions` entry's id.
//
// ⚠️ **The `metrics_sessions` match is UNANCHORED on purpose** — its entries are indented
// (`    - session_id: …`), so a `^session_id:` match collects only the frontmatter id and
// reproduces the very bug this exists to fix. Measured 2026-10-01: **64 of 124 tasks**
// carrying a `metrics_sessions` block carry no `claude_session_id` at all.
func SessionIDsOf(frontmatter string) []string {
	ids := make([]string, 0, 2)
	if primary := SessionIDOf(frontmatter); primary != "" {
		ids = append(ids, primary)
	}
	for _, match := range metricsSessionPattern.FindAllStringSubmatch(frontmatter, -1) {
		sid := trimSpace(strings.Trim(match[1], `'"`))
		if sid == "" || containsStr(ids, sid) {
			continue
		}
		ids = append(ids, sid)
	}
	return ids
}

// metricsSessionPattern matches a `metrics_sessions` entry's id at any indentation.
var metricsSessionPattern = regexp.MustCompile(`(?m)^\s*-\s*session_id:\s*(\S+)`)

// containsStr reports whether values holds target.
func containsStr(values []string, target string) bool {
	for _, value := range values {
		if value == target {
			return true
		}
	}
	return false
}

// LinkState is liveness as measured at ONE instant.
//
// ⚠️ **The strip runs AFTER `stop_sessions` has killed the fleet, and `--dry-run` stops
// nothing** — so probing inside `StripTaskLinks` would have the two measure different
// states (a pruned registry, and a heartbeat that still reads live for up to its TTL). The
// prediction would stop being the count the real run strips. **One snapshot, taken before
// any destructive step, is what makes them agree.**
type LinkState struct {
	Verdict func(sid string) Verdict
	Alive   func(sid string) bool
	dead    map[string]bool
}

// Snapshot evaluates every id NOW. Call this BEFORE anything destructive.
//
// ⚠️ **Storing the probes and calling them lazily is not a snapshot** — the first call
// would land inside the strip, after the kill, and the real run would measure a post-kill
// fleet while a dry run measured a live one.
func (l *LinkState) Snapshot(ids []string) {
	if l.dead == nil {
		l.dead = map[string]bool{}
	}
	for _, sid := range ids {
		if _, ok := l.dead[sid]; ok {
			continue
		}
		l.dead[sid] = l.Verdict(sid) == VerdictAbsent && !l.Alive(sid)
	}
}

// Dead is the snapshotted verdict. An id never snapshotted is NOT dead — fail closed.
func (l *LinkState) Dead(sid string) bool {
	return l.dead[sid]
}
