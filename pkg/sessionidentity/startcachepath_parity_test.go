// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package sessionidentity

import (
	"bufio"
	"encoding/json"
	"os"
	"testing"
)

// startCachePathCase is one row of testdata/start_cache_path_golden.jsonl, captured from
// scripts/session-identity.py (_start_cache_path) before the script is deleted.
//
// WantDefault marks the rows where the Python returned its module-level default
// (_START_CACHE_DEFAULT, `~/.claude/state/session-liveness-starts.json`). The row carries
// that literal rather than an absolute path so the fixture stays machine-independent, and
// the test expands it at assert time — which also pins the literal, the one part of the
// default that can drift.
type startCachePathCase struct {
	Name        string  `json:"name"`
	Env         *string `json:"env"`
	Want        string  `json:"want"`
	WantDefault bool    `json:"want_default"`
}

// TestStartCachePathParity asserts startCachePath against the Python's own output.
//
// The point is not the happy path but the four ways a store can be redirected by accident:
//
//   - an EMPTY variable falls back to the default. `os.environ.get(...) or default` treats
//     "" as absent, and it must: an empty path would make every cache write fail silently,
//     which reads as "no cached start time" and re-probes every pid forever.
//   - a TILDE in the variable is returned VERBATIM, not expanded. Only the built-in default
//     is home-resolved; expanding a caller-supplied "~/…" would silently relocate a store
//     the caller named, and the two spellings would then diverge per caller.
//   - a RELATIVE path stays relative, never anchored to the cwd. Anchoring would make the
//     store depend on where the probe happened to run.
//   - the value is read PER CALL, not captured at import, so a test can redirect the store
//     with one environment variable. A pid-keyed cache read against the real store is the
//     shape that goes flaky when a pid is recycled between runs.
//
// One deliberate divergence from the Python, recorded rather than papered over: Python's
// os.path.expanduser runs once at import, so its default is frozen for the process; Go
// resolves `~` on each call. They agree for any process that does not move HOME, which is
// every real one.
func TestStartCachePathParity(t *testing.T) {
	f, err := os.Open("testdata/start_cache_path_golden.jsonl")
	if err != nil {
		t.Fatalf("open golden: %v", err)
	}
	defer f.Close()

	const name = "SUPERVISOR_START_CACHE"
	// The golden default was captured with XDG_STATE_HOME unset; clear it so a
	// developer or CI environment that sets it does not fail the default rows.
	prevXDG, hadXDG := os.LookupEnv("XDG_STATE_HOME")
	if err := os.Unsetenv("XDG_STATE_HOME"); err != nil {
		t.Fatalf("unset XDG_STATE_HOME: %v", err)
	}
	t.Cleanup(func() {
		if hadXDG {
			_ = os.Setenv("XDG_STATE_HOME", prevXDG)
		}
	})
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

	for _, c := range cases {
		c := c
		t.Run(c.Name, func(t *testing.T) {
			if c.Env == nil {
				prev, had := os.LookupEnv(name)
				if err := os.Unsetenv(name); err != nil {
					t.Fatalf("unset: %v", err)
				}
				t.Cleanup(func() {
					if had {
						_ = os.Setenv(name, prev)
					}
				})
			} else {
				t.Setenv(name, *c.Env)
			}

			want := c.Want
			if c.WantDefault {
				want = expandHome(want)
			}
			if got := startCachePath(); got != want {
				t.Fatalf("startCachePath() with %s=%v = %q, want %q", name, c.Env, got, want)
			}
		})
	}
}
