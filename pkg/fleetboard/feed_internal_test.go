// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package fleetboard

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// TestPaneFailureFor is a plain test, not a Ginkgo spec: the package already has one
// RunSpecs (bucket_test.go, package fleetboard_test), and a second one in the same
// binary runs the whole global registry twice — measured 2026-12-14, 130 specs and
// six failures from a run that should have had two.
//
// The case that matters: `exec.CommandContext` kills the child on its deadline and
// `Output()` reports `*exec.ExitError`, never `context.DeadlineExceeded`. Classifying
// from the exec error made the timeout branch unreachable, so a slow mux read as an
// unreadable socket and the 30 s retry never ran (chunked review, 2026-12-13,
// chunk 5).
func TestPaneFailureFor(t *testing.T) {
	cases := []struct {
		name  string
		ctxEr error
		want  PaneFailure
	}{
		{"our own deadline is a timeout", context.DeadlineExceeded, PaneFailTimeout},
		{"a missing binary is unreadable", errors.New("exec: \"wezterm\": executable file not found"), PaneFailUnreadable},
		{"a cancelled parent is not the mux being slow", context.Canceled, PaneFailUnreadable},
		{"no context error is unreadable", nil, PaneFailUnreadable},
	}
	for _, c := range cases {
		if got := paneFailureFor(c.ctxEr); got != c.want {
			t.Errorf("%s: paneFailureFor(%v) = %q, want %q", c.name, c.ctxEr, got, c.want)
		}
	}
}

// TestDefaultPostedCloser pins the posted-closer reader: without it ReclassifyIdle
// re-derives the echo the Stop hook suppressed and the ask lands on the board twice.
func TestDefaultPostedCloser(t *testing.T) {
	dir := t.TempDir()
	now := time.Now().Unix()
	write := func(name, body string) {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write("fresh.posted.json", fmt.Sprintf(`{"ts": %d, "closer": "👤 You: do X"}`, now))
	write("stale.posted.json", fmt.Sprintf(`{"ts": %d, "closer": "👤 You: old"}`, now-8*3600))

	got := defaultPostedCloser(dir)
	if want := NormalizeCloser("👤 You: do X"); got("fresh") != want {
		t.Errorf("fresh: got %q, want %q", got("fresh"), want)
	}
	if v := got("stale"); v != "" {
		t.Errorf("stale: got %q, want empty", v)
	}
	if v := got("missing"); v != "" {
		t.Errorf("missing: got %q, want empty", v)
	}

	// A non-finite or non-positive TTL falls back to the 6 h default, as the
	// Python's _ttl_from_env does — an "inf" window would never expire.
	t.Setenv("ATTENTION_POSTED_CLOSER_TTL", "inf")
	if v := got("stale"); v != "" {
		t.Errorf("inf TTL: got %q, want empty (default window applies)", v)
	}
	t.Setenv("ATTENTION_POSTED_CLOSER_TTL", "-1")
	if v := got("stale"); v != "" {
		t.Errorf("negative TTL: got %q, want empty (default window applies)", v)
	}
}
