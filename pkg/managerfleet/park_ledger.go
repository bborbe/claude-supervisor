// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package managerfleet

import (
	"context"
	"path/filepath"

	"github.com/bborbe/errors"

	"github.com/bborbe/claude-supervisor/pkg/sweepgate"
)

// ParkRecord is the park ledger's one record for a subject: the state its manager
// was last parked in, and how many parks in a row found it there.
type ParkRecord struct {
	// StateKey is the StateKey the manager was parked in.
	StateKey string `json:"state_key"`
	// Count is the number of consecutive parks on StateKey. It restarts at one
	// when the state moves.
	Count int `json:"count"`
	// ParkedAt is when the last park closed the session, RFC3339.
	ParkedAt string `json:"parked_at"`
	// Wake is the instant the last park deferred the subject to, RFC3339.
	Wake string `json:"wake"`
	// SessionID is the manager session the last park closed.
	SessionID string `json:"session_id"`
}

// ParkLedgerPath is `<stateDir>/<kind>--<slug>.park.json`, keyed like the drive
// ledger beside it.
func ParkLedgerPath(ctx context.Context, stateDir, kind, subject string) (string, error) {
	slug, err := sweepgate.Slug(ctx, subject)
	if err != nil {
		return "", errors.Wrapf(ctx, err, "slug subject %q", subject)
	}
	return filepath.Join(stateDir, kind+"--"+slug+".park.json"), nil
}

// ReadParkRecord reads a subject's park record. A subject never parked has no
// file: found is false and the error nil. A file that cannot be read or parsed is
// an error, never "never parked".
func ReadParkRecord(ctx context.Context, path string) (record ParkRecord, found bool, err error) {
	record, found, err = readLedger[ParkRecord](ctx, path)
	if err != nil {
		return ParkRecord{}, false, errors.Wrapf(ctx, err, "read park ledger")
	}
	return record, found, nil
}

// WriteParkRecord replaces a subject's park record atomically (see writeLedger).
func WriteParkRecord(ctx context.Context, path string, record ParkRecord) error {
	if err := writeLedger(ctx, path, record); err != nil {
		return errors.Wrapf(ctx, err, "write park ledger")
	}
	return nil
}

// NextParkRecord is the record a park writes: the count continues while the state
// is the one last parked in, and restarts at one when it has moved.
func NextParkRecord(previous ParkRecord, found bool, stateKey string) ParkRecord {
	next := ParkRecord{StateKey: stateKey, Count: 1}
	if found && previous.StateKey == stateKey && previous.Count > 0 {
		next.Count = previous.Count + 1
	}
	return next
}

// parkCount is the consecutive-park count for the row's CURRENT state: zero when
// the ledger holds another state, none, or cannot be read.
func parkCount(ctx context.Context, stateDir string, row Row) int {
	path, err := ParkLedgerPath(ctx, stateDir, row.Kind, row.Subject)
	if err != nil {
		return 0
	}
	record, found, err := ReadParkRecord(ctx, path)
	if err != nil || !found || record.StateKey != row.StateKey {
		return 0
	}
	return record.Count
}
