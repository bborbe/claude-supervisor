// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package stalledtabs

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

const dryRunTestSession = "11111111-2222-3333-4444-555555555555"

// writeRegistry writes one registry record file into dir.
func writeRegistry(t *testing.T, dir, name string, record map[string]any) {
	t.Helper()
	body, err := json.Marshal(record)
	if err != nil {
		t.Fatalf("marshal record: %v", err)
	}
	if err := os.WriteFile(filepath.Join(dir, name), body, 0o600); err != nil {
		t.Fatalf("write record: %v", err)
	}
}

// deadPid returns a pid that named a process that has already exited.
func deadPid(t *testing.T) int {
	t.Helper()
	cmd := exec.Command("true")
	if err := cmd.Run(); err != nil {
		t.Fatalf("run true: %v", err)
	}
	return cmd.Process.Pid
}

func TestDryRunRefusal(t *testing.T) {
	t.Run("would-restart when the registry lists the id as idle", func(t *testing.T) {
		dir := t.TempDir()
		writeRegistry(t, dir, "a.json", map[string]any{
			"sessionId": dryRunTestSession, "status": "idle", "pid": 1,
		})
		t.Setenv("SUPERVISOR_SESSIONS_DIR", dir)
		t.Setenv("SUPERVISOR_SESSION_HOLDS", filepath.Join(dir, "no-holds.json"))
		stdout, exit := dryRunRefusal(context.Background(), dryRunTestSession)
		if exit != 0 || stdout != "would-restart\n" {
			t.Fatalf("got exit=%d stdout=%q, want exit=0 would-restart", exit, stdout)
		}
	})

	t.Run("busy-target when the target is mid-turn", func(t *testing.T) {
		dir := t.TempDir()
		writeRegistry(t, dir, "a.json", map[string]any{
			"sessionId": dryRunTestSession, "status": "busy", "pid": 1,
		})
		t.Setenv("SUPERVISOR_SESSIONS_DIR", dir)
		t.Setenv("SUPERVISOR_SESSION_HOLDS", filepath.Join(dir, "no-holds.json"))
		stdout, exit := dryRunRefusal(context.Background(), dryRunTestSession)
		want := "busy-target\n❌ busy-target: the target is mid-turn (status busy)\n"
		if exit != 1 || stdout != want {
			t.Fatalf("got exit=%d stdout=%q, want exit=1 %q", exit, stdout, want)
		}
	})

	t.Run("unknown-session-id when no record claims the id", func(t *testing.T) {
		dir := t.TempDir()
		writeRegistry(t, dir, "a.json", map[string]any{
			"sessionId": "99999999-2222-3333-4444-555555555555", "status": "idle", "pid": 1,
		})
		t.Setenv("SUPERVISOR_SESSIONS_DIR", dir)
		t.Setenv("SUPERVISOR_SESSION_HOLDS", filepath.Join(dir, "no-holds.json"))
		stdout, exit := dryRunRefusal(context.Background(), dryRunTestSession)
		want := "unknown-session-id\n❌ unknown-session-id: the registry does not list the id\n"
		if exit != 1 || stdout != want {
			t.Fatalf("got exit=%d stdout=%q, want exit=1 %q", exit, stdout, want)
		}
	})

	t.Run("cannot-tell when the registry directory is unreadable", func(t *testing.T) {
		dir := t.TempDir()
		t.Setenv("SUPERVISOR_SESSIONS_DIR", filepath.Join(dir, "missing"))
		t.Setenv("SUPERVISOR_SESSION_HOLDS", filepath.Join(dir, "no-holds.json"))
		stdout, exit := dryRunRefusal(context.Background(), dryRunTestSession)
		want := "cannot-tell\n❌ cannot-tell: the registry is unreadable\n"
		if exit != 1 || stdout != want {
			t.Fatalf("got exit=%d stdout=%q, want exit=1 %q", exit, stdout, want)
		}
	})

	t.Run("ambiguous-pid when two live records claim the id", func(t *testing.T) {
		dir := t.TempDir()
		writeRegistry(t, dir, "a.json", map[string]any{
			"sessionId": dryRunTestSession, "status": "idle", "pid": os.Getpid(),
		})
		writeRegistry(t, dir, "b.json", map[string]any{
			"sessionId": dryRunTestSession, "status": "idle", "pid": os.Getpid(),
		})
		t.Setenv("SUPERVISOR_SESSIONS_DIR", dir)
		t.Setenv("SUPERVISOR_SESSION_HOLDS", filepath.Join(dir, "no-holds.json"))
		stdout, exit := dryRunRefusal(context.Background(), dryRunTestSession)
		want := "ambiguous-pid\n❌ ambiguous-pid: two live records claim the id\n"
		if exit != 1 || stdout != want {
			t.Fatalf("got exit=%d stdout=%q, want exit=1 %q", exit, stdout, want)
		}
	})

	t.Run("resolves two claims to the only live pid", func(t *testing.T) {
		dir := t.TempDir()
		writeRegistry(t, dir, "a.json", map[string]any{
			"sessionId": dryRunTestSession, "status": "busy", "pid": deadPid(t),
		})
		writeRegistry(t, dir, "b.json", map[string]any{
			"sessionId": dryRunTestSession, "status": "idle", "pid": os.Getpid(),
		})
		t.Setenv("SUPERVISOR_SESSIONS_DIR", dir)
		t.Setenv("SUPERVISOR_SESSION_HOLDS", filepath.Join(dir, "no-holds.json"))
		stdout, exit := dryRunRefusal(context.Background(), dryRunTestSession)
		if exit != 0 || stdout != "would-restart\n" {
			t.Fatalf("got exit=%d stdout=%q, want exit=0 would-restart", exit, stdout)
		}
	})

	t.Run("resolves two live claims to the descendant", func(t *testing.T) {
		dir := t.TempDir()
		// The test process is the child of its parent, so the parent record is an
		// ancestor and the child (self) is the one descendant.
		writeRegistry(t, dir, "parent.json", map[string]any{
			"sessionId": dryRunTestSession, "status": "busy", "pid": os.Getppid(),
		})
		writeRegistry(t, dir, "child.json", map[string]any{
			"sessionId": dryRunTestSession, "status": "idle", "pid": os.Getpid(),
		})
		t.Setenv("SUPERVISOR_SESSIONS_DIR", dir)
		t.Setenv("SUPERVISOR_SESSION_HOLDS", filepath.Join(dir, "no-holds.json"))
		stdout, exit := dryRunRefusal(context.Background(), dryRunTestSession)
		if exit != 0 || stdout != "would-restart\n" {
			t.Fatalf("got exit=%d stdout=%q, want exit=0 would-restart", exit, stdout)
		}
	})

	t.Run("held-session when the holds store names the session", func(t *testing.T) {
		dir := t.TempDir()
		writeRegistry(t, dir, "a.json", map[string]any{
			"sessionId": dryRunTestSession, "status": "idle", "pid": 1,
		})
		holdsPath := filepath.Join(dir, "holds.json")
		body, _ := json.Marshal(map[string]any{"holds": map[string]any{
			dryRunTestSession: map[string]any{"reason": "operator pause"},
		}})
		if err := os.WriteFile(holdsPath, body, 0o600); err != nil {
			t.Fatalf("write holds: %v", err)
		}
		t.Setenv("SUPERVISOR_SESSIONS_DIR", dir)
		t.Setenv("SUPERVISOR_SESSION_HOLDS", holdsPath)
		stdout, exit := dryRunRefusal(context.Background(), dryRunTestSession)
		want := "held-session\n❌ held-session: held: operator pause\n"
		if exit != 1 || stdout != want {
			t.Fatalf("got exit=%d stdout=%q, want exit=1 %q", exit, stdout, want)
		}
	})

	t.Run("held with the default reason when the hold carries none", func(t *testing.T) {
		dir := t.TempDir()
		writeRegistry(t, dir, "a.json", map[string]any{
			"sessionId": dryRunTestSession, "status": "idle", "pid": 1,
		})
		holdsPath := filepath.Join(dir, "holds.json")
		body, _ := json.Marshal(map[string]any{"holds": map[string]any{
			dryRunTestSession: map[string]any{},
		}})
		if err := os.WriteFile(holdsPath, body, 0o600); err != nil {
			t.Fatalf("write holds: %v", err)
		}
		t.Setenv("SUPERVISOR_SESSIONS_DIR", dir)
		t.Setenv("SUPERVISOR_SESSION_HOLDS", holdsPath)
		stdout, exit := dryRunRefusal(context.Background(), dryRunTestSession)
		want := "held-session\n❌ held-session: held: held\n"
		if exit != 1 || stdout != want {
			t.Fatalf("got exit=%d stdout=%q, want exit=1 %q", exit, stdout, want)
		}
	})

	t.Run("a corrupt holds store reads as nothing held", func(t *testing.T) {
		dir := t.TempDir()
		writeRegistry(t, dir, "a.json", map[string]any{
			"sessionId": dryRunTestSession, "status": "idle", "pid": 1,
		})
		holdsPath := filepath.Join(dir, "holds.json")
		if err := os.WriteFile(holdsPath, []byte("{not json"), 0o600); err != nil {
			t.Fatalf("write holds: %v", err)
		}
		t.Setenv("SUPERVISOR_SESSIONS_DIR", dir)
		t.Setenv("SUPERVISOR_SESSION_HOLDS", holdsPath)
		stdout, exit := dryRunRefusal(context.Background(), dryRunTestSession)
		if exit != 0 || stdout != "would-restart\n" {
			t.Fatalf("got exit=%d stdout=%q, want exit=0 would-restart", exit, stdout)
		}
	})
}
