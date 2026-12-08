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
)

// readLedger reads one per-subject ledger record.
//
// A subject with no record has no file: found is false and the error nil. A file
// that exists and cannot be read or parsed is an error, never "no record" — the
// caller decides which way an unreadable ledger fails.
func readLedger[T any](ctx context.Context, path string) (record T, found bool, err error) {
	raw, err := os.ReadFile(path) //nolint:gosec // the state dir plus a slugged subject
	if os.IsNotExist(err) {
		return record, false, nil
	}
	if err != nil {
		return record, false, errors.Wrapf(ctx, err, "read ledger %s", path)
	}
	if err := json.Unmarshal(raw, &record); err != nil {
		var zero T
		return zero, false, errors.Wrapf(ctx, err, "parse ledger %s", path)
	}
	return record, true, nil
}

// writeLedger replaces one per-subject ledger record through a temp file in the
// same directory followed by a rename, so a crash cannot leave a half-written
// record that would read as an unreadable ledger.
func writeLedger(ctx context.Context, path string, record any) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return errors.Wrapf(ctx, err, "create ledger dir %s", dir)
	}
	body, err := json.Marshal(record)
	if err != nil {
		return errors.Wrapf(ctx, err, "encode ledger record")
	}
	tmp, err := os.CreateTemp(dir, filepath.Base(path)+".*.tmp")
	if err != nil {
		return errors.Wrapf(ctx, err, "create ledger temp file")
	}
	tmpName := tmp.Name()
	// A successful rename removes the temp name, so this only cleans up a failed
	// write.
	defer func() { _ = os.Remove(tmpName) }()
	if _, err := tmp.Write(body); err != nil {
		_ = tmp.Close()
		return errors.Wrapf(ctx, err, "write ledger temp file")
	}
	// Flushed before the rename: a rename of unsynced bytes can survive a crash as
	// an empty record, which reads as an unreadable ledger.
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return errors.Wrapf(ctx, err, "sync ledger temp file")
	}
	if err := tmp.Close(); err != nil {
		return errors.Wrapf(ctx, err, "close ledger temp file")
	}
	if err := os.Rename(tmpName, path); err != nil {
		return errors.Wrapf(ctx, err, "rename ledger %s", path)
	}
	return nil
}
