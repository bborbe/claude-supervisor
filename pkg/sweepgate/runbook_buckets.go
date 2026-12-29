// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package sweepgate

import (
	"context"
	"sort"
	"strings"

	"github.com/bborbe/errors"
)

// runbookBucketNames maps each classifier bucket key (the stable machine key
// Bucket returns) to the bucket name the vault's Manager Session runbook
// declares.
//
// The two vocabularies are not the same: the classifier's keys are short and
// internal (`problem`, `ready`, `yours`), while the runbook's declared names are
// the ones the bucket-set record and the drive leg read (`stuck`,
// `ready-to-start`, `👤 YOURS`). A key with no entry here is REFUSED by
// RunbookBucketSets rather than dropped — `other` is the live case: a row the
// classifier could not place has no runbook bucket, and silently omitting it
// would make the record disagree with the tracked set.
var runbookBucketNames = map[string]string{
	"progressing":  "progressing",
	"waiting":      "waiting-on-human",
	"approval":     "waiting-approval",
	"unregistered": "parked-on-unregistered-gate",
	"external":     "waiting-external",
	"declared":     "waiting-declared",
	"hold":         "hold",
	"problem":      "stuck",
	"orphaned":     "orphaned",
	"ready":        "ready-to-start",
	"yours":        "👤 YOURS",
	"done":         "done",
	"backlog":      "backlog",
	"upstream":     "blocked-upstream",
}

// RunbookBucketName returns the runbook bucket name for a classifier bucket key.
//
// ok is false for a key the runbook has no name for (`other`, or any key added
// to the classifier without a runbook counterpart); the caller refuses the write
// rather than dropping the row.
func RunbookBucketName(key string) (string, bool) {
	name, ok := runbookBucketNames[key]
	return name, ok
}

// RunbookBucketSets groups classified rows into the runbook's {bucket: [name]}
// shape, every declared bucket present (an empty list when no row lands there).
//
// It refuses:
//   - an empty row set — a non-empty tracked set always classifies at least one
//     row, so an empty result is a broken read, never a quiet tick;
//   - a row with no name or a duplicate name;
//   - a row whose classifier bucket key has no runbook name;
//   - a mapped runbook name the vault's runbook does not declare.
//
// Every refusal leaves the caller with nothing to write. A row is never dropped
// silently.
func RunbookBucketSets(
	ctx context.Context,
	rows []Row,
	declared map[string]bool,
) (map[string][]string, error) {
	if len(rows) == 0 {
		return nil, errors.Errorf(ctx,
			"classifier returned no rows — refusing to write an empty bucket set")
	}
	sets := make(map[string][]string, len(declared))
	for name := range declared {
		sets[name] = []string{}
	}
	seen := make(map[string]bool, len(rows))
	for _, row := range rows {
		name := strings.TrimSpace(row.Name)
		if name == "" {
			return nil, errors.Errorf(ctx,
				"classifier row carries no name — refusing to write a partial bucket set")
		}
		if seen[name] {
			return nil, errors.Errorf(ctx,
				"classifier returned duplicate row %q — refusing to write a partial bucket set", name)
		}
		seen[name] = true
		runbookName, ok := RunbookBucketName(row.Bucket)
		if !ok {
			return nil, errors.Errorf(ctx,
				"classifier bucket key %q for row %q has no runbook bucket name — refusing to drop the row",
				row.Bucket, name)
		}
		if !declared[runbookName] {
			return nil, errors.Errorf(ctx,
				"classifier bucket %q for row %q maps to %q, which the runbook does not declare",
				row.Bucket, name, runbookName)
		}
		sets[runbookName] = append(sets[runbookName], name)
	}
	for bucket := range sets {
		sort.Strings(sets[bucket])
	}
	return sets, nil
}
