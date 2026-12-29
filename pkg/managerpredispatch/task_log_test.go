// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package managerpredispatch

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/bborbe/claude-supervisor/pkg"
	"github.com/bborbe/claude-supervisor/pkg/sweepgate"
)

const (
	testPageBody   = "---\n---\n\n# Progress\n- 2026-12-29 — page entry\n"
	testLogContent = "---\npage_type: log\n---\n\n- 2026-12-29 — log entry\n"
)

func writeFile(t *testing.T, path, content string, mtime time.Time) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatalf("mkdir %s: %v", filepath.Dir(path), err)
	}
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatalf("write %s: %v", path, err)
	}
	if !mtime.IsZero() {
		if err := os.Chtimes(path, mtime, mtime); err != nil {
			t.Fatalf("chtimes %s: %v", path, err)
		}
	}
}

func testRow() pkg.VaultAPIRow {
	pageHash := "pagehash"
	met := "0/1"
	return pkg.VaultAPIRow{
		ID: "t1", Title: "Alpha", Path: "25 Tasks/Alpha.md",
		Status: "in_progress", Phase: "execution",
		ProgressHash: &pageHash, Met: &met,
	}
}

func TestTaskFromRowReadsTaskLogFile(t *testing.T) {
	vault := t.TempDir()
	old := time.Now().Add(-2 * time.Hour)
	writeFile(t, filepath.Join(vault, "25 Tasks", "Alpha.md"), testPageBody, old)
	logPath := filepath.Join(vault, "logs", "tasks", "Alpha Log.md")
	writeFile(t, logPath, testLogContent, old)

	got, ok := taskFromRow(context.Background(), nil, vault, testRow())
	if !ok {
		t.Fatal("taskFromRow returned false")
	}
	if got.ProgressHash != sweepgate.LogProgressHash(testLogContent) {
		t.Fatalf("progress hash = %q, want the log entry hash", got.ProgressHash)
	}
	info, err := os.Stat(logPath)
	if err != nil {
		t.Fatalf("stat log: %v", err)
	}
	if want := float64(info.ModTime().UnixNano()) / 1e9; got.Mtime != want {
		t.Fatalf("mtime = %v, want the log file mtime %v", got.Mtime, want)
	}
}

func TestTaskFromRowKeepsPageSignalWithoutLog(t *testing.T) {
	vault := t.TempDir()
	pagePath := filepath.Join(vault, "25 Tasks", "Alpha.md")
	old := time.Now().Add(-2 * time.Hour)
	writeFile(t, pagePath, testPageBody, old)

	got, ok := taskFromRow(context.Background(), nil, vault, testRow())
	if !ok {
		t.Fatal("taskFromRow returned false")
	}
	if got.ProgressHash != "pagehash" {
		t.Fatalf("progress hash = %q, want the page's hash", got.ProgressHash)
	}
	info, err := os.Stat(pagePath)
	if err != nil {
		t.Fatalf("stat page: %v", err)
	}
	if want := float64(info.ModTime().UnixNano()) / 1e9; got.Mtime != want {
		t.Fatalf("mtime = %v, want the page mtime %v", got.Mtime, want)
	}
}

func TestIdleStuckFollowsTaskLogFile(t *testing.T) {
	vault := t.TempDir()
	old := time.Now().Add(-2 * time.Hour)
	writeFile(t, filepath.Join(vault, "25 Tasks", "Alpha.md"), testPageBody, old)
	logPath := filepath.Join(vault, "logs", "tasks", "Alpha Log.md")
	writeFile(t, logPath, testLogContent, old)
	env := &gateEnv{}
	nowTS := float64(time.Now().UnixNano()) / 1e9

	stale, ok := taskFromRow(context.Background(), nil, vault, testRow())
	if !ok {
		t.Fatal("taskFromRow returned false")
	}
	if !env.idleStuck(stale, nowTS) {
		t.Fatal("a task whose log has not moved for 2h must be stuck")
	}

	// A log-only append: the page stays untouched, the log's mtime moves.
	writeFile(t, logPath, testLogContent+"- 2026-12-29 — new log entry\n", time.Now())
	fresh, ok := taskFromRow(context.Background(), nil, vault, testRow())
	if !ok {
		t.Fatal("taskFromRow returned false")
	}
	if env.idleStuck(fresh, nowTS) {
		t.Fatal("a log-only append must clear the idle-stuck verdict")
	}
}

type fakeListVaultAPI struct {
	rows []pkg.VaultAPIRow
}

func (f fakeListVaultAPI) ListVault(
	_ context.Context, _, _ string,
) ([]pkg.VaultAPIRow, error) {
	return f.rows, nil
}

func (f fakeListVaultAPI) Page(
	_ context.Context, _, _, _ string,
) (pkg.VaultAPIPage, error) {
	return pkg.VaultAPIPage{}, nil
}

func TestSweepgateTaskSourceListTasksAppliesTaskLogFile(t *testing.T) {
	vault := t.TempDir()
	old := time.Now().Add(-2 * time.Hour)
	logPath := filepath.Join(vault, "logs", "tasks", "Alpha Log.md")
	writeFile(t, logPath, testLogContent, old)

	pageHash := "pagehash"
	met := "0/1"
	src := &sweepgateTaskSource{client: fakeListVaultAPI{rows: []pkg.VaultAPIRow{{
		ID: "t1", Title: "Alpha", Path: "25 Tasks/Alpha.md",
		Status: "in_progress", Phase: "execution",
		ProgressHash: &pageHash, Met: &met,
	}}}}

	tasks, err := src.ListTasks(context.Background(), vault)
	if err != nil {
		t.Fatalf("ListTasks: %v", err)
	}
	if len(tasks) != 1 {
		t.Fatalf("ListTasks returned %d tasks, want 1", len(tasks))
	}
	if tasks[0].ProgressHash != sweepgate.LogProgressHash(testLogContent) {
		t.Fatalf("progress hash = %q, want the log entry hash", tasks[0].ProgressHash)
	}
	info, err := os.Stat(logPath)
	if err != nil {
		t.Fatalf("stat log: %v", err)
	}
	if !tasks[0].Mtime.Equal(info.ModTime()) {
		t.Fatalf("mtime = %v, want the log file mtime %v", tasks[0].Mtime, info.ModTime())
	}
}

func snapshotEntry(t *testing.T, tasks *jsonObject, name string) *jsonObject {
	t.Helper()
	value, ok := tasks.get(name)
	if !ok {
		t.Fatalf("task %q missing from snapshot", name)
	}
	entry, ok := value.(*jsonObject)
	if !ok {
		t.Fatalf("task %q entry is not an object", name)
	}
	return entry
}

func TestSnapshotTasksCarriesLogChangeClock(t *testing.T) {
	env := &gateEnv{ctx: context.Background()}
	now := time.Date(2026, 12, 29, 12, 0, 0, 0, time.UTC)
	earlier := time.Date(2026, 12, 29, 11, 30, 0, 0, time.UTC)
	tracked := []*task{
		{Name: "LogBacked", HasLog: true, ProgressHash: "log-hash"},
		{Name: "PageOnly", ProgressHash: "page-hash"},
	}

	// First sighting: the clock starts at now.
	first := env.snapshotTasks(tracked, nil, now, nil)
	entry := snapshotEntry(t, first, "LogBacked")
	stamp, ok := entry.get("progress_changed_at")
	if !ok {
		t.Fatal("a log-backed task must carry progress_changed_at")
	}
	if stamp != now.Format(time.RFC3339Nano) {
		t.Fatalf("progress_changed_at = %v, want now %s", stamp, now.Format(time.RFC3339Nano))
	}
	if _, ok := snapshotEntry(t, first, "PageOnly").get("progress_changed_at"); ok {
		t.Fatal("a task with no log file must not carry progress_changed_at")
	}

	// Same hash: the previous clock is kept.
	prev := map[string]snapshotTaskPrevious{
		"LogBacked": {ProgressHash: "log-hash", ProgressChangedAt: earlier.Format(time.RFC3339Nano)},
	}
	same := env.snapshotTasks(tracked, nil, now, prev)
	if got, _ := snapshotEntry(t, same, "LogBacked").get("progress_changed_at"); got != earlier.Format(time.RFC3339Nano) {
		t.Fatalf("unchanged hash: progress_changed_at = %v, want the kept clock %s", got, earlier.Format(time.RFC3339Nano))
	}

	// Moved hash: the clock resets to now.
	moved := map[string]snapshotTaskPrevious{
		"LogBacked": {ProgressHash: "other-hash", ProgressChangedAt: earlier.Format(time.RFC3339Nano)},
	}
	after := env.snapshotTasks(tracked, nil, now, moved)
	if got, _ := snapshotEntry(t, after, "LogBacked").get("progress_changed_at"); got != now.Format(time.RFC3339Nano) {
		t.Fatalf("moved hash: progress_changed_at = %v, want now %s", got, now.Format(time.RFC3339Nano))
	}
}

func TestSaveLoopSnapshotKeepsLogChangeClockAcrossRounds(t *testing.T) {
	env := &gateEnv{ctx: context.Background(), loopBaseDir: t.TempDir()}
	vault := "private-personal"
	subject := "Goal One"
	tracked := []*task{{Name: "LogBacked", HasLog: true, ProgressHash: "log-hash"}}

	path, err := env.saveLoopSnapshot(vault, subject, tracked, nil, nil)
	if err != nil {
		t.Fatalf("first saveLoopSnapshot: %v", err)
	}
	prev := env.readLoopSnapshotPrevious(path)
	if prev["LogBacked"].ProgressChangedAt == "" {
		t.Fatal("the saved snapshot carries no progress_changed_at")
	}

	// Same hash on the next round: the clock must survive the rewrite.
	clock := prev["LogBacked"].ProgressChangedAt
	if _, err := env.saveLoopSnapshot(vault, subject, tracked, nil, nil); err != nil {
		t.Fatalf("second saveLoopSnapshot: %v", err)
	}
	after := env.readLoopSnapshotPrevious(path)
	if after["LogBacked"].ProgressChangedAt != clock {
		t.Fatalf("unchanged hash: progress_changed_at moved %q -> %q", clock, after["LogBacked"].ProgressChangedAt)
	}

	// A moved hash resets the clock.
	moved := []*task{{Name: "LogBacked", HasLog: true, ProgressHash: "log-hash-2"}}
	if _, err := env.saveLoopSnapshot(vault, subject, moved, nil, nil); err != nil {
		t.Fatalf("third saveLoopSnapshot: %v", err)
	}
	final := env.readLoopSnapshotPrevious(path)
	if final["LogBacked"].ProgressChangedAt == clock {
		t.Fatal("a moved progress hash must reset progress_changed_at")
	}
	if _, err := time.Parse(time.RFC3339Nano, final["LogBacked"].ProgressChangedAt); err != nil {
		t.Fatalf("progress_changed_at is not RFC3339Nano: %v", err)
	}
}

func TestApplyStuckBusyRuleFollowsTaskLog(t *testing.T) {
	vault := t.TempDir()
	old := time.Now().Add(-2 * time.Hour)
	writeFile(t, filepath.Join(vault, "25 Tasks", "Alpha.md"), testPageBody, old)
	logPath := filepath.Join(vault, "logs", "tasks", "Alpha Log.md")
	writeFile(t, logPath, testLogContent, old)
	env := &gateEnv{}
	registry := map[string]registryRecord{"s1": {Status: "busy"}}
	nowTS := float64(time.Now().UnixNano()) / 1e9

	row := testRow()
	row.SessionID = "s1"
	stale, ok := taskFromRow(context.Background(), nil, vault, row)
	if !ok {
		t.Fatal("taskFromRow returned false")
	}
	stale.Session = "s1"
	prev := env.applyStuck([]*task{stale}, registry, nil, nowTS)

	same, _ := taskFromRow(context.Background(), nil, vault, row)
	same.Session = "s1"
	env.applyStuck([]*task{same}, registry, prev, nowTS+stuckSeconds+1)
	if !same.Stuck {
		t.Fatal("a busy session whose log has not moved for 30m must be stuck")
	}

	writeFile(t, logPath, testLogContent+"- 2026-12-29 — new log entry\n", time.Now())
	moved, _ := taskFromRow(context.Background(), nil, vault, row)
	moved.Session = "s1"
	env.applyStuck([]*task{moved}, registry, prev, nowTS+stuckSeconds+1)
	if moved.Stuck {
		t.Fatal("a log-only append must clear the busy stuck verdict")
	}
}
