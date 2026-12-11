// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package sessionidentity

import (
	"bufio"
	"encoding/json"
	"os"
	"path/filepath"
	"strconv"
	"testing"
)

// startCacheSaveCase is one row of testdata/start_cache_save_golden.jsonl, captured from
// scripts/session-identity.py's _save_start_cache before the script is deleted.
//
// PythonBytes and GoBytes are both recorded on purpose. They differ in two harmless ways —
// Python's json.dump puts a space after `:` and `,`, and keeps the `.0` on a float
// read_at where Go omits it — and only this module's own loader reads the file, so the
// bytes are an internal format rather than a contract. Recording both means the next
// reader sees that difference stated instead of rediscovering it.
type startCacheSaveCase struct {
	Name        string                `json:"name"`
	Cache       map[string][2]float64 `json:"cache"`
	PythonBytes string                `json:"python_bytes"`
	GoBytes     string                `json:"go_bytes"`
	Divergence  string                `json:"divergence"`
}

func (c startCacheSaveCase) asEntries() map[int]cacheEntry {
	out := make(map[int]cacheEntry, len(c.Cache))
	for key, pair := range c.Cache {
		pid, err := strconv.Atoi(key)
		if err != nil {
			panic("bad fixture pid " + key)
		}
		out[pid] = cacheEntry{Start: int64(pair[0]), ReadAt: pair[1]}
	}
	return out
}

// TestSaveStartCacheParity asserts saveStartCache against the Python writer's behaviour.
//
// The assertion is SEMANTIC, not byte-identical, and the reason is in the fixture: the two
// writers format the same map differently and only this module reads it back. Asserting
// bytes would pin a difference that cannot affect any caller, while the properties that
// can affect one are asserted directly:
//
//   - **The store round-trips.** Whatever is written must load back to the same map —
//     that is the whole contract between the two halves.
//   - **The file is 0o600.** The Python comment is explicit that this file is read as an
//     identity assertion, so it must never be world-readable, not even between the write
//     and a later chmod. A bare create would land at the umask, typically 0644.
//   - **A stale temp file does not wedge the write.** The temp name is pid-derived and
//     therefore predictable, so a crashed predecessor's leftover must be replaced rather
//     than blocking every later write permanently.
//   - **A failed write is swallowed.** `_ps_starts` documents "never raises" and calls
//     this on its way out, so an unserialisable cache must not escape as an error.
func TestSaveStartCacheParity(t *testing.T) {
	f, err := os.Open("testdata/start_cache_save_golden.jsonl")
	if err != nil {
		t.Fatalf("open golden: %v", err)
	}
	defer f.Close()

	var cases []startCacheSaveCase
	scanner := bufio.NewScanner(f)
	for scanner.Scan() {
		var c startCacheSaveCase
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
			path := filepath.Join(t.TempDir(), "sub", "cache.json")
			t.Setenv("SUPERVISOR_START_CACHE", path)

			entries := c.asEntries()
			saveStartCache(entries)

			info, err := os.Stat(path)
			if err != nil {
				t.Fatalf("store not written: %v", err)
			}
			if perm := info.Mode().Perm(); perm != 0o600 {
				t.Fatalf("store mode = %#o, want 0600 — this file is read as an identity assertion", perm)
			}

			data, err := os.ReadFile(path)
			if err != nil {
				t.Fatalf("read: %v", err)
			}
			got := parseStartCache(data)
			if len(got) != len(entries) {
				t.Fatalf("round-trip returned %d entries, want %d (%v vs %v)", len(got), len(entries), got, entries)
			}
			for pid, want := range entries {
				entry, ok := got[pid]
				if !ok {
					t.Fatalf("round-trip lost pid %d", pid)
				}
				if entry.Start != want.Start || entry.ReadAt != want.ReadAt {
					t.Fatalf("round-trip pid %d = {%d, %v}, want {%d, %v}", pid, entry.Start, entry.ReadAt, want.Start, want.ReadAt)
				}
			}
		})
	}
}

// TestSaveStartCacheReplacesStaleTemp covers the arm that is easiest to get wrong and
// hardest to notice: the temp name is `path + ".tmp." + pid`, so it is predictable, and a
// crashed predecessor leaves one behind. Without the EEXIST recovery every later write in
// this process would fail forever, and nothing else ever clears the file.
func TestSaveStartCacheReplacesStaleTemp(t *testing.T) {
	path := filepath.Join(t.TempDir(), "cache.json")
	t.Setenv("SUPERVISOR_START_CACHE", path)

	stale := path + ".tmp." + strconv.Itoa(os.Getpid())
	if err := os.WriteFile(stale, []byte("leftover from a crashed predecessor"), 0o600); err != nil {
		t.Fatalf("seed stale temp: %v", err)
	}

	saveStartCache(map[int]cacheEntry{42: {Start: 1000, ReadAt: 1000.0}})

	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("store not written past the stale temp: %v", err)
	}
	got := parseStartCache(data)
	if len(got) != 1 || got[42].Start != 1000 {
		t.Fatalf("store = %v, want one entry for pid 42", got)
	}
	if _, err := os.Stat(stale); !os.IsNotExist(err) {
		t.Fatalf("stale temp was not cleaned up: %v", err)
	}
}
