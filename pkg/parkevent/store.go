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
	"time"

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
func NewStore(ctx context.Context) (*Store, error) {
	if raw := strings.TrimSpace(os.Getenv("PARK_EVENT_STATE_DIR")); raw != "" {
		return &Store{Dir: raw}, nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return nil, errors.Wrap(ctx, err, "resolve home directory")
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
	if _, err := os.ReadDir(s.Dir); err != nil {
		return StoreUnreadable, s.Dir + " could not be listed (" + err.Error() + ")"
	}
	return StoreReadable, ""
}

// recordSlug returns the filename token a key resolves to: the stored record's
// own Slug when one matches the key as its event text or as its slug, else
// Slugify(key).
//
// A re-parked watch keeps its original slug while its Event text changes, so the
// event text alone no longer derives the filename — every file operation must
// find the record by its stored slug or the record becomes unreachable by its
// own event text (a second re-park would mint a duplicate file, and release by
// slug or event text would miss it).
func (s *Store) recordSlug(key string) (string, error) {
	normalised := strings.Join(strings.Fields(key), " ")
	if normalised == "" {
		return "", ErrEmptyEventKey
	}
	records, _ := s.All()
	for _, record := range records {
		if record.Slug == "" {
			continue
		}
		if record.Event == normalised || record.Slug == normalised {
			return record.Slug, nil
		}
	}
	return Slugify(key)
}

// Path is the watch file for one event key.
func (s *Store) Path(key string) (string, error) {
	slug, err := s.recordSlug(key)
	if err != nil {
		return "", err
	}
	return filepath.Join(s.Dir, slug+".json"), nil
}

// Read returns one watch, or WatchMissingError naming the keys that DO exist.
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
		return nil, WatchMissingError{Key: key, Known: known}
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
	if mkErr := os.MkdirAll(s.Dir, 0o750); mkErr != nil {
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
func (s *Store) Remove(ctx context.Context, key string) error {
	path, err := s.Path(key)
	if err != nil {
		return err
	}
	if rmErr := os.Remove(path); rmErr != nil && !os.IsNotExist(rmErr) {
		return errors.Wrap(ctx, rmErr, "remove watch "+path)
	}
	return nil
}

// FindDueBySubject returns the most recently rechecked watch carrying the given
// subject whose recheck instant has passed, or nil.
//
// A re-park of a subject whose watch has come due reuses that record in place.
// The event text is not a usable identity across a re-park: it embeds the defer
// instant, so the new text slugs to a different file and the old due watch is
// left behind as a second record.
func (s *Store) FindDueBySubject(subject string, now time.Time) *Watch {
	if strings.TrimSpace(subject) == "" {
		return nil
	}
	records, _ := s.All()
	var found *Watch
	var foundAt time.Time
	for _, record := range records {
		if record.Subject != subject {
			continue
		}
		when, err := ParseInstant(record.RecheckAt, "recheck_at")
		if err != nil || when.After(now) {
			continue
		}
		if found == nil || when.After(foundAt) {
			found, foundAt = record, when
		}
	}
	return found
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
	records, _ := s.All()
	// A slug names the record directly; return its stored event text. Checked
	// first because a re-parked record's event text no longer slugifies to its
	// filename, so the file check below cannot find it.
	for _, record := range records {
		if record.Slug == normalised && record.Event != "" {
			return record.Event, nil
		}
	}
	for _, record := range records {
		if record.Event == normalised {
			return normalised, nil
		}
	}
	path, err := s.Path(normalised)
	if err == nil {
		if _, statErr := os.Stat(path); statErr == nil {
			return normalised, nil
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
	slug, err := s.recordSlug(key)
	if err != nil {
		return err
	}
	if mkErr := os.MkdirAll(s.Dir, 0o750); mkErr != nil {
		return errors.Wrap(ctx, mkErr, "create state dir "+s.Dir)
	}
	lockPath := filepath.Join(s.Dir, slug+".lock")
	handle, openErr := os.OpenFile(lockPath, os.O_CREATE|os.O_RDWR, 0o600)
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
