// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package goalsdeclaration

import (
	"bufio"
	"encoding/json"
	"os"
	"reflect"
	"testing"
)

// helperCase is one row of testdata/goal_helpers_golden.jsonl, captured from
// scripts/goals-declaration.py before the script is deleted. `helper` names the Python def
// (and therefore the Go function) the row asserts, so every ported def has a row of its own
// rather than being covered only through GoalNames.
type helperCase struct {
	Helper string          `json:"helper"`
	Name   string          `json:"name"`
	Input  string          `json:"input"`
	Want   json.RawMessage `json:"want"`
}

// helperNames are the six unexported helpers the port must assert one by one. SC1's
// per-def floor requires at least one row naming each; a helper with no row fails the test
// rather than passing silently through GoalNames.
var helperNames = []string{
	"strip",
	"opens_quote",
	"strip_comment",
	"split_outside_quotes",
	"inline_names",
	"block_items",
}

// TestGoalHelperParity asserts each unexported helper against the Python's own output.
//
// The fixture is CAPTURED, not authored: every `want` in the golden file was produced by
// running the Python function on the same input. That distinction is the whole point of this
// slice — Cluster A's slice 1 pinned only `goal_names` and left the six helpers asserted
// indirectly, which is a name-for-name map rather than parity.
//
// ⚠️ block_items is called in the Python as `_block_items(frontmatter, after)` and here as
// `blockItems(remainder)`. The two are the same read: the Python slices `frontmatter[after:]`
// on its first line, so the fixture captures `_block_items(remainder, 0)` — the exact text
// Go's function receives.
func TestGoalHelperParity(t *testing.T) {
	f, err := os.Open("testdata/goal_helpers_golden.jsonl")
	if err != nil {
		t.Fatalf("open golden: %v", err)
	}
	defer f.Close()

	var cases []helperCase
	scanner := bufio.NewScanner(f)
	scanner.Buffer(make([]byte, 0, 64*1024), 1024*1024)
	for scanner.Scan() {
		var c helperCase
		if err := json.Unmarshal(scanner.Bytes(), &c); err != nil {
			t.Fatalf("unmarshal %q: %v", scanner.Text(), err)
		}
		cases = append(cases, c)
	}
	if err := scanner.Err(); err != nil {
		t.Fatalf("scan: %v", err)
	}
	if len(cases) == 0 {
		t.Fatal("golden file is empty")
	}

	seen := make(map[string]int, len(helperNames))
	for _, c := range cases {
		c := c
		seen[c.Helper]++
		t.Run(c.Helper+"/"+c.Name, func(t *testing.T) {
			assertHelper(t, c)
		})
	}

	for _, helper := range helperNames {
		if seen[helper] == 0 {
			t.Fatalf("no fixture row names %q — SC1's per-def floor requires at least one", helper)
		}
	}
}

// assertHelper dispatches one row to the helper it names.
func assertHelper(t *testing.T, c helperCase) {
	t.Helper()
	switch c.Helper {
	case "strip":
		var want string
		mustUnmarshal(t, c.Want, &want)
		if got := strip(c.Input); got != want {
			t.Fatalf("strip(%q) = %q, want %q", c.Input, got, want)
		}
	case "opens_quote":
		var want bool
		mustUnmarshal(t, c.Want, &want)
		if got := opensQuote(c.Input); got != want {
			t.Fatalf("opensQuote(%q) = %v, want %v", c.Input, got, want)
		}
	case "strip_comment":
		var want string
		mustUnmarshal(t, c.Want, &want)
		if got := stripComment(c.Input); got != want {
			t.Fatalf("stripComment(%q) = %q, want %q", c.Input, got, want)
		}
	case "split_outside_quotes":
		var want []string
		mustUnmarshal(t, c.Want, &want)
		got := splitOutsideQuotes(c.Input)
		if len(want) == 0 && len(got) == 0 {
			return
		}
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("splitOutsideQuotes(%q) = %#v, want %#v", c.Input, got, want)
		}
	case "inline_names":
		var want []string
		mustUnmarshal(t, c.Want, &want)
		got := inlineNames(c.Input)
		if len(want) == 0 && len(got) == 0 {
			return
		}
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("inlineNames(%q) = %#v, want %#v", c.Input, got, want)
		}
	case "block_items":
		var want []string
		mustUnmarshal(t, c.Want, &want)
		got := blockItems(c.Input)
		if len(want) == 0 && len(got) == 0 {
			return
		}
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("blockItems(%q) = %#v, want %#v", c.Input, got, want)
		}
	default:
		t.Fatalf("fixture names unknown helper %q", c.Helper)
	}
}

// mustUnmarshal decodes one row's captured `want` into the helper's own return type.
func mustUnmarshal(t *testing.T, raw json.RawMessage, target any) {
	t.Helper()
	if err := json.Unmarshal(raw, target); err != nil {
		t.Fatalf("unmarshal want %s: %v", string(raw), err)
	}
}
