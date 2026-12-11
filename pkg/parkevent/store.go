// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package parkevent

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/bborbe/errors"
	"golang.org/x/sys/unix"
)

// Store is the on-disk watch store: one JSON file per event key.
type Store struct {
	// Dir is the resolved state directory.
	Dir string
}

// NewStore resolves the state directory from `$PARK_EVENT_STATE_DIR`, falling
// back to `~/.claude/state/park-events`.
func NewStore() (*Store, error) {
	if raw := strings.TrimSpace(os.Getenv("PARK_EVENT_STATE_DIR")); raw != "" {
		return &Store{Dir: raw}, nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return nil, errors.Wrap(context.Background(), err, "resolve home directory")
	}
	return &Store{Dir: filepath.Join(home, ".claude", "state", "park-events")}, nil
}

// State reports `("readable", "")`, `("absent", why)` or `("unreadable", why)`.
//
// ⚠️ An absent store is not an empty one, and it is not an unreadable one either.
// `AllWatches` returns nothing when the directory does not exist, and `due` used
// to print "no park watches due" for that and for a genuinely empty store alike,
// so a wake that could not see the store was indistinguishable from a wake with
// nothing to do.
func (s *Store) State() (string, string) {
	info, err := os.Stat(s.Dir)
	if err != nil {
		if os.IsNotExist(err) {
			return StoreAbsent, s.Dir + " does not exist"
		}
		return StoreUnreadable, s.Dir + " could not be read (" + err.Error() + ")"
	}
	if !info.IsDir() {
		return StoreUnreadable, s.Dir + " is not a directory"
	}
	entries, err := os.ReadDir(s.Dir)
	if err != nil {
		return StoreUnreadable, s.Dir + " could not be listed (" + err.Error() + ")"
	}
	_ = entries
	return StoreReadable, ""
}

// Path is the watch file for one event key.
func (s *Store) Path(key string) (string, error) {
	slug, err := Slugify(key)
	if err != nil {
		return "", err
	}
	return filepath.Join(s.Dir, slug+".json"), nil
}

// Read returns one watch, or WatchMissing naming the keys that DO exist.
func (s *Store) Read(ctx context.Context, key string) (*Watch, error) {
	path, err := s.Path(key)
	if err != nil {
		return nil, err
	}
	payload, readErr := os.ReadFile(path)
	if readErr != nil {
		if !os.IsNotExist(readErr) {
			return nil, errors.Wrap(ctx, readErr, "read watch "+path)
		}
		records, _ := s.All()
		known := make([]string, 0, len(records))
		for _, record := range records {
			name := record.Event
			if name == "" {
				name = record.Slug
			}
			if name == "" {
				name = "?"
			}
			known = append(known, name)
		}
		sort.Strings(known)
		return nil, WatchMissing{Key: key, Known: known}
	}
	var record Watch
	if unmarshalErr := json.Unmarshal(payload, &record); unmarshalErr != nil {
		return nil, errors.Wrap(ctx, unmarshalErr, "watch "+path+" is unreadable")
	}
	return &record, nil
}

// All returns every readable watch plus the filenames that would not parse.
//
// A corrupt watch is RETURNED AS A DEFECT, never skipped: `Read` refuses one, so
// swallowing it here would make `due` report "nothing due" while a record holding
// live memberships sat unreadable — an absence manufactured by a read failure,
// which is the one answer this store must never give.
func (s *Store) All() ([]*Watch, []string) {
	entries, err := os.ReadDir(s.Dir)
	if err != nil {
		return nil, nil
	}
	names := make([]string, 0, len(entries))
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".json") {
			continue
		}
		names = append(names, entry.Name())
	}
	sort.Strings(names)
	records := make([]*Watch, 0, len(names))
	corrupt := make([]string, 0)
	for _, name := range names {
		payload, readErr := os.ReadFile(filepath.Join(s.Dir, name))
		if readErr != nil {
			corrupt = append(corrupt, name)
			continue
		}
		var record Watch
		if unmarshalErr := json.Unmarshal(payload, &record); unmarshalErr != nil {
			corrupt = append(corrupt, name)
			continue
		}
		records = append(records, &record)
	}
	return records, corrupt
}

// Write replaces one watch atomically.
//
// The temp name is unique per writer: a fixed `.json.tmp` lets two concurrent
// writers interleave into one file and rename a corrupt record into place.
func (s *Store) Write(ctx context.Context, key string, record *Watch) (string, error) {
	path, err := s.Path(key)
	if err != nil {
		return "", err
	}
	if mkErr := os.MkdirAll(s.Dir, 0o755); mkErr != nil {
		return "", errors.Wrap(ctx, mkErr, "create state dir "+s.Dir)
	}
	payload, marshalErr := json.MarshalIndent(record, "", "  ")
	if marshalErr != nil {
		return "", errors.Wrap(ctx, marshalErr, "encode watch")
	}
	payload = append(payload, '\n')
	if writeErr := atomicWrite(path, payload); writeErr != nil {
		return "", errors.Wrap(ctx, writeErr, "write watch "+path)
	}
	return path, nil
}

// Remove deletes a watch file, ignoring absence.
func (s *Store) Remove(key string) error {
	path, err := s.Path(key)
	if err != nil {
		return err
	}
	if rmErr := os.Remove(path); rmErr != nil && !os.IsNotExist(rmErr) {
		return errors.Wrap(context.Background(), rmErr, "remove watch "+path)
	}
	return nil
}

// Resolve maps an event key given as a description or as its slug back to the
// stored description.
//
// `due` and `list` print the slug first, and a caller copies that token straight
// back into `--event`. The slug cannot be inverted — `Slugify` appends a digest of
// its whole input — so the way back to the record is a lookup across the store,
// never a path computation.
//
// ⚠️ Resolve BEFORE any lock is taken: the lock file is `<slug>.lock`, so a slug
// and its description would otherwise serialise on two different lock files and
// the read-modify-write cycles could interleave.
//
// An unknown key is returned unchanged, because `register` legitimately creates
// one; `release` refuses it at `Read`.
func (s *Store) Resolve(key string) (string, error) {
	normalised := strings.Join(strings.Fields(key), " ")
	path, err := s.Path(normalised)
	if err == nil {
		if _, statErr := os.Stat(path); statErr == nil {
			return normalised, nil
		}
	}
	records, _ := s.All()
	for _, record := range records {
		if record.Slug == normalised && record.Event != "" {
			return record.Event, nil
		}
	}
	return normalised, nil
}

// WithLock serialises a read-modify-write cycle on one event key.
//
// `register` and `release` are read-modify-write cycles over one JSON file. Two
// sessions parking on the same event at the same moment is the EXPECTED case
// here, not an exotic one, so an unlocked cycle loses a membership and the second
// session is silently dropped from the watch it just joined.
func (s *Store) WithLock(ctx context.Context, key string, fn func() error) error {
	slug, err := Slugify(key)
	if err != nil {
		return err
	}
	if mkErr := os.MkdirAll(s.Dir, 0o755); mkErr != nil {
		return errors.Wrap(ctx, mkErr, "create state dir "+s.Dir)
	}
	lockPath := filepath.Join(s.Dir, slug+".lock")
	handle, openErr := os.OpenFile(lockPath, os.O_CREATE|os.O_RDWR, 0o644)
	if openErr != nil {
		return errors.Wrap(ctx, openErr, "open lock "+lockPath)
	}
	defer func() { _ = handle.Close() }()
	if lockErr := unix.Flock(int(handle.Fd()), unix.LOCK_EX); lockErr != nil {
		return errors.Wrap(ctx, lockErr, "lock "+lockPath)
	}
	defer func() { _ = unix.Flock(int(handle.Fd()), unix.LOCK_UN) }()
	return fn()
}

func atomicWrite(path string, payload []byte) error {
	dir := filepath.Dir(path)
	handle, err := os.CreateTemp(dir, "."+filepath.Base(path)+".*")
	if err != nil {
		return err
	}
	tmp := handle.Name()
	if _, writeErr := handle.Write(payload); writeErr != nil {
		_ = handle.Close()
		_ = os.Remove(tmp)
		return writeErr
	}
	if closeErr := handle.Close(); closeErr != nil {
		_ = os.Remove(tmp)
		return closeErr
	}
	if renameErr := os.Rename(tmp, path); renameErr != nil {
		_ = os.Remove(tmp)
		return renameErr
	}
	return nil
}
