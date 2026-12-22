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
)

// TestParkPrefersRunning is the behavioural probe for SC4. Every kind — task,
// goal and topic — is decided by the page's `running` alone: the legacy
// `.stopped` marker fallback is gone, so a planted marker is inert and a page
// carrying `running: false` is the only stand-down.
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

	t.Run("an operator flag outranks running false on every kind", func(t *testing.T) {
		for _, kind := range []string{OpenKindTask, OpenKindGoal, OpenKindTopic} {
			fields := map[string]string{"running": "false", "flag": "true", "flag_set_by": "operator"}
			if got := park(t, kind, fields, nil); got.Kind != "" {
				t.Fatalf("%s: want no park, got %+v", kind, got)
			}
			fields["status"] = "completed"
			if got := park(t, kind, fields, nil); got.Kind != OpenParkStopped {
				t.Fatalf("%s: a flag must not keep a finished page running, got %+v", kind, got)
			}
			fields["status"] = "in_progress"
			fields["flag_set_by"] = "agent"
			if got := park(t, kind, fields, nil); got.Kind != OpenParkStopped {
				t.Fatalf("%s: an agent flag must not outrank running false, got %+v", kind, got)
			}
		}
	})

	t.Run("a future defer still parks an operator-flagged row", func(t *testing.T) {
		got := park(t, OpenKindTask, map[string]string{
			"running": "false", "flag": "true", "flag_set_by": "operator", "defer_date": "2026-12-20",
		}, nil)
		if got.Kind != OpenParkDefer {
			t.Fatalf("want defer, got %+v", got)
		}
	})

	t.Run("hold outranks the operator flag on every kind", func(t *testing.T) {
		for _, kind := range []string{OpenKindTask, OpenKindGoal, OpenKindTopic} {
			fields := map[string]string{
				"status": "hold", "running": "false", "flag": "true", "flag_set_by": "operator",
			}
			if got := park(t, kind, fields, nil); got.Kind != OpenParkStopped {
				t.Fatalf("%s: want stopped, got %+v", kind, got)
			}
			if running, present := explicitRunning(fields, now); running || !present {
				t.Fatalf("%s: the wake guard must not wake a held row, got running=%v present=%v",
					kind, running, present)
			}
			if FlagLiftsStandDown(fields["status"], true, fields["flag_set_by"], "", now) {
				t.Fatalf("%s: a flag must not lift a held page's stand-down", kind)
			}
		}
	})

	t.Run("a future defer outranks the operator flag, a past one does not", func(t *testing.T) {
		for deferDate, wantRunning := range map[string]bool{
			"2026-12-20": false, "2026-12-10T18:00:00Z": false,
			"2026-12-01": true, "2026-12-10T06:00:00Z": true, "": true,
		} {
			fields := map[string]string{
				"status": "in_progress", "running": "false", "flag": "true",
				"flag_set_by": "operator", "defer_date": deferDate,
			}
			if running, present := explicitRunning(fields, now); running != wantRunning || !present {
				t.Fatalf("defer %q: wake guard running=%v present=%v, want %v", deferDate, running, present, wantRunning)
			}
			if got := pageStoodDown(fields, now); got == wantRunning {
				t.Fatalf("defer %q: stood down=%v", deferDate, got)
			}
		}
	})

	t.Run("the wake guard reads an operator-flagged page as running", func(t *testing.T) {
		fields := map[string]string{"running": "false", "flag": "true", "flag_set_by": "operator"}
		if running, present := explicitRunning(fields, now); !running || !present {
			t.Fatalf("want running, got running=%v present=%v", running, present)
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

	// SC3 probe: a goal is held by `running: false`, and the refusal names
	// `running` — not the marker file — even with a planted marker beside it. A
	// surviving fallback would report Marker "goal--echo-sky-run.stopped".
	t.Run("a goal with running false is held by the running rung, not the marker", func(t *testing.T) {
		got := park(t, OpenKindGoal,
			map[string]string{"running": "false"},
			map[string]string{"goal--echo-sky-run.stopped": "2026-12-09T12:08:21+0100"},
		)
		if got.Kind != OpenParkStopped || got.Marker != "running" {
			t.Fatalf("want stopped/running, got %+v", got)
		}
	})

	// SC3 probe: with no `running` key the goal opens, marker or not. A surviving
	// decision arm would hold it.
	t.Run("a goal with no running key opens despite a planted marker", func(t *testing.T) {
		got := park(t, OpenKindGoal,
			map[string]string{"phase": "execution"},
			map[string]string{"goal--echo-sky-run.stopped": "2026-12-09T12:08:21+0100"},
		)
		if got.Kind != "" {
			t.Fatalf("want no park, got %+v", got)
		}
	})

	t.Run("a topic with no running key opens despite a planted marker", func(t *testing.T) {
		got := park(t, OpenKindTopic,
			map[string]string{"phase": "execution"},
			map[string]string{"topic--echo-sky-run.stopped": "2026-12-09T12:08:21+0100"},
		)
		if got.Kind != "" {
			t.Fatalf("want no park, got %+v", got)
		}
	})
}
