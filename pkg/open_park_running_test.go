// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/bborbe/claude-supervisor/pkg/sweepgate"
)

// TestParkPrefersRunning is the behavioural probe for SC4. It MEASURES what the
// shipped reader does rather than asserting the intended design: the legacy
// `.stopped` read is still live as a fallback, so a planted marker still holds a
// row even when the page says `running: true`.
func TestParkPrefersRunning(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)

	park := func(t *testing.T, fields, markers map[string]string) OpenPark {
		t.Helper()
		dir := t.TempDir()
		for name, content := range markers {
			if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o600); err != nil {
				t.Fatalf("write marker: %v", err)
			}
		}
		got, err := NewSweepGateParkReader(dir, fixedNow(now)).Park(
			ctx,
			OpenRow{Kind: OpenKindTopic, Name: "Echo Sky Run"},
			OpenPage{Found: true, Fields: fields},
		)
		if err != nil {
			t.Fatalf("Park: %v", err)
		}
		return got
	}

	t.Run("running false parks", func(t *testing.T) {
		got := park(t, map[string]string{"running": "false"}, nil)
		if got.Kind != OpenParkStopped || got.Marker != "running" {
			t.Fatalf("want stopped/running, got %+v", got)
		}
	})

	t.Run("running true with no marker does not park", func(t *testing.T) {
		if got := park(t, map[string]string{"running": "true"}, nil); got.Kind != "" {
			t.Fatalf("want no park, got %+v", got)
		}
	})

	// The measured behaviour, not the hoped-for one: the fallback is live until
	// the cutover, so a planted marker outranks `running: true`.
	t.Run("a planted legacy .stopped marker still parks even with running true", func(t *testing.T) {
		got := park(
			t,
			map[string]string{"running": "true"},
			map[string]string{"topic--echo-sky-run.stopped": "2026-12-09T12:08:21+0100"},
		)
		if got.Kind != OpenParkStopped {
			t.Fatalf("want the fallback to hold, got %+v", got)
		}
	})
}

// TestStatusHoldIsExcludedFromEligibility pins how a `status: hold` row is kept
// out of the tick: the row filter admits `in_progress` only, so a held row never
// reaches `decision` at all.
func TestStatusHoldIsExcludedFromEligibility(t *testing.T) {
	for _, status := range []string{"hold", "next", "backlog", "todo", "completed", "aborted"} {
		if reportable(sweepgate.Task{Status: status}) {
			t.Errorf("status %q must not be reportable", status)
		}
	}
	if !reportable(sweepgate.Task{Status: "in_progress"}) {
		t.Error("in_progress must be reportable")
	}
}
