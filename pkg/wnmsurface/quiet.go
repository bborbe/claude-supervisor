// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package wnmsurface

import "time"

// QuietSessionIDs returns the session ids that are provably finished.
//
// Quiet is BOTH signals, never one of them: absent from the registry AND a
// transcript stale beyond `window`. Registry absence alone is not death — a
// headless worker is an in-process query holding no registry entry at all, so a
// filter keyed on absence alone silently drops every gate such a worker raises. The
// transcript is what separates a live worker from a finished one.
//
// A nil `liveIDs` means the registry could not be read; that cannot prove anything
// dead, so nothing is quiet. An empty, non-nil map is a real "no sessions" answer
// and filters normally — the same nil-vs-empty distinction WeztermPanes keeps.
//
// A store-vouched session is never quiet: the store already decided its liveness
// server-side, and re-deciding it here is a worse opinion that drops the row the
// operator is being waited on.
//
// `age` is injected rather than read here so the rule is testable without a
// transcript tree; callers pass transcriptage.(*Reader).Age.
func QuietSessionIDs(
	records []Record,
	liveIDs map[string]struct{},
	age func(sessionID string) time.Duration,
	window time.Duration,
) map[string]struct{} {
	quiet := make(map[string]struct{})
	if liveIDs == nil {
		return quiet
	}
	vouched := make(map[string]struct{}, len(records))
	for _, rec := range records {
		if rec.SessionID != "" && rec.StoreVouched {
			vouched[rec.SessionID] = struct{}{}
		}
	}
	for _, rec := range records {
		sessionID := rec.SessionID
		if sessionID == "" || contains(liveIDs, sessionID) {
			continue
		}
		if contains(vouched, sessionID) {
			continue
		}
		if age(sessionID) > window {
			quiet[sessionID] = struct{}{}
		}
	}
	return quiet
}
