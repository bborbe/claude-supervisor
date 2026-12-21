// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"context"
	"sort"

	"github.com/bborbe/errors"
)

// ClaimStore reads and writes worker ownership claims.
//
// The port keeps the claim write behind this interface rather than reimplementing
// `ownership-claim.py`'s store: the store is the single writer of ownership, and a
// second writer would be the duplicate it exists to prevent.
type ClaimStore interface {
	// Holder returns the manager that holds the worker, or "" when unclaimed.
	Holder(ctx context.Context, worker string) (string, error)
	// Claim records manager as the owner of worker.
	Claim(ctx context.Context, worker, manager, note string) error
}

// SubjectReader resolves a session's subject and whether it is stood down.
type SubjectReader interface {
	// Subject returns the subject a session records, or "" when it records none.
	Subject(ctx context.Context, sessionID string) (string, error)
	// Stopped returns the marker that stands the subject down, and whether one
	// exists. An empty subject is never stopped.
	Stopped(ctx context.Context, subject string) (string, bool, error)
}

// AdoptTick adopts the live workers an exited manager left behind, so their gates
// have one owner.
//
// Ported from `claude-supervisor@e2dd8b1:scripts/adopt-orphans.py` (fleet-round
// row 4). The guards are the script's own: a worker must be live, its spawner must
// be a non-live manager, a stood-down subject is skipped, exactly one live
// same-subject successor adopts (else this session does), and a worker a live
// manager already holds is not re-adopted.
type AdoptTick struct {
	Ledger   LedgerReader
	Registry SessionRegistry
	Claims   ClaimStore
	Subjects SubjectReader
	// Self is the adopter when no unique successor exists.
	Self string
}

// AdoptResult is one round's outcome.
type AdoptResult struct {
	Adopted []string
	Skipped []string
}

// Run adopts every stranded worker this round, applying the five guards.
func (t *AdoptTick) Run(ctx context.Context) (AdoptResult, error) {
	var result AdoptResult
	if t.Ledger == nil || t.Registry == nil || t.Claims == nil || t.Self == "" {
		return result, nil
	}
	live, err := t.liveSet(ctx)
	if err != nil {
		return result, errors.Wrap(ctx, err, "read live registry")
	}
	// The adopter is live by construction — it is the process running this tick.
	// Without this the daemon's own claim reads as a dead holder on the next
	// round and every stranded worker is re-adopted every tick, rewriting the
	// store each time.
	live[t.Self] = true
	rows, err := t.adoptRows(ctx)
	if err != nil {
		return result, err
	}
	for exited, workers := range strandedWorkers(rows, live) {
		if err := t.adoptManager(ctx, exited, workers, live, &result); err != nil {
			return result, errors.Wrapf(ctx, err, "adopt manager %s", exited)
		}
	}
	return result, nil
}

// adoptRows reads the ledger rows the adopt decision needs, taking the narrow
// projection when the reader serves it and falling back to the full rows for a
// reader that does not.
func (t *AdoptTick) adoptRows(ctx context.Context) ([]LedgerAdoptRow, error) {
	if reader, ok := t.Ledger.(LedgerAdoptReader); ok {
		rows, err := reader.AdoptRows(ctx)
		if err != nil {
			return nil, errors.Wrap(ctx, err, "read ledger rows")
		}
		return rows, nil
	}
	rows, err := t.Ledger.Rows(ctx)
	if err != nil {
		return nil, errors.Wrap(ctx, err, "read ledger rows")
	}
	return adoptRowsFromLedgerRows(rows), nil
}

// liveSet is the set of live session ids.
func (t *AdoptTick) liveSet(ctx context.Context) (map[string]bool, error) {
	entries, err := t.Registry.Live(ctx)
	if err != nil {
		return nil, errors.Wrap(ctx, err, "read live registry entries")
	}
	live := make(map[string]bool, len(entries))
	for _, entry := range entries {
		live[entry.SessionID] = true
	}
	return live, nil
}

// subjectOfErr resolves one session's subject, returning the read error so the
// stood-down guard can fail CLOSED: a discarded error reads as "not stopped" and
// would write a claim beside the operator's own stand-down.
func (t *AdoptTick) subjectOfErr(ctx context.Context, sessionID string) (string, error) {
	if t.Subjects == nil {
		return "", nil
	}
	return t.Subjects.Subject(ctx, sessionID)
}

// adoptManager applies the stood-down guard, then adopts every worker the exited
// manager left behind.
func (t *AdoptTick) adoptManager(
	ctx context.Context,
	exited string,
	workers []string,
	live map[string]bool,
	result *AdoptResult,
) error {
	subject, err := t.subjectOfErr(ctx, exited)
	if err != nil {
		result.Skipped = append(result.Skipped, exited+": subject read failed: "+err.Error())
		return nil
	}
	if subject != "" {
		marker, stopped, err := t.Subjects.Stopped(ctx, subject)
		if err != nil {
			result.Skipped = append(
				result.Skipped, exited+": stand-down read failed: "+err.Error(),
			)
			return nil
		}
		if stopped {
			result.Skipped = append(
				result.Skipped, exited+": subject stood down ("+marker+")",
			)
			return nil
		}
	}
	// The successor join is lenient: a failed subject read falls back to self,
	// which is live, so it never writes beside a dead holder.
	subjectOf := func(id string) string {
		s, _ := t.subjectOfErr(ctx, id)
		return s
	}
	adopter, how := resolveAdopter(exited, live, t.Self, subjectOf)
	for _, worker := range workers {
		if err := t.adoptWorker(ctx, exited, worker, adopter, how, live, result); err != nil {
			return err
		}
	}
	return nil
}

// adoptWorker claims one worker unless a live manager already holds it.
func (t *AdoptTick) adoptWorker(
	ctx context.Context,
	exited, worker, adopter, how string,
	live map[string]bool,
	result *AdoptResult,
) error {
	holder, err := t.Claims.Holder(ctx, worker)
	if err != nil {
		return errors.Wrapf(ctx, err, "read claim holder for %s", worker)
	}
	if alreadyOwned(holder, live) {
		return nil
	}
	if err := t.Claims.Claim(ctx, worker, adopter, "adopted from "+exited+" ("+how+")"); err != nil {
		return errors.Wrapf(ctx, err, "write ownership claim for %s", worker)
	}
	result.Adopted = append(result.Adopted, worker)
	return nil
}

// strandedWorkers returns {exited manager: [live worker, ...]} for LIVE workers
// whose spawner is a non-live manager.
//
// Ported from `scripts/adopt-orphans.py`'s `stranded_workers`: the worker must
// be live, the spawner must be a non-live manager, and the spawn edge is
// `spawner_session_id` with the file ledger's `parent_session` as its fallback.
// A spawner is a manager when it was never itself spawned (no ledger row) or was
// spawned AS a manager — `session-ownership.py`'s `is_manager`: a record with no
// role reads as a worker, and an absent record is the common case for a manager
// opened in a plain tab, which writes no ledger row.
func strandedWorkers(rows []LedgerAdoptRow, live map[string]bool) map[string][]string {
	// The Python helper walks a dict keyed by session id: a repeated id keeps
	// its first position and its last record. Mirror that, so duplicate ledger
	// rows neither double-count a worker nor read a stale role.
	order := make([]string, 0, len(rows))
	bySessionID := make(map[string]LedgerAdoptRow, len(rows))
	for _, row := range rows {
		if row.SessionID == "" {
			continue
		}
		if _, seen := bySessionID[row.SessionID]; !seen {
			order = append(order, row.SessionID)
		}
		bySessionID[row.SessionID] = row
	}
	out := map[string][]string{}
	for _, sessionID := range order {
		row := bySessionID[sessionID]
		if !live[sessionID] {
			continue
		}
		parent := row.SpawnerSessionID
		if parent == "" {
			parent = row.ParentSessionID
		}
		if parent == "" || live[parent] {
			continue
		}
		if !isManagerRow(bySessionID, parent) {
			continue
		}
		out[parent] = append(out[parent], sessionID)
	}
	for parent := range out {
		sort.Strings(out[parent])
	}
	return out
}

// isManagerRow mirrors `session-ownership.py`'s `is_manager`: a spawner is a
// manager when it was never itself spawned (no ledger row), or was spawned AS a
// manager. A row with no role reads as a worker.
func isManagerRow(bySessionID map[string]LedgerAdoptRow, sessionID string) bool {
	if sessionID == "" {
		return false
	}
	row, ok := bySessionID[sessionID]
	if !ok {
		return true
	}
	return row.Role == "manager"
}

// alreadyOwned reports whether a LIVE manager already holds the worker.
//
// A claim held by a manager that is gone is not ownership, so the holder must be
// live; otherwise every later tick re-adopts the same worker forever.
func alreadyOwned(holder string, live map[string]bool) bool {
	return holder != "" && live[holder]
}

// resolveAdopter returns (adopter, how): a unique live same-subject successor when
// one exists, else this session.
func resolveAdopter(
	exited string,
	live map[string]bool,
	self string,
	subjectOf func(string) string,
) (string, string) {
	subject := subjectOf(exited)
	if subject != "" {
		var matches []string
		for sessionID := range live {
			if sessionID == exited {
				continue
			}
			if subjectOf(sessionID) == subject {
				matches = append(matches, sessionID)
			}
		}
		if len(matches) == 1 {
			return matches[0], "successor"
		}
	}
	return self, "fallback"
}
