// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"os"
	"strings"
	"testing"
	"time"
)

// flaggedEligibleFixtureRow is one captured row from scripts/flagged-rows.py's
// eligible(block, kind, today). Block is a pointer because the Python's None
// (unreadable page) is JSON null.
type flaggedEligibleFixtureRow struct {
	Name   string  `json:"name"`
	Block  *string `json:"block"`
	Kind   string  `json:"kind"`
	Now    string  `json:"now"`
	Want   string  `json:"want"`
	Stderr string  `json:"stderr"`
}

// TestFlaggedEligibleParity replays the captured Python output for eligible()
// against the Go port. The fixture was captured from the Python by
// testdata/capture_flagged_eligible.py before this port existed.
func TestFlaggedEligibleParity(t *testing.T) {
	rows := readFlaggedEligibleFixture(t)
	seen := map[string]bool{}
	for _, row := range rows {
		seen[row.Name] = true
		t.Run(row.Name, func(t *testing.T) { assertFlaggedEligible(t, row) })
	}
	// A trimmed fixture must not pass silently: name the branches the port owes.
	for _, name := range []string{
		"unreadable-page",
		"not-flagged",
		"task-quoted-flag-not-set",
		"goal-quoted-flag-set",
		"agent-set-flag-still-eligible",
		"status-next",
		"status-missing",
		"defer-future-deferred",
		"defer-invalid-withheld",
		"defer-today-midnight-due",
	} {
		if !seen[name] {
			t.Fatalf("fixture is missing branch row %q", name)
		}
	}
}

func readFlaggedEligibleFixture(t *testing.T) []flaggedEligibleFixtureRow {
	t.Helper()
	file, err := os.Open("testdata/flagged_eligible_golden.jsonl")
	if err != nil {
		t.Fatalf("open fixture: %v", err)
	}
	defer file.Close()

	var rows []flaggedEligibleFixtureRow
	scanner := bufio.NewScanner(file)
	scanner.Buffer(make([]byte, 0, 64*1024), 1024*1024)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}
		var row flaggedEligibleFixtureRow
		if err := json.Unmarshal([]byte(line), &row); err != nil {
			t.Fatalf("decode fixture row %d: %v", len(rows)+1, err)
		}
		rows = append(rows, row)
	}
	if err := scanner.Err(); err != nil {
		t.Fatalf("scan fixture: %v", err)
	}
	if len(rows) == 0 {
		t.Fatal("fixture is empty")
	}
	return rows
}

func assertFlaggedEligible(t *testing.T, row flaggedEligibleFixtureRow) {
	t.Helper()
	now, err := time.Parse(time.RFC3339, row.Now)
	if err != nil {
		t.Fatalf("parse now %q: %v", row.Now, err)
	}
	// Python's None is Go's "" — the spelling FlaggedReadBlock returns for an
	// unreadable page or a page with no frontmatter.
	block := ""
	if row.Block != nil {
		block = *row.Block
	}
	var warn bytes.Buffer
	got := FlaggedEligible(context.Background(), block, row.Kind, now, &warn)
	if got != row.Want {
		t.Fatalf("reason = %q, want %q", got, row.Want)
	}
	if warn.String() != row.Stderr {
		t.Fatalf("warn = %q, want %q", warn.String(), row.Stderr)
	}
}
