// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"context"
	"testing"
)

// TestTerminalTaskReaperNilResolverDoesNotPanic covers the crash the review
// found: Reap dereferenced r.Resolver unconditionally, and a daemon serving no
// named vault gets a nil resolver, so the first tick panicked on a bare
// lifecycle goroutine that has no recover and took the daemon down.
//
// Supervisor is nil too, on purpose: the guard must return BEFORE it touches the
// supervisor, so a nil Supervisor proves the early return rather than merely
// observing that no panic escaped.
func TestTerminalTaskReaperNilResolverDoesNotPanic(t *testing.T) {
	reaper := &TerminalTaskReaper{Supervisor: nil, Resolver: nil}

	results, err := reaper.Reap(context.Background())
	if err != nil {
		t.Fatalf("Reap returned an error for a disabled reaper: %v", err)
	}
	if len(results) != 0 {
		t.Fatalf("a disabled reaper reported %d results, want 0", len(results))
	}
}
