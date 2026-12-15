// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package fleetboard

// LiveWindow is how long a transcript may go unwritten before a session absent from
// the registry counts as provably finished. Five minutes.
const LiveWindow = 5 * 60

// FeedRecord is one attention-feed record, reduced to the fields the liveness rule
// and the board read.
type FeedRecord struct {
	SessionID string
	// Pane is the pane id the record was raised from, or "" for a pane-less
	// (headless) asker.
	Pane string
	// Kind is the record's class — `permission`, `question`, `idle`, …
	Kind string
	// Detail is the record's free text (a closer, a question, …).
	Detail string
	// State is the hook's lifecycle mark — `answered` once the operator has acted.
	State string
	// Event is the source event (`Stop`, `PermissionRequest`, …).
	Event string
	// TS is the record's timestamp, in epoch seconds.
	TS float64
	// StoreVouched marks a record whose producer's liveness the attention store
	// already resolved server-side.
	StoreVouched bool
	// Replayed marks a record reconstructed from the event log rather than the store.
	Replayed bool
}

// QuietSessionIDs returns the session ids that are provably finished — the `quiet`
// verdict of the rule.
//
// `quiet` is BOTH signals, never one of them:
//
//   - not in the registry (the session holds no entry), AND
//   - its transcript is stale — last written more than LiveWindow ago.
//
// Registry absence alone is not death, and reading it as death drops live work: a
// headless worker is an in-process SDK query inside the supervisor server and holds
// no registry entry at all, so "absent from the registry" describes every headless
// worker, live or not.
//
// A STORE-VOUCHED session is never quiet. The store resolves the producer's
// liveness server-side and drops dead askers as a side effect of the read, so a row
// that came back from a healthy store read has already had its liveness decided. A
// session blocked on a gate writes nothing, so its transcript ages past LiveWindow —
// re-deciding it here would drop the row the operator was being waited on (measured
// 2026-09-28).
//
// `liveIDs == nil` means the registry could not be read; that cannot prove anything
// dead, so nothing is quiet. `age` returns the session's transcript age in seconds
// and whether the read FAILED — the shape `transcriptage.Reader.Age` returns, so the
// production provider plugs in unchanged. A failed read counts as past the window: an
// unreadable age is not a fresh one, and treating it as fresh would keep a dead row
// alive forever.
//
// ⚠️ The bool is `failed`, not `ok`. It was read as `ok` while the only production
// caller passed `transcriptage.Reader.Age` (which returns `failed`) — so a fresh
// transcript read as "not ok" and was marked quiet, and every live headless worker
// vanished from the board (chunked review, 2026-12-14, chunk 10).
func QuietSessionIDs(
	records []FeedRecord,
	liveIDs map[string]bool,
	age func(sid string) (float64, bool),
) map[string]bool {
	if liveIDs == nil {
		return map[string]bool{}
	}
	vouched := map[string]bool{}
	for _, r := range records {
		if r.SessionID != "" && r.StoreVouched {
			vouched[r.SessionID] = true
		}
	}
	quiet := map[string]bool{}
	for _, r := range records {
		sid := r.SessionID
		if sid == "" || liveIDs[sid] || vouched[sid] {
			continue
		}
		if a, failed := age(sid); failed || a > LiveWindow {
			quiet[sid] = true
		}
	}
	return quiet
}

// IsLive reports whether a row should be rendered: its session is not provably
// finished AND its pane still exists.
//
// Both conditions are necessary. The pane check alone leaked orphans; the session
// check alone would keep a row the operator cannot jump to, and the jump line is
// the feed's payload. `quiet` is a set of ids; nil/empty reads as "drop nothing".
// `panes` follows the same convention: nil is an unreadable `wezterm cli list`,
// which cannot prove a pane is gone, so the row is kept. Only a readable map that
// lacks the pane drops it — an empty non-nil map is a real "no panes exist" answer.
//
// One class is exempt from the pane clause: a STORE-VOUCHED row with no pane. A
// headless worker owns no pane by construction, so `pane` is "", and the pane
// clause would otherwise drop every gate such a worker raises. The exemption needs
// BOTH an empty pane AND the store's voucher, so an unvouched pane-less row still
// follows the orphan rule.
func IsLive(rec FeedRecord, panes map[string]bool, quiet map[string]bool) bool {
	if panes != nil && !panes[rec.Pane] {
		if rec.Pane != "" || !rec.StoreVouched {
			return false
		}
	}
	return len(quiet) == 0 || !quiet[rec.SessionID]
}
