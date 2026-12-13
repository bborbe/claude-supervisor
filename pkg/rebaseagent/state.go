// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package rebaseagent

import (
	"encoding/json"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// RecordPrefix marks the machine-readable run line.
const RecordPrefix = "record: "

// StateKeep is how many runs the state directory retains.
const StateKeep = 50

// StateStamp is the state file's name format.
const StateStamp = "2006-01-02T15-04-05Z"

// RecordLine is one machine-readable line naming the run, its trigger and every row.
//
// ⚠️ **Single-line and fixed-prefix on purpose:** the readers are `kubectl logs` and `grep`
// against a pod that no longer exists, and a pretty-printed blob is unusable through either.
func RecordLine(payload map[string]any, path string) string {
	line := map[string]any{
		"agent":        "rebase-agent",
		"generated_at": payload["generated_at"],
		"trigger":      payload["trigger"],
		"state":        path,
		"errors":       payload["errors"],
		"rows":         payload["rows"],
	}
	encoded, err := json.Marshal(line)
	if err != nil {
		return RecordPrefix + "{}"
	}
	return RecordPrefix + string(encoded)
}

// PruneState keeps the newest `keep` run files, deleting older ones.
//
// ⚠️ **`latest.json` is never pruned** — it is the pointer a later run reads, not a run.
func PruneState(directory string, keep int) error {
	entries, err := os.ReadDir(directory)
	if err != nil {
		return err
	}
	var runs []string
	for _, entry := range entries {
		name := entry.Name()
		if entry.IsDir() || !strings.HasSuffix(name, ".json") || name == "latest.json" {
			continue
		}
		runs = append(runs, name)
	}
	if len(runs) <= keep {
		return nil
	}
	sort.Strings(runs)
	for _, name := range runs[:len(runs)-keep] {
		if err := os.Remove(filepath.Join(directory, name)); err != nil {
			return err
		}
	}
	return nil
}

// StatePath is the per-run state file for `now`.
func StatePath(directory string, now time.Time) string {
	return filepath.Join(directory, now.UTC().Format(StateStamp)+".json")
}
