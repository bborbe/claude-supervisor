// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

// Package proposemanagers proposes a manager for a goal that holds approved work
// and no live manager.
//
// It is the Go home of the retired `scripts/` helper, keeping its arguments,
// stdout, stderr wording and exit codes:
//
//   - 0  one or more cards emitted (or, without --post, would be); --compare:
//     every candidate suppressed
//   - 3  nothing to do — no qualifying goal, or no free slot; --compare: no
//     snapshot is recorded for at least one candidate
//   - 10 --compare only: at least one candidate's ask CHANGED and must re-post
//   - 2  REFUSED — the cap, the live-manager count, a tasks dir or the dedup keys
//     could not be resolved. Never read as 3.
//
// A goal qualifies when it holds at least `threshold` (default 2) approved,
// non-terminal tasks in a live phase and no live manager. The manager match reuses
// `pkg/fleetboard`'s normalisation and title matcher; the declined-ask verdict
// mirrors `pkg/undertargetstate`'s four arms.
//
// External instruments are exec'd or run in-process, not re-derived: `vault-cli config list`,
// `node` running `server/spawn-mode.mjs`'s `resolveMaxManagers`,
// `pkg/fleetboard`'s `--json` render in-process, `claude-wrapper manager-liveness
// --json` and `python3 <scripts>/attention-ask.py post`. `CLAUDE_WRAPPER_BIN`
// overrides the wrapper binary and `PROPOSE_MANAGERS_SCRIPTS_DIR` overrides the
// scripts directory (tests and relocated trees).
package proposemanagers
