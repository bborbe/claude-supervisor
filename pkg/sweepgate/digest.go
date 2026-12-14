// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package sweepgate

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"sort"
	"strings"
)

// Digest is the sweep's change signal.
//
// ⚠️ This string is a cross-tool contract, and it now DIFFERS from the pinned
// reference by design — see docs/sweep-gate.md § Divergences. The reference
// (`testdata/sweepgate/reference/sweep-gate.py`) is retained unedited as the
// record of what was ported; this port is classification-keyed, mirroring
// `scripts/manager-predispatch.py`'s `digest_of` (changed 2026-12-09) so the two
// gates in this system agree on what "unchanged" means.
//
// Per task, sorted by name:
//
//	<name>|<status>|<phase>|<session>|<defer_date>|<blocked_by>|<met>|
//	<operator_flagged 0|1>|<liveness_dead 0|1>|<stuck 0|1>|<declared_wait>\n
//
// then the literal line `--members--\n`, then each name sorted followed by `\n`.
//
// ⚠️ **Two inputs the reference hashes are deliberately ABSENT here, and each
// bought a full round on a tick that changed nothing:**
//
//   - `progress_hash` — the `# Progress` body. Every worker page write and every
//     manager bookkeeping write moves it, and it moves no classification, so it
//     turned a bookkeeping write into a wake offer. Measured 2026-12-14 on the
//     goal `Manager Token Overhead Falls and the Worker Share Rises`: **26 of 42
//     gate ticks reported `CHANGE`** (20/hour) while only **5.4 wakes/hour**
//     started a round, each costing ~7.1M main-thread tokens.
//   - the raw `liveness` word — `live` and `parked` are both alive, so hashing the
//     word made a worker merely starting or ending a turn move the digest.
//     Measured 2026-09-30 on the pre-dispatch gate: three consecutive act legs
//     returned identical decision sets at ~150k subagent tokens each, because the
//     fleet's normal state is churn.
//
// ⚠️ **Death must survive the collapse, and that is what the gate is graded on.**
// `liveness_dead` is 1 when the row has no live owner, so `LIVE -> ABSENT` still
// moves the digest while `live <-> parked` does not. Deleting the term instead of
// collapsing it would satisfy the churn half and regress this one.
//
// ⚠️ **`Stuck` is NOT the Progress clock.** It is `busy_since`-derived and stays a
// separate input, so dropping `progress_hash` does not blind the stuck verdict: a
// row going stuck still moves the digest.
//
// ⚠️ **The added inputs are what keeps this from missing a real change.**
// `defer_date`, `blocked_by`, `met`, `operator_flagged` and `declared_wait` are all
// classification inputs the reference never hashed, so on the reference a checkbox
// tick, a defer coming due, a blocker being declared or an operator flag landing
// woke nobody. `Met` is the rendered `n/m` string (or `—`), which is why it moves
// on a tick but not on a prose-only Progress edit.
//
// ⚠️ **The first run after an UPGRADE reports one spurious CHANGE per subject, and
// that is expected rather than a fault.** The stored record carries no version, so
// every subject holding a pre-change digest compares unequal exactly once. Bounded
// and fail-open — a CHANGE authorises a sweep, it never suppresses one — and
// self-healing: the loop's own `--save` rewrites the digest in the new format on
// its first tick.
// ⚠️ **This is a pure function of an in-memory slice: no context, no I/O, no
// blocking.** The two loops below take no `ctx.Done()` check on purpose — there is
// nothing to cancel and no call that could hang, so a cancellation branch would be
// dead code. `go-context/cancel-check-in-loop` flags them and is not applicable
// here.
func Digest(tasks []Task) string {
	sorted := make([]Task, len(tasks))
	copy(sorted, tasks)
	sort.Slice(sorted, func(i, j int) bool { return sorted[i].Name < sorted[j].Name })
	hash := sha256.New()
	for _, task := range sorted {
		stuck := 0
		if task.Stuck {
			stuck = 1
		}
		flagged := 0
		if task.OperatorFlagged {
			flagged = 1
		}
		fmt.Fprintf(hash, "%s|%s|%s|%s|%s|%s|%s|%d|%d|%d|%s\n",
			task.Name, task.Status, task.Phase, task.Session,
			task.DeferDate, blockedByKey(task.BlockedBy), task.Met,
			flagged, livenessDeadTerm(task.Liveness), stuck, task.DeclaredWait)
	}
	hash.Write([]byte("--members--\n"))
	for _, task := range sorted {
		hash.Write([]byte(task.Name + "\n"))
	}
	return hex.EncodeToString(hash.Sum(nil))
}

// livenessDeadTerm is the digest's liveness contribution: DEATH only, never churn.
//
// `live` and `parked` both hash 0 because both mean the row has a live owner; only
// `none` hashes 1. An empty value is treated as `none`, matching the digest's
// default for a caller that has not enriched the row (a fixture).
func livenessDeadTerm(liveness string) int {
	if liveness == "" || liveness == LivenessNone {
		return 1
	}
	return 0
}

// blockedByKey renders the declared blocker list order-insensitively, so a
// reordering of the same blockers does not read as a change.
func blockedByKey(blockedBy []string) string {
	sorted := make([]string, len(blockedBy))
	copy(sorted, blockedBy)
	sort.Strings(sorted)
	return strings.Join(sorted, " ")
}
