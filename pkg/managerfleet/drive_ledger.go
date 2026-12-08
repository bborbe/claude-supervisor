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

// DriveRecord is the drive ledger's one record for a subject: the last state a
// manager was driven in, and the send that drove it.
type DriveRecord struct {
	// StateKey is the StateKey the manager was in when the line was typed.
	StateKey string `json:"state_key"`
	// DrivenAt is when the send was verified, RFC3339.
	DrivenAt string `json:"driven_at"`
	// SessionID is the manager session that was driven.
	SessionID string `json:"session_id"`
	// Line is the text that was typed.
	Line string `json:"line"`
}

// DriveLedgerPath is `<stateDir>/<kind>--<slug>.drive.json`.
//
// It is keyed like the sweep gate's own per-subject files, branch prefix
// included: a goal and a topic may share a name and must not share a record.
func DriveLedgerPath(ctx context.Context, stateDir, kind, subject string) (string, error) {
	slug, err := sweepgate.Slug(ctx, subject)
	if err != nil {
		return "", errors.Wrapf(ctx, err, "slug subject %q", subject)
	}
	return filepath.Join(stateDir, kind+"--"+slug+".drive.json"), nil
}

// ReadDriveRecord reads a subject's drive record.
//
// A subject never driven has no file: found is false and the error nil. A file
// that exists and cannot be read or parsed is an error, never "not driven" — the
// caller decides which way an unreadable ledger fails.
func ReadDriveRecord(ctx context.Context, path string) (record DriveRecord, found bool, err error) {
	record, found, err = readLedger[DriveRecord](ctx, path)
	if err != nil {
		return DriveRecord{}, false, errors.Wrapf(ctx, err, "read drive ledger")
	}
	return record, found, nil
}

// WriteDriveRecord replaces a subject's drive record atomically (see writeLedger).
func WriteDriveRecord(ctx context.Context, path string, record DriveRecord) error {
	if err := writeLedger(ctx, path, record); err != nil {
		return errors.Wrapf(ctx, err, "write drive ledger")
	}
	return nil
}
