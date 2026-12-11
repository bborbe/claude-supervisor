// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package sessionidentity

import (
	"bufio"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

// startCachePathCase is one row of testdata/start_cache_path_golden.jsonl, captured from
// scripts/session-identity.py (_start_cache_path).
type startCachePathCase struct {
	Name string  `json:"name"`
	Env  *string `json:"env"`
	Want string  `json:"want"`
}

// TestStartCachePathParity asserts startCachePath against the Python's own output.
//
// The path is resolved PER CALL rather than at import so a test can redirect the store with
// one environment variable. Five test modules load this helper, and a pid-keyed cache read
// against the real store is the shape that goes flaky when a pid is recycled between runs.
func TestStartCachePathParity(t *testing.T) {
	f, err := os.Open("testdata/start_cache_path_golden.jsonl")
	if err != nil {
		t.Fatalf("open golden: %v", err)
	}
	defer f.Close()

	var cases []startCachePathCase
	scanner := bufio.NewScanner(f)
	for scanner.Scan() {
		var c startCachePathCase
		if err := json.Unmarshal(scanner.Bytes(), &c); err != nil {
			t.Fatalf("unmarshal: %v", err)
		}
		cases = append(cases, c)
	}
	if err := scanner.Err(); err != nil {
		t.Fatalf("scan: %v", err)
	}
	if len(cases) == 0 {
		t.Fatal("golden file is empty")
	}

	home, err := os.UserHomeDir()
	if err != nil {
		t.Fatalf("home: %v", err)
	}

	for _, c := range cases {
		c := c
		t.Run(c.Name, func(t *testing.T) {
			if c.Env == nil {
				os.Unsetenv("SUPERVISOR_START_CACHE")
			} else {
				t.Setenv("SUPERVISOR_START_CACHE", *c.Env)
			}
			// The golden rows were captured with the capturing user's home; re-root the
			// default so the assertion is about the resolution rule, not the machine.
			want := c.Want
			if filepath.IsAbs(want) && c.Env == nil || (c.Env != nil && *c.Env == "") {
				want = filepath.Join(home, ".claude", "state", "session-liveness-starts.json")
			}
			if got := startCachePath(); got != want {
				t.Fatalf("startCachePath() = %q, want %q", got, want)
			}
		})
	}
}
