// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package sweepgate

import (
	"context"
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
// `claude-wrapper manager-predispatch`'s `digest_of` (changed 2026-12-09) so the two
// gates in this system agree on what "unchanged" means.
//
// Per task, sorted by name:
//
//	<name>|<status>|<phase>|<session>|<defer_date>|<blocked_by>|<met>|
//	<operator_flagged 0|1>|<stuck 0|1>|<declared_wait>|<deferred 0|1>\n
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
// ⚠️ **Measurement probe (task a867ceb9-76c3-403b-aada-44108dddc246): the
// `liveness_dead` term is REMOVED from the digest, not merely collapsed.**
// `liveness` is not hashed at all here, so `LIVE -> ABSENT` no longer moves the
// digest while `live <-> parked` still does not. This is the controlled probe of
// the suspect that session deaths drive the gate in a 66-session fleet; if the
// measured `VERDICT change` share does not fall, the suspect is eliminated and
// this term must be restored (or the next suspect tested).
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
// ⚠️ **`deferred` is the one time-derived input, and it exists because hashing
// the `defer_date` VALUE does not make a defer coming due move anything.** The
// value is the same string before and after the date passes, so `defer_date`
// alone moved the digest only when the field was set or edited. `Deferred` is
// `IsDeferred(now, t)` at the tick's instant (set by `ApplyDeferred` in
// PrepareShared), so a row crossing from future to due flips the bit and wakes
// the manager — the gate is the only wake source now that the topic timer is
// gone, and a due defer_date that moved nothing would be a silent wait.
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
		deferred := 0
		if task.Deferred {
			deferred = 1
		}
		fmt.Fprintf(hash, "%s|%s|%s|%s|%s|%s|%s|%d|%d|%s|%d\n",
			task.Name, task.Status, task.Phase, task.Session,
			task.DeferDate, blockedByKey(task.BlockedBy), task.Met,
			flagged, stuck, task.DeclaredWait, deferred)
	}
	hash.Write([]byte("--members--\n"))
	for _, task := range sorted {
		hash.Write([]byte(task.Name + "\n"))
	}
	return hex.EncodeToString(hash.Sum(nil))
}

// subjectDigest is the row digest plus the subject's own sleep.
//
// ⚠️ **The end of a sleep must be a change of its own.** The tick stores a digest
// before it wakes, and the wake guard refuses a sleeping manager — so a change that
// lands during a sleep is recorded as seen and wakes nobody. No row bit moves when the
// subject's own instant passes, and the gate is the goal loop's only wake source:
// without this the manager would stay silent until some later change.
//
// A subject that is awake keeps the plain row digest, so a stored one stays valid.
func subjectDigest(ctx context.Context, cfg Config, branch string, tasks []Task) string {
	digest := Digest(tasks)
	if cfg.Asleep == nil || !cfg.Asleep(ctx, cfg.Subject, branch, cfg.Vault) {
		return digest
	}
	sum := sha256.Sum256([]byte(digest + "|asleep"))
	return hex.EncodeToString(sum[:])
}

// blockedByKey renders the declared blocker list order-insensitively, so a
// reordering of the same blockers does not read as a change.
func blockedByKey(blockedBy []string) string {
	sorted := make([]string, len(blockedBy))
	copy(sorted, blockedBy)
	sort.Strings(sorted)
	return strings.Join(sorted, " ")
}
