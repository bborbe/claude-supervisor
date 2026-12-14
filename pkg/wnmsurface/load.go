// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package wnmsurface

import (
	"bufio"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"

	"github.com/bborbe/errors"
)

// Load returns the attention records for one suffix, minus the caller's own.
//
// A session is never its own attention item: its gate is already in front of the
// operator in its own pane, and listing it makes a manager surface its own question
// as a peer's. `me` is the caller's session id; empty means no exclusion.
//
// `source` is the primary read (the store, or LoadEvents as its fallback). For the
// `needs` suffix those records are the authoritative set; the legacy
// `<sid>.<suffix>.json` snapshots are merged only for sessions the primary did not
// cover, because a snapshot for an already-covered session is a stale duplicate and
// merging it re-adds a row the primary already resolved.
//
// This mirrors `load()` in `scripts/who-needs-me.py`.
func Load(
	ctx context.Context,
	suffix string,
	me string,
	source []Record,
	stateDir string,
) ([]Record, error) {
	out := make([]Record, 0, len(source))
	covered := make(map[string]struct{}, len(source))

	if suffix == "needs" {
		for _, rec := range source {
			if me != "" && rec.SessionID == me {
				continue
			}
			covered[rec.SessionID] = struct{}{}
			out = append(out, rec)
		}
	}

	paths, err := filepath.Glob(filepath.Join(stateDir, "*."+suffix+".json"))
	if err != nil {
		return nil, errors.Wrapf(ctx, err, "glob %s snapshots", suffix)
	}
	for _, path := range paths {
		rec, ok, err := readSnapshot(ctx, path)
		if err != nil {
			return nil, err
		}
		if !ok {
			continue
		}
		if me != "" && rec.SessionID == me {
			continue
		}
		if _, ok := covered[rec.SessionID]; ok {
			continue
		}
		out = append(out, rec)
	}
	return out, nil
}

// LoadEvents folds each session's append-only event log into its currently-open
// items.
//
// An `open` line carries the item, a `close` line carries only the item id it
// clears. `State` is reconstructed here rather than read from the record, so the
// downstream classification keeps working against the new format. A malformed line
// is skipped, not fatal: the hook appends while this reads, so a torn final line is
// expected rather than exceptional.
func LoadEvents(ctx context.Context, stateDir string) ([]Record, error) {
	paths, err := filepath.Glob(filepath.Join(stateDir, "*.events.jsonl"))
	if err != nil {
		return nil, errors.Wrapf(ctx, err, "glob event logs")
	}
	out := make([]Record, 0)
	for _, path := range paths {
		opened := make(map[string]Record)
		closed := make(map[string]struct{})
		order := make([]string, 0)
		if err := scanEventLog(ctx, path, opened, closed, &order); err != nil {
			return nil, err
		}
		// Emit in log order, never in map order: Go randomises map iteration, and
		// the reference preserves the order the items were opened in. A caller that
		// renders the list would otherwise reshuffle between identical runs.
		for _, itemID := range order {
			rec := opened[itemID]
			if _, ok := closed[itemID]; ok {
				rec.State = "answered"
			} else {
				rec.State = "open"
			}
			rec.Replayed = true
			out = append(out, rec)
		}
	}
	return out, nil
}

func scanEventLog(ctx context.Context, path string, opened map[string]Record, closed map[string]struct{}, order *[]string) error {
	file, err := os.Open(path)
	if err != nil {
		return nil // an unreadable log is skipped, matching the reference
	}
	defer func() { _ = file.Close() }()

	scanner := bufio.NewScanner(file)
	scanner.Buffer(make([]byte, 0, 64*1024), 16*1024*1024)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}
		var header struct {
			Type string `json:"type"`
		}
		if err := json.Unmarshal([]byte(line), &header); err != nil {
			continue
		}
		// The record is decoded separately, never embedded beside `type`: `Record`
		// implements UnmarshalJSON, and an embedded *Record* promotes that method
		// to the anonymous struct, so a combined decode hands the whole line to it
		// and leaves `Type` empty — every line then reads as a close.
		var record Record
		if err := json.Unmarshal([]byte(line), &record); err != nil {
			continue
		}
		if record.ItemID == "" {
			continue
		}
		if header.Type == "open" {
			if _, seen := opened[record.ItemID]; !seen {
				*order = append(*order, record.ItemID)
			}
			opened[record.ItemID] = record
		} else {
			closed[record.ItemID] = struct{}{}
		}
	}
	if err := scanner.Err(); err != nil {
		return errors.Wrapf(ctx, err, "read event log %s", path)
	}
	return nil
}

func readSnapshot(ctx context.Context, path string) (Record, bool, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return Record{}, false, nil // an unreadable snapshot is skipped
	}
	var rec Record
	if err := json.Unmarshal(raw, &rec); err != nil {
		return Record{}, false, nil
	}
	return rec, true, nil
}
