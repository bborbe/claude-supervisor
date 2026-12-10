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

// TestParkPrefersRunning is the behavioural probe for SC4. A TASK is decided by
// the page's `running` alone; a GOAL or TOPIC keeps the legacy `.stopped` marker
// as a transitional fallback until vault-api serves a `running` presence bit for
// those kinds, so nothing held today becomes unheld.
func TestParkPrefersRunning(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)

	park := func(t *testing.T, kind string, fields, markers map[string]string) OpenPark {
		t.Helper()
		dir := t.TempDir()
		for name, content := range markers {
			if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o600); err != nil {
				t.Fatalf("write marker: %v", err)
			}
		}
		got, err := NewSweepGateParkReader(dir, fixedNow(now)).Park(
			ctx,
			OpenRow{Kind: kind, Name: "Echo Sky Run"},
			OpenPage{Found: true, Fields: fields},
		)
		if err != nil {
			t.Fatalf("Park: %v", err)
		}
		return got
	}

	t.Run("running false parks a task", func(t *testing.T) {
		got := park(t, OpenKindTask, map[string]string{"running": "false"}, nil)
		if got.Kind != OpenParkStopped || got.Marker != "running" {
			t.Fatalf("want stopped/running, got %+v", got)
		}
	})

	t.Run("running true with no marker does not park a task", func(t *testing.T) {
		if got := park(t, OpenKindTask, map[string]string{"running": "true"}, nil); got.Kind != "" {
			t.Fatalf("want no park, got %+v", got)
		}
	})

	// SC4 probe 1, task half: the stop read is gone for tasks, so a planted marker
	// is inert and `running: true` reopens the row.
	t.Run("a task ignores a planted legacy .stopped marker", func(t *testing.T) {
		got := park(t, OpenKindTask,
			map[string]string{"running": "true"},
			map[string]string{"task--echo-sky-run.stopped": "2026-12-09T12:08:21+0100"},
		)
		if got.Kind != "" {
			t.Fatalf("want no park, got %+v", got)
		}
	})

	// The goal/topic fallback: a planted marker still holds them, so nothing that is
	// held today becomes unheld before vault-api serves a presence bit.
	t.Run("a topic is still held by a planted legacy .stopped marker", func(t *testing.T) {
		got := park(t, OpenKindTopic,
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
