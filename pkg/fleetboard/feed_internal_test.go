// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package fleetboard

import (
	"context"
	"errors"
	"testing"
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
		want  string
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
