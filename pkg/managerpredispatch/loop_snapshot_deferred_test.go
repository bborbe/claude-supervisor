// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package managerpredispatch

import (
	"context"
	"testing"
	"time"
)

// TestSnapshotTasksCarriesDeferredBit proves the predispatch loop snapshot keeps
// the `deferred` bit the sweep gate classifier reads: without it a predispatch
// round between two gate ticks erases the deferred→due crossing.
func TestSnapshotTasksCarriesDeferredBit(t *testing.T) {
	env := newGateEnv(context.Background())
	now := time.Date(2026, 12, 29, 10, 0, 0, 0, time.Local)
	tracked := []*task{
		{Name: "Future", Status: "next", DeferDate: "2099-01-01"},
		{Name: "Past", Status: "next", DeferDate: "2020-01-01"},
		{Name: "None", Status: "next"},
	}
	got := env.snapshotTasks(tracked, nil, now, nil)
	want := map[string]bool{"Future": true, "Past": false, "None": false}
	for name, expect := range want {
		entry, ok := got.get(name)
		if !ok {
			t.Fatalf("task %q missing from snapshot", name)
		}
		obj, ok := entry.(*jsonObject)
		if !ok {
			t.Fatalf("task %q entry is not an object", name)
		}
		value, ok := obj.get("deferred")
		if !ok {
			t.Fatalf("task %q has no deferred key", name)
		}
		if value != expect {
			t.Fatalf("task %q deferred = %v, want %v", name, value, expect)
		}
	}
}
