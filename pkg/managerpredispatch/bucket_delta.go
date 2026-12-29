// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package managerpredispatch

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"sort"
	"strings"

	"github.com/bborbe/claude-supervisor/pkg/sweepgate"
)

// SnapshotTask is the per-task record the loop snapshot carries. The snapshot
// writes more fields; these are the two the bucket delta reads.
//
// ⚠️ `Bucket` is the bucket KEY (`progressing`, `orphaned`, `waiting`, …) the
// row held when the snapshot was taken. A snapshot written before this field
// existed carries no `bucket` key, which is why an empty value reads as
// UNCOMPUTABLE in the delta rather than as "unchanged".
type SnapshotTask struct {
	Bucket   string `json:"bucket"`
	Liveness string `json:"liveness"`
}

// LoopSnapshot is the prior-snapshot shape the bucket delta reads.
type LoopSnapshot struct {
	RecordedAt string                  `json:"recorded_at"`
	Tasks      map[string]SnapshotTask `json:"tasks"`
}

// BucketMove is one tracked row whose bucket key differs from the prior
// snapshot's record.
type BucketMove struct {
	Name string
	From string
	To   string
}

// BucketMoves compares the prior snapshot's per-task bucket with this tick's
// classifier rows.
//
// ⚠️ **A bucket move is a move even when no task file changed.** The bucket
// classification consumes the liveness verdict, so a row whose session dies or
// is resumed moves bucket with zero task-file writes — the tick-145 case
// (`⚠️ ORPHANED` → `🔄 progressing`) the sweep reader's delta once rendered as
// `no change`. Comparing the snapshot's `bucket` (written from the classifier's
// own rows) against this tick's rows is what makes that move visible without
// re-deriving the classification.
//
// A row present only in `rows` is an arrival, not a move, and is skipped. A row
// whose prior record carries no `bucket` cannot be compared: `comparable` stays
// false unless at least one shared row carries a bucket, so an old snapshot
// reads as uncomputable rather than as a false `no change`.
func BucketMoves(prior map[string]SnapshotTask, rows []sweepgate.Row) (moves []BucketMove, comparable bool) {
	byName := make(map[string]sweepgate.Row, len(rows))
	names := make([]string, 0, len(rows))
	for _, row := range rows {
		if _, seen := byName[row.Name]; !seen {
			names = append(names, row.Name)
		}
		byName[row.Name] = row
	}
	sort.Strings(names)
	moves = make([]BucketMove, 0)
	for _, name := range names {
		row := byName[name]
		previous, ok := prior[name]
		if !ok || previous.Bucket == "" {
			continue
		}
		comparable = true
		if previous.Bucket != row.Bucket {
			moves = append(moves, BucketMove{Name: name, From: previous.Bucket, To: row.Bucket})
		}
	}
	return moves, comparable
}

// RenderBucketDelta renders the bucket-delta line the sweep reader pastes into
// its Delta line.
//
// `no change` is returned only when the prior snapshot was comparable and no
// row moved; an uncomparable snapshot renders `uncomputable` so the reader can
// never mistake it for a quiet tick.
func RenderBucketDelta(moves []BucketMove, comparable bool) string {
	if !comparable {
		return "uncomputable — the prior snapshot carries no per-task bucket field"
	}
	if len(moves) == 0 {
		return "no change"
	}
	parts := make([]string, 0, len(moves))
	for _, move := range moves {
		parts = append(parts, fmt.Sprintf("%s: %s → %s", move.Name, move.From, move.To))
	}
	return strings.Join(parts, "; ")
}

// runBucketDelta prints the bucket delta between a prior loop snapshot and this
// tick's classifier rows.
//
// The reader's Delta line is prose it composes; this mode is the model-free
// verdict it copies, so a bucket move on a liveness-only change can no longer
// read `no change`. It writes nothing and reads only the snapshot path it was
// handed and the classifier rows `--write-buckets` staged this tick.
func runBucketDelta(ctx context.Context, snapshotPath, subject string, stdout, stderr io.Writer) int {
	if snapshotPath == "" {
		fmt.Fprintln(stderr, "--bucket-delta requires --snapshot <prior-snapshot-path>")
		return exitUsage
	}
	snapshot, reason := loadLoopSnapshot(snapshotPath)
	if reason != "" {
		fmt.Fprintf(stderr, "bucket-delta: prior snapshot unreadable (%s)\n", reason)
		return exitUsage
	}
	rowsRaw, err := readFileWithLegacy(classifierRowsPath(subject))
	if err != nil {
		fmt.Fprintf(stderr,
			"bucket-delta: no classifier rows for this tick (%s) — run --write-buckets first\n", err.Error())
		return exitUsage
	}
	var artifact classifierRowsArtifact
	if err := json.Unmarshal(rowsRaw, &artifact); err != nil {
		fmt.Fprintf(stderr, "bucket-delta: classifier rows unparseable (%s)\n", err.Error())
		return exitUsage
	}
	moves, comparable := BucketMoves(snapshot.Tasks, artifact.Rows)
	fmt.Fprintf(stdout, "bucket-delta: %s\n", RenderBucketDelta(moves, comparable))
	return exitNoChange
}

// loadLoopSnapshot reads the prior loop snapshot, returning a reason when the
// file cannot be read or parsed.
func loadLoopSnapshot(path string) (LoopSnapshot, string) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return LoopSnapshot{}, err.Error()
	}
	var snapshot LoopSnapshot
	if err := json.Unmarshal(raw, &snapshot); err != nil {
		return LoopSnapshot{}, err.Error()
	}
	return snapshot, ""
}
