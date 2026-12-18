// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

//go:build !windows

package parknudge

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"syscall"

	"github.com/bborbe/errors"
)

// DefaultLedgerPath returns where the suppression ledger lives when no path is
// given: the service state root
// `$XDG_STATE_HOME/claude-supervisor/park-nudge/ledger.json`, else
// `~/.local/state/claude-supervisor/park-nudge/ledger.json` — the same path
// the former `scripts/park-nudge.py`'s `DEFAULT_STATE` resolved. An empty string means the
// home directory could not be resolved; callers must treat that as an error
// rather than writing a relative path into the cwd.
//
// ⚠️ A function, not a var resolved at init, so `XDG_STATE_HOME` is honoured per
// call and the two halves (this port and the former Python script) agreed
// whenever the variable was set or changed in-process.
func DefaultLedgerPath() string {
	if xdg := strings.TrimSpace(os.Getenv("XDG_STATE_HOME")); xdg != "" {
		return filepath.Join(xdg, "claude-supervisor", "park-nudge", "ledger.json")
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	return filepath.Join(home, ".local", "state", "claude-supervisor", "park-nudge", "ledger.json")
}

// LegacyLedgerPath is where the ledger lived before the move off the shared
// `~/.claude/state` root: `~/.claude/state/park-nudge/ledger.json`.
//
// The reader falls back to it when the default path does not exist yet, so a
// ledger written before the move still suppresses its nudges; the next write
// lands at the new path, which is the migration.
func LegacyLedgerPath() string {
	home, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	return filepath.Join(home, ".claude", "state", "park-nudge", "ledger.json")
}

// ReadLedger reads the suppression ledger.
//
// A missing file is an empty ledger, not an error: the first run has nothing to
// suppress. A file that exists but is not a JSON object IS an error — an
// unreadable ledger must never read as "nothing was nudged", because that would
// re-nudge every session in its current episode.
func ReadLedger(ctx context.Context, path string) (Ledger, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return Ledger{}, nil
		}
		return nil, errors.Wrapf(ctx, err, "read ledger %q failed", path)
	}
	if len(data) == 0 {
		// An empty file is not "nothing was nudged": a zero-byte ledger cannot be
		// parsed as an object, and reading it as empty would re-nudge every session
		// in its current episode. The reference raises here and exits 2.
		return nil, errors.Errorf(ctx, "ledger %q is not an object", path)
	}
	ledger := Ledger{}
	if unmarshalErr := json.Unmarshal(data, &ledger); unmarshalErr != nil {
		return nil, errors.Wrapf(ctx, unmarshalErr, "ledger %q is not an object", path)
	}
	if ledger == nil {
		return nil, errors.Errorf(ctx, "ledger %q is not an object", path)
	}
	return ledger, nil
}

// WriteLedger replaces the suppression ledger atomically.
//
// The write goes to a temp file in the SAME directory and is renamed into place,
// so a reader never sees a half-written ledger and a crash mid-write leaves the
// previous one intact.
func WriteLedger(ctx context.Context, path string, ledger Ledger) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o750); err != nil {
		return errors.Wrapf(ctx, err, "create ledger dir %q failed", dir)
	}
	if ledger == nil {
		ledger = Ledger{}
	}
	data, err := json.MarshalIndent(ledger, "", " ")
	if err != nil {
		return errors.Wrapf(ctx, err, "marshal ledger failed")
	}
	tmp, err := os.CreateTemp(dir, ".ledger-*")
	if err != nil {
		return errors.Wrapf(ctx, err, "create ledger temp failed")
	}
	tmpName := tmp.Name()
	defer os.Remove(tmpName)
	if _, writeErr := tmp.Write(data); writeErr != nil {
		_ = tmp.Close()
		return errors.Wrapf(ctx, writeErr, "write ledger temp failed")
	}
	if closeErr := tmp.Close(); closeErr != nil {
		return errors.Wrapf(ctx, closeErr, "close ledger temp failed")
	}
	if renameErr := os.Rename(tmpName, path); renameErr != nil {
		return errors.Wrapf(ctx, renameErr, "rename ledger into place failed")
	}
	return nil
}

// WithLedgerLock runs fn while holding an exclusive lock on the ledger.
//
// The lock is a sidecar `<path>.lock` file rather than the ledger itself, because
// the ledger is replaced by rename and a lock on a replaced inode protects
// nothing. The CLI evaluates and writes inside this lock so two concurrent ticks
// cannot both read the same "not yet nudged" ledger and both send.
func WithLedgerLock(ctx context.Context, path string, fn func(ctx context.Context) error) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o750); err != nil {
		return errors.Wrapf(ctx, err, "create ledger dir %q failed", dir)
	}
	f, err := os.OpenFile(path+".lock", os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return errors.Wrapf(ctx, err, "open ledger lock failed")
	}
	defer f.Close()
	if lockErr := syscall.Flock(int(f.Fd()), syscall.LOCK_EX); lockErr != nil {
		return errors.Wrapf(ctx, lockErr, "lock ledger failed")
	}
	defer func() { _ = syscall.Flock(int(f.Fd()), syscall.LOCK_UN) }()
	return fn(ctx)
}
