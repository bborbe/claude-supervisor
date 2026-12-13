// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package sessioncensus

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"

	"github.com/bborbe/errors"
)

const (
	// DefaultBufferLimit is how many rendered payloads the buffer keeps. At the
	// 60 s cadence that is two hours of outage; older entries are evicted first.
	DefaultBufferLimit = 120
	// bufferSuffix marks a file as a buffered payload.
	bufferSuffix = ".prom"
	// lastSuccessSeries is the gauge each payload carries, and the epoch the
	// flush line reports.
	lastSuccessSeries = "claude_session_census_last_success_timestamp_seconds"
)

// Buffer is the on-disk queue of rendered payloads a failed push could not land.
//
// Each entry is the exposition body byte-for-byte as it would have been pushed,
// so a replay delivers the state captured at that tick rather than a re-render
// made at flush time. The directory is flat and the file name is the entry's own
// capture epoch, so a directory listing sorts oldest to newest without parsing.
type Buffer struct {
	// Dir is the directory the entries live in.
	Dir string
	// Limit is the entry cap; zero means DefaultBufferLimit.
	Limit int
}

// Entry is one buffered payload.
type Entry struct {
	// Path is the entry's file.
	Path string
	// Stamp is the payload's own last-success epoch.
	Stamp int64
	// Hash is the sha256 of the payload body, hex encoded.
	Hash string
}

// Save writes one payload and evicts the oldest entries beyond the limit.
func (b *Buffer) Save(ctx context.Context, body string) (Entry, error) {
	dir := b.dir()
	if dir == "" {
		return Entry{}, errors.Errorf(ctx, "no buffer directory configured")
	}
	if err := os.MkdirAll(dir, 0o750); err != nil {
		return Entry{}, errors.Wrapf(ctx, err, "create buffer directory %s", dir)
	}
	stamp := lastSuccessOf(body)
	hash := hashOf(body)
	entry := Entry{
		// The name carries the capture epoch first so a directory listing sorts
		// oldest to newest, and the hash so two bodies captured in the same
		// second do not overwrite each other.
		Path:  filepath.Join(dir, fmt.Sprintf("%020d-%s%s", stamp, hash[:12], bufferSuffix)),
		Stamp: stamp,
		Hash:  hash,
	}
	if err := writeAtomic(ctx, entry.Path, []byte(body)); err != nil {
		return Entry{}, errors.Wrapf(ctx, err, "write buffer entry %s", entry.Path)
	}
	if err := b.evict(ctx); err != nil {
		return entry, err
	}
	return entry, nil
}

// Entries lists the buffered payloads oldest first.
func (b *Buffer) Entries(ctx context.Context) ([]Entry, error) {
	dir := b.dir()
	if dir == "" {
		return nil, nil
	}
	names, err := os.ReadDir(dir)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, errors.Wrapf(ctx, err, "read buffer directory %s", dir)
	}
	entries := make([]Entry, 0, len(names))
	for _, name := range names {
		if name.IsDir() || !strings.HasSuffix(name.Name(), bufferSuffix) {
			continue
		}
		path := filepath.Join(dir, name.Name())
		body, err := os.ReadFile(path) //nolint:gosec // the path is built from our own directory
		if err != nil {
			return nil, errors.Wrapf(ctx, err, "read buffer entry %s", path)
		}
		entries = append(entries, Entry{
			Path:  path,
			Stamp: lastSuccessOf(string(body)),
			Hash:  hashOf(string(body)),
		})
	}
	sort.Slice(entries, func(i, j int) bool {
		if entries[i].Stamp != entries[j].Stamp {
			return entries[i].Stamp < entries[j].Stamp
		}
		return entries[i].Hash < entries[j].Hash
	})
	return entries, nil
}

// Len reports how many payloads are buffered.
func (b *Buffer) Len(ctx context.Context) int {
	entries, err := b.Entries(ctx)
	if err != nil {
		return 0
	}
	return len(entries)
}

// Remove deletes one entry after its replay landed.
func (b *Buffer) Remove(ctx context.Context, entry Entry) error {
	if entry.Path == "" {
		return nil
	}
	if err := os.Remove(entry.Path); err != nil && !os.IsNotExist(err) {
		return errors.Wrapf(ctx, err, "remove buffer entry %s", entry.Path)
	}
	return nil
}

// evict drops the oldest entries beyond the limit.
func (b *Buffer) evict(ctx context.Context) error {
	entries, err := b.Entries(ctx)
	if err != nil {
		return err
	}
	limit := b.limit()
	for len(entries) > limit {
		if err := b.Remove(ctx, entries[0]); err != nil {
			return err
		}
		entries = entries[1:]
	}
	return nil
}

// dir is the configured directory.
func (b *Buffer) dir() string {
	return b.Dir
}

// limit is the configured cap, defaulting to DefaultBufferLimit.
func (b *Buffer) limit() int {
	if b.Limit <= 0 {
		return DefaultBufferLimit
	}
	return b.Limit
}

// writeAtomic writes the payload to a temp file, syncs it, and renames it into
// place, so a crash can never leave a truncated entry that would replay a
// partial body. A leftover `.tmp` is invisible to Entries, which reads only
// `*.prom`.
func writeAtomic(ctx context.Context, path string, body []byte) error {
	tmp := path + ".tmp"
	out, err := os.OpenFile(tmp, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return errors.Wrap(ctx, err, "create buffer tmp")
	}
	if _, err := out.Write(body); err != nil {
		_ = out.Close()
		return errors.Wrap(ctx, err, "write buffer tmp")
	}
	// fsync before the rename: without it a crash can leave the entry empty
	// while the rename already happened.
	if err := out.Sync(); err != nil {
		_ = out.Close()
		return errors.Wrap(ctx, err, "sync buffer tmp")
	}
	if err := out.Close(); err != nil {
		return errors.Wrap(ctx, err, "close buffer tmp")
	}
	if err := os.Rename(tmp, path); err != nil {
		return errors.Wrap(ctx, err, "replace buffer entry")
	}
	return nil
}

// hashOf is the hex sha256 of a payload body.
func hashOf(body string) string {
	sum := sha256.Sum256([]byte(body))
	return hex.EncodeToString(sum[:])
}

// lastSuccessOf reads the payload's own last-success epoch. A body without the
// gauge reports zero, which sorts it first rather than dropping it.
func lastSuccessOf(body string) int64 {
	for _, line := range strings.Split(body, "\n") {
		rest, ok := strings.CutPrefix(line, lastSuccessSeries+" ")
		if !ok {
			continue
		}
		value, err := strconv.ParseInt(strings.TrimSpace(rest), 10, 64)
		if err != nil {
			return 0
		}
		return value
	}
	return 0
}
