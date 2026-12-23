// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package parkevent

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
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

// normaliseKey trims and collapses whitespace the way Slugify does, so a key
// and the same event text with different spacing name the same watch. A
// `park_event` value copied off a page names it too, structured suffix or not.
func normaliseKey(key string) string {
	return strings.Join(strings.Fields(stripWakeField(key)), " ")
}

// slugTokenPattern matches the shape Slugify produces: lowercase alphanumerics
// and hyphens only. A key is statted directly only when it matches, so a key
// carrying path separators or `..` can never reach a file outside the store.
var slugTokenPattern = regexp.MustCompile(`^[a-z0-9][a-z0-9-]*$`)

// Path is the watch file for one key: a stored slug resolves to its own file by
// a single stat; an event text resolves to the record that carries it (its
// stored slug); anything else falls back to the file Slugify(key) would create.
//
// ⚠️ A re-parked watch keeps its original slug while its Event text changes, so
// the event text alone no longer derives the filename. Looking the record up by
// its stored slug (or by its current event text) is what keeps the record
// reachable after a re-park; a pure Slugify(event) would miss the file, mint a
// duplicate on a second re-park, and break release.
//
// ⚠️ The direct-stat branch is gated on slugTokenPattern: without that gate a
// key like "../../settings" would join out of the store directory and Write
// could overwrite an arbitrary JSON file on disk.
func (s *Store) Path(key string) (string, error) {
	normalised := normaliseKey(key)
	if normalised == "" {
		return "", ErrEmptyEventKey
	}
	if slugTokenPattern.MatchString(normalised) {
		direct := filepath.Join(s.Dir, normalised+".json")
		if _, statErr := os.Stat(direct); statErr == nil {
			return direct, nil
		}
	}
	records, _ := s.All()
	for _, record := range records {
		// ⚠️ Validate the stored slug before joining it: a corrupted or crafted
		// record whose slug carries path separators must not reach a file outside
		// the store directory.
		if !slugTokenPattern.MatchString(record.Slug) {
			continue
		}
		if normaliseKey(record.Event) == normalised {
			return filepath.Join(s.Dir, record.Slug+".json"), nil
		}
	}
	slug, err := Slugify(normalised)
	if err != nil {
		return "", err
	}
	return filepath.Join(s.Dir, slug+".json"), nil
}

// Find returns the stored watch a key names — by its stored slug or by its
// event text — or nil when none does. The slug match is checked first, matching
// Path and Resolve.
//
// A caller that resolves an existing record should use the record's stored Slug
// as its key: the event text is rewritten on every re-park, the slug never is.
func (s *Store) Find(key string) *Watch {
	normalised := normaliseKey(key)
	if normalised == "" {
		return nil
	}
	records, _ := s.All()
	for _, record := range records {
		if record.Slug == normalised && slugTokenPattern.MatchString(record.Slug) {
			return record
		}
	}
	for _, record := range records {
		if !slugTokenPattern.MatchString(record.Slug) {
			continue
		}
		if normaliseKey(record.Event) == normalised {
			return record
		}
	}
	return nil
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

// FindBySubject returns the most recently rechecked watch carrying the given
// subject — due or not — or nil.
//
// ONE WATCH PER SUBJECT. The event text is not a usable identity across a
// re-park: it embeds the defer instant, so the new text slugs to a different
// file and the old watch is left behind as a second record. Matching by subject
// regardless of the recheck state is what makes a re-defer while the watch is
// still future, and a second concurrent re-park that starts after the first has
// moved the recheck forward, reuse the same record instead of minting another.
func (s *Store) FindBySubject(subject string) *Watch {
	if strings.TrimSpace(subject) == "" {
		return nil
	}
	records, _ := s.All()
	var found *Watch
	var foundAt time.Time
	for _, record := range records {
		if record.Subject != subject || !slugTokenPattern.MatchString(record.Slug) {
			continue
		}
		when, err := ParseInstant(record.RecheckAt, "recheck_at")
		// An unparseable recheck_at is treated as DUE here, matching
		// registerLocked's heldInstant nil-means-due rule, so a malformed record
		// is reused rather than left behind as a second watch.
		if err == nil && when.After(foundAt) {
			found, foundAt = record, when
		} else if err != nil && found == nil {
			found = record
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
	normalised := normaliseKey(key)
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
		if normaliseKey(record.Event) == normalised {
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
	path, err := s.Path(key)
	if err != nil {
		return err
	}
	return s.withLockFile(ctx, strings.TrimSuffix(path, ".json")+".lock", fn)
}

// WithSubjectLock serialises the resolve-then-lock window for one subject.
//
// The watch key is chosen before the watch lock can be taken (it may be a new
// event text that has no file yet), so two registers of one subject could both
// miss the existing watch and mint two records. This outer, subject-scoped lock
// closes that window; it is always taken before the watch lock, never after, so
// the two locks cannot deadlock.
func (s *Store) WithSubjectLock(ctx context.Context, subject string, fn func() error) error {
	normalised := normaliseKey(subject)
	if normalised == "" {
		return fn()
	}
	slug, err := Slugify("subject:" + normalised)
	if err != nil {
		return err
	}
	// The leading underscore keeps this filename structurally outside the watch
	// lock namespace (`<slug>.lock`, whose slug is [a-z0-9-] only), so a subject
	// lock can never collide with a watch lock and self-deadlock flock.
	return s.withLockFile(ctx, filepath.Join(s.Dir, "_"+slug+".lock"), fn)
}

// WithTryLock is WithLock for a caller that must not wait: a watch another process
// is writing is an error, and fn does not run.
func (s *Store) WithTryLock(ctx context.Context, key string, fn func() error) error {
	path, err := s.Path(key)
	if err != nil {
		return err
	}
	return s.lockFile(ctx, strings.TrimSuffix(path, ".json")+".lock", unix.LOCK_EX|unix.LOCK_NB, fn)
}

func (s *Store) withLockFile(ctx context.Context, lockPath string, fn func() error) error {
	return s.lockFile(ctx, lockPath, unix.LOCK_EX, fn)
}

func (s *Store) lockFile(ctx context.Context, lockPath string, how int, fn func() error) error {
	if mkErr := os.MkdirAll(s.Dir, 0o750); mkErr != nil {
		return errors.Wrap(ctx, mkErr, "create state dir "+s.Dir)
	}
	handle, openErr := os.OpenFile(lockPath, os.O_CREATE|os.O_RDWR, 0o600)
	if openErr != nil {
		return errors.Wrap(ctx, openErr, "open lock "+lockPath)
	}
	defer func() { _ = handle.Close() }()
	if lockErr := unix.Flock(int(handle.Fd()), how); lockErr != nil {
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
