// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package managerfleet

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"

	"github.com/bborbe/errors"

	"github.com/bborbe/claude-wrapper/pkg/sweepgate"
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
	raw, err := os.ReadFile(path) //nolint:gosec // the state dir plus a slugged subject
	if os.IsNotExist(err) {
		return DriveRecord{}, false, nil
	}
	if err != nil {
		return DriveRecord{}, false, errors.Wrapf(ctx, err, "read drive ledger %s", path)
	}
	if err := json.Unmarshal(raw, &record); err != nil {
		return DriveRecord{}, false, errors.Wrapf(ctx, err, "parse drive ledger %s", path)
	}
	return record, true, nil
}

// WriteDriveRecord replaces a subject's drive record through a temp file in the
// same directory followed by a rename, so a crash cannot leave a half-written
// record that would read as an unreadable ledger.
func WriteDriveRecord(ctx context.Context, path string, record DriveRecord) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return errors.Wrapf(ctx, err, "create drive ledger dir %s", dir)
	}
	body, err := json.Marshal(record)
	if err != nil {
		return errors.Wrapf(ctx, err, "encode drive record")
	}
	tmp, err := os.CreateTemp(dir, "*.drive.json.tmp")
	if err != nil {
		return errors.Wrapf(ctx, err, "create drive ledger temp file")
	}
	tmpName := tmp.Name()
	// A successful rename removes the temp name, so this only cleans up a failed
	// write.
	defer func() { _ = os.Remove(tmpName) }()
	if _, err := tmp.Write(body); err != nil {
		_ = tmp.Close()
		return errors.Wrapf(ctx, err, "write drive ledger temp file")
	}
	// Flushed before the rename: a rename of unsynced bytes can survive a crash as
	// an empty record, which reads as an unreadable ledger.
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return errors.Wrapf(ctx, err, "sync drive ledger temp file")
	}
	if err := tmp.Close(); err != nil {
		return errors.Wrapf(ctx, err, "close drive ledger temp file")
	}
	if err := os.Rename(tmpName, path); err != nil {
		return errors.Wrapf(ctx, err, "rename drive ledger %s", path)
	}
	return nil
}
