// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package fleetreset

import "strings"

// The liveness instrument's verdicts.
const (
	VerdictLive      = "LIVE"
	VerdictAbsent    = "ABSENT"
	VerdictUnknown   = "UNKNOWN"
	VerdictAmbiguous = "AMBIGUOUS"
	VerdictMalformed = "MALFORMED"
)

// SessionVerdicts maps the instrument's exit code to its verdict.
var SessionVerdicts = map[int]string{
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
func VerdictFrom(returnCode int, stderr string) string {
	verdict, ok := SessionVerdicts[returnCode]
	if !ok {
		return VerdictUnknown
	}
	if verdict == VerdictAbsent && !strings.Contains(stderr, VerdictAbsent) {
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
func SessionVerdict(deps VerdictDeps, sid string) string {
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
	Memo map[string]string
}

// PidAliveGuarded delegates to the stop leg's zombie-aware `PidAlive`, behind a type guard.
//
// ⚠️ **A registry pid that is not an integer is not a liveness answer.** `ps -p 1234.0`
// exits non-zero, which would read as "dead" and open the strip — so a non-integer pid keeps
// the link instead.
func PidAliveGuarded(deps ProcDeps, pid any) bool {
	value, ok := intField(pid)
	if !ok {
		return true
	}
	return PidAlive(deps, value)
}
