// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"fmt"
	"strings"
)

// Own-park check — which of these workers' parks is THIS session the owner of, and
// so may answer? A faithful port of `scripts/own-park-check.py`.
//
// The fleet round's own-parks step answers routine permission parks for the workers
// the Fleet Manager spawned. A park is this session's to answer only when the spawn
// ledger names this session as the worker's spawner. A parked request reaching the
// server is not proof of that: `server/registry-rehydrate.mjs` adopts other
// sessions' workers into every server's roster, so "the request is in my
// `pending_permissions`" and "I spawned this worker" are different facts.
//
// ⚠️ Fail closed, every branch. Only a ledger row whose spawner equals the asking
// session reads OWN. An unreadable ledger, a missing row, an empty spawner, a
// different spawner, an empty `--self` and an empty worker id all refuse. A check
// that failed open would let the Fleet Manager answer a park it cannot prove is its
// own, which is the act the step exists to bound.
//
// ⚠️ Two spellings, one field: the file record called the spawn edge
// `parent_session`, the endpoint row calls it `spawner_session_id`; both are read.

// OwnParkVerdict returns `(own, reason)` for one worker.
func OwnParkVerdict(selfID, workerSessionID string, ledger SpawnLedger) (bool, string) {
	if selfID == "" {
		return false, "no --self session id"
	}
	if workerSessionID == "" {
		return false, "empty worker session id"
	}
	if ledger == nil {
		return false, "spawn ledger unreadable"
	}
	row, found := ledger[workerSessionID]
	if !found {
		return false, "no spawn-ledger row for this worker"
	}
	spawner := SpawnerOf(row)
	if spawner == "" {
		if SpawnerLessOf(row) {
			return false, "spawner-less session: no spawner edge (spawner_less or flagged-tick)"
		}
		return false, "ledger row names no spawner"
	}
	if spawner != selfID {
		return false, fmt.Sprintf("spawned by %s, not this session", shortSessionID(spawner))
	}
	return true, "spawned by this session"
}

// SpawnerLessOf reports whether the row is spawner-less: the flagged tick has no
// caller session to record. A new row carries the explicit `spawner_less`
// marker; a pre-fix row is derived from `mode_source: flagged-tick` with an
// empty spawner, so the historical rows classify the same way without a
// backfill. An empty spawner on a row that is neither stays "spawner unknown"
// and keeps failing closed.
func SpawnerLessOf(row SpawnLedgerRow) bool {
	if row == nil {
		return false
	}
	if marked, ok := row["spawner_less"].(bool); ok && marked {
		return true
	}
	modeSource, _ := row["mode_source"].(string)
	return modeSource == modeSourceFlaggedTick && SpawnerOf(row) == ""
}

// SpawnerOf returns the spawn edge of one ledger row under either spelling.
func SpawnerOf(row SpawnLedgerRow) string {
	if row == nil {
		return ""
	}
	for _, key := range []string{"spawner_session_id", "parent_session"} {
		if value, ok := row[key].(string); ok && value != "" {
			return value
		}
	}
	return ""
}

// FormatOwnParkVerdict is the one stdout line for a worker: `OWN <sid>` or
// `REFUSE <sid> <reason>`.
func FormatOwnParkVerdict(own bool, sessionID, reason string) string {
	if own {
		return "OWN " + sessionID
	}
	return strings.TrimSpace("REFUSE " + sessionID + " " + reason)
}
