// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package sweepgate

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
)

// managerMemo is one pass's memo of the worker-manager records.
//
// SubjectHasManager listed WorkerManagerDir and read every manager record once
// per subject, and CardsForSubject read a producer's record once per card per
// subject: on the v0.577.0 240 s profile (pid 99492) ManagerSubject was 0.10 s
// of the pass, all os.ReadFile. The memo reads each producer's record once and
// answers every subject of the pass from that.
type managerMemo struct {
	subjects map[string]managerSubjectEntry
	// hasManager is built on the first SubjectHasManager call: one directory
	// listing and one record read per manager, not one per subject.
	hasManager     map[string]bool
	hasManagerRead bool
}

type managerSubjectEntry struct {
	subject string
	ok      bool
}

// newManagerMemo builds an empty manager memo for one pass.
func newManagerMemo() *managerMemo {
	return &managerMemo{
		subjects:   map[string]managerSubjectEntry{},
		hasManager: map[string]bool{},
	}
}

// subject returns the subject producerSessionID manages, memoized per pass.
func (m *managerMemo) subject(
	cfg Config,
	producerSessionID string,
) (string, bool) {
	if entry, ok := m.subjects[producerSessionID]; ok {
		return entry.subject, entry.ok
	}
	subject, ok := readManagerSubject(cfg, producerSessionID)
	m.subjects[producerSessionID] = managerSubjectEntry{subject: subject, ok: ok}
	return subject, ok
}

// hasManagerSubject answers whether any manager record names want, listing the
// directory once per pass.
func (m *managerMemo) hasManagerSubject(cfg Config, want string) bool {
	if !m.hasManagerRead {
		m.hasManagerRead = true
		entries, err := os.ReadDir(cfg.WorkerManagerDir)
		if err != nil {
			return false
		}
		for _, entry := range entries {
			if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".json") {
				continue
			}
			sessionID := strings.TrimSuffix(entry.Name(), ".json")
			if subject, ok := m.subject(cfg, sessionID); ok {
				m.hasManager[subject] = true
			}
		}
	}
	return m.hasManager[want]
}

// storeItemsMemo is one pass's read of the attention store.
//
// ReadFeedRecords and OpenCards each fetch the store once per pass; sharing the
// read answers both from one HTTP request and one decode.
type storeItemsMemo struct {
	loaded bool
	cached []storeItem
	ok     bool
}

// newStoreItemsMemo builds an empty store memo for one pass.
func newStoreItemsMemo() *storeItemsMemo {
	return &storeItemsMemo{}
}

// get returns the pass's store read, fetching on first use.
func (m *storeItemsMemo) get(ctx context.Context, storeURL string) ([]storeItem, bool) {
	if !m.loaded {
		m.cached, m.ok = storeItems(ctx, storeURL)
		m.loaded = true
	}
	return m.cached, m.ok
}

// legacyNeedsMemo is one pass's read of the legacy `<sid>.needs.json` files in
// the feed directory.
//
// ReadFeedRecords and OpenCards both list the feed directory and parse every
// `.needs.json` file per pass; sharing one listing and parse halves that work.
type legacyNeedsMemo struct {
	dir     string
	loaded  bool
	records []FeedRecord
}

// newLegacyNeedsMemo builds an empty legacy-needs memo for one pass.
func newLegacyNeedsMemo() *legacyNeedsMemo {
	return &legacyNeedsMemo{}
}

// forDir returns the parsed legacy records in feedDir, reading on first use.
func (m *legacyNeedsMemo) forDir(feedDir string) []FeedRecord {
	if m.loaded && m.dir == feedDir {
		return m.records
	}
	m.dir = feedDir
	m.records = readLegacyNeeds(feedDir)
	m.loaded = true
	return m.records
}

// readLegacyNeeds lists the feed directory once and parses every `.needs.json`
// file it holds. A record without a session id is skipped here, as both
// consumers skipped it.
func readLegacyNeeds(feedDir string) []FeedRecord {
	entries, err := os.ReadDir(feedDir)
	if err != nil {
		return nil
	}
	out := make([]FeedRecord, 0)
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".needs.json") {
			continue
		}
		raw, err := os.ReadFile(filepath.Join(feedDir, entry.Name()))
		if err != nil {
			continue
		}
		var rec FeedRecord
		if err := json.Unmarshal(raw, &rec); err != nil {
			continue
		}
		if rec.SessionID == "" {
			continue
		}
		out = append(out, rec)
	}
	return out
}

// legacyNeedsFor returns the pass's legacy records for cfg.FeedDir, reading
// them directly when no pass memo is set (the one-shot modes).
func legacyNeedsFor(cfg Config) []FeedRecord {
	if cfg.legacyNeeds != nil {
		return cfg.legacyNeeds.forDir(cfg.FeedDir)
	}
	return readLegacyNeeds(cfg.FeedDir)
}

// storeItemsFor returns the pass's store read, fetching directly when no pass
// memo is set (the one-shot modes).
func storeItemsFor(ctx context.Context, cfg Config) ([]storeItem, bool) {
	if cfg.store != nil {
		return cfg.store.get(ctx, cfg.StoreURL)
	}
	return storeItems(ctx, cfg.StoreURL)
}
