// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package check

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
)

// bucketClauseStart is the clause's own opening words. It is anchored on the
// prose, never a line number, because the declarations beside it move.
const bucketClauseStart = "Both doors into the record share one shape check"

// bucketClauseCommands are the command files that carry the per-bucket shape
// clause. Each is read on its own, so the contract is restated at each call
// site and this guard holds the copies byte-identical.
var bucketClauseCommands = []string{
	"commands/steps/goal-sweep.md",
	"commands/goal-status.md",
}

// runBucketClause ports check-bucket-clause.py: the per-bucket shape clause must
// be carried exactly once and byte-identically in every command that carries it.
func runBucketClause(root string, _ []string, stdout, stderr io.Writer) int {
	type carried struct {
		name string
		line string
	}
	found := make([]carried, 0, len(bucketClauseCommands))
	for _, rel := range bucketClauseCommands {
		line, err := clauseLine(root, rel)
		if err != nil {
			fmt.Fprintf(stderr, "bucket-clause FAILED: %v\n", err)
			return 1
		}
		found = append(found, carried{name: rel, line: line})
	}
	ref := found[0]
	for _, other := range found[1:] {
		if other.line != ref.line {
			fmt.Fprintf(stderr,
				"bucket-clause FAILED: %s and %s disagree — the clause is carried at "+
					"more than one call site and must be byte-identical in all of them\n",
				other.name, ref.name)
			return 1
		}
	}
	fmt.Fprintf(stdout, "bucket-clause ok: %d command(s) carry the clause, byte-identical\n",
		len(bucketClauseCommands))
	return 0
}

// clauseLine returns the single line of path that starts with start, or an error
// naming why it is not exactly one. rel is path relative to the repo root, used
// in the message so it matches the Python script's `relative_to(REPO)`.
func clauseLine(root, rel string) (string, error) {
	data, err := os.ReadFile(filepath.Join(root, rel))
	if err != nil {
		return "", fmt.Errorf("%s does not exist", rel)
	}
	var hits []string
	for _, raw := range strings.Split(string(data), "\n") {
		line := strings.TrimSpace(raw)
		if strings.HasPrefix(line, bucketClauseStart) {
			hits = append(hits, line)
		}
	}
	if len(hits) != 1 {
		return "", fmt.Errorf("%s carries the clause %d times, want 1", rel, len(hits))
	}
	return hits[0], nil
}
