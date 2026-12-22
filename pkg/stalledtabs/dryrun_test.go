// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package stalledtabs

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

const dryRunTestSession = "11111111-2222-3333-4444-555555555555"

// writeDryRunRegistry writes one registry record file into dir.
func writeDryRunRegistry(dir, name string, record map[string]any) {
	gomega.Expect(os.MkdirAll(dir, 0o755)).To(gomega.Succeed())
	body, err := json.Marshal(record)
	gomega.Expect(err).NotTo(gomega.HaveOccurred())
	gomega.Expect(os.WriteFile(filepath.Join(dir, name), body, 0o600)).To(gomega.Succeed())
}

var _ = ginkgo.Describe("dryRunRefusal", func() {
	var (
		dir          string
		holdsPath    string
		oldPidAlive  func(any) bool
		oldParentPid func(context.Context, int) int
	)

	ginkgo.BeforeEach(func() {
		dir = ginkgo.GinkgoT().TempDir()
		holdsPath = filepath.Join(dir, "no-holds.json")
		ginkgo.GinkgoT().Setenv("SUPERVISOR_SESSIONS_DIR", dir)
		ginkgo.GinkgoT().Setenv("SUPERVISOR_SESSION_HOLDS", holdsPath)
		oldPidAlive = pidAliveFn
		oldParentPid = parentPidFn
		// Deterministic seams: the default is real liveness and the real ps walk, which
		// the table below overrides per case where the process tree matters.
		pidAliveFn = func(any) bool { return false }
		parentPidFn = func(context.Context, int) int { return 0 }
	})

	ginkgo.AfterEach(func() {
		pidAliveFn = oldPidAlive
		parentPidFn = oldParentPid
	})

	ginkgo.It("prints would-restart when the registry lists the id as idle", func() {
		writeDryRunRegistry(dir, "a.json", map[string]any{
			"sessionId": dryRunTestSession, "status": "idle", "pid": 1,
		})
		stdout, exit := dryRunRefusal(context.Background(), dryRunTestSession)
		gomega.Expect(exit).To(gomega.Equal(0))
		gomega.Expect(stdout).To(gomega.Equal("would-restart\n"))
	})

	ginkgo.It("refuses busy-target when the target is mid-turn", func() {
		writeDryRunRegistry(dir, "a.json", map[string]any{
			"sessionId": dryRunTestSession, "status": "busy", "pid": 1,
		})
		stdout, exit := dryRunRefusal(context.Background(), dryRunTestSession)
		gomega.Expect(exit).To(gomega.Equal(1))
		gomega.Expect(stdout).To(gomega.Equal(
			"busy-target\n❌ busy-target: the target is mid-turn (status busy)\n"))
	})

	ginkgo.It("refuses unknown-session-id when no record claims the id", func() {
		writeDryRunRegistry(dir, "a.json", map[string]any{
			"sessionId": "99999999-2222-3333-4444-555555555555", "status": "idle", "pid": 1,
		})
		stdout, exit := dryRunRefusal(context.Background(), dryRunTestSession)
		gomega.Expect(exit).To(gomega.Equal(1))
		gomega.Expect(stdout).To(gomega.Equal(
			"unknown-session-id\n❌ unknown-session-id: the registry does not list the id\n"))
	})

	ginkgo.It("refuses cannot-tell when the registry directory is unreadable", func() {
		ginkgo.GinkgoT().Setenv("SUPERVISOR_SESSIONS_DIR", filepath.Join(dir, "missing"))
		stdout, exit := dryRunRefusal(context.Background(), dryRunTestSession)
		gomega.Expect(exit).To(gomega.Equal(1))
		gomega.Expect(stdout).To(gomega.Equal(
			"cannot-tell\n❌ cannot-tell: the registry is unreadable\n"))
	})

	ginkgo.It("refuses cannot-tell when the context is already cancelled", func() {
		writeDryRunRegistry(dir, "a.json", map[string]any{
			"sessionId": dryRunTestSession, "status": "idle", "pid": 1,
		})
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		stdout, exit := dryRunRefusal(ctx, dryRunTestSession)
		gomega.Expect(exit).To(gomega.Equal(1))
		gomega.Expect(stdout).To(gomega.Equal(
			"cannot-tell\n❌ cannot-tell: the guard was cancelled\n"))
	})

	ginkgo.It("refuses ambiguous-pid when two live records claim the id", func() {
		writeDryRunRegistry(dir, "a.json", map[string]any{
			"sessionId": dryRunTestSession, "status": "idle", "pid": 100,
		})
		writeDryRunRegistry(dir, "b.json", map[string]any{
			"sessionId": dryRunTestSession, "status": "idle", "pid": 200,
		})
		pidAliveFn = func(any) bool { return true }
		stdout, exit := dryRunRefusal(context.Background(), dryRunTestSession)
		gomega.Expect(exit).To(gomega.Equal(1))
		gomega.Expect(stdout).To(gomega.Equal(
			"ambiguous-pid\n❌ ambiguous-pid: two live records claim the id\n"))
	})

	ginkgo.It("refuses ambiguous-pid when two dead records claim the id", func() {
		writeDryRunRegistry(dir, "a.json", map[string]any{
			"sessionId": dryRunTestSession, "status": "idle", "pid": 100,
		})
		writeDryRunRegistry(dir, "b.json", map[string]any{
			"sessionId": dryRunTestSession, "status": "idle", "pid": 200,
		})
		stdout, exit := dryRunRefusal(context.Background(), dryRunTestSession)
		gomega.Expect(exit).To(gomega.Equal(1))
		gomega.Expect(stdout).To(gomega.Equal(
			"ambiguous-pid\n❌ ambiguous-pid: two live records claim the id\n"))
	})

	ginkgo.It("resolves two claims to the only live pid", func() {
		writeDryRunRegistry(dir, "a.json", map[string]any{
			"sessionId": dryRunTestSession, "status": "busy", "pid": 100,
		})
		writeDryRunRegistry(dir, "b.json", map[string]any{
			"sessionId": dryRunTestSession, "status": "idle", "pid": 200,
		})
		pidAliveFn = func(value any) bool { return value == float64(200) }
		stdout, exit := dryRunRefusal(context.Background(), dryRunTestSession)
		gomega.Expect(exit).To(gomega.Equal(0))
		gomega.Expect(stdout).To(gomega.Equal("would-restart\n"))
	})

	ginkgo.It("resolves two live claims to the descendant (wrapper + child)", func() {
		writeDryRunRegistry(dir, "wrapper.json", map[string]any{
			"sessionId": dryRunTestSession, "status": "busy", "pid": 100,
		})
		writeDryRunRegistry(dir, "child.json", map[string]any{
			"sessionId": dryRunTestSession, "status": "idle", "pid": 200,
		})
		pidAliveFn = func(any) bool { return true }
		parentPidFn = func(_ context.Context, pid int) int {
			if pid == 200 {
				return 100
			}
			return 1
		}
		stdout, exit := dryRunRefusal(context.Background(), dryRunTestSession)
		gomega.Expect(exit).To(gomega.Equal(0))
		gomega.Expect(stdout).To(gomega.Equal("would-restart\n"))
	})

	ginkgo.It("resolves a multi-hop grandparent chain to the descendant", func() {
		writeDryRunRegistry(dir, "grandparent.json", map[string]any{
			"sessionId": dryRunTestSession, "status": "busy", "pid": 100,
		})
		writeDryRunRegistry(dir, "grandchild.json", map[string]any{
			"sessionId": dryRunTestSession, "status": "idle", "pid": 300,
		})
		pidAliveFn = func(any) bool { return true }
		parents := map[int]int{300: 200, 200: 100, 100: 1}
		parentPidFn = func(_ context.Context, pid int) int { return parents[pid] }
		stdout, exit := dryRunRefusal(context.Background(), dryRunTestSession)
		gomega.Expect(exit).To(gomega.Equal(0))
		gomega.Expect(stdout).To(gomega.Equal("would-restart\n"))
	})

	ginkgo.It("checks busy-target before the holds store", func() {
		writeDryRunRegistry(dir, "a.json", map[string]any{
			"sessionId": dryRunTestSession, "status": "busy", "pid": 1,
		})
		body, _ := json.Marshal(map[string]any{"holds": map[string]any{
			dryRunTestSession: map[string]any{"reason": "operator pause"},
		}})
		gomega.Expect(os.WriteFile(holdsPath, body, 0o600)).To(gomega.Succeed())
		stdout, exit := dryRunRefusal(context.Background(), dryRunTestSession)
		gomega.Expect(exit).To(gomega.Equal(1))
		gomega.Expect(stdout).To(gomega.Equal(
			"busy-target\n❌ busy-target: the target is mid-turn (status busy)\n"))
	})

	ginkgo.It("refuses held-session when the holds store names the session", func() {
		writeDryRunRegistry(dir, "a.json", map[string]any{
			"sessionId": dryRunTestSession, "status": "idle", "pid": 1,
		})
		body, _ := json.Marshal(map[string]any{"holds": map[string]any{
			dryRunTestSession: map[string]any{"reason": "operator pause"},
		}})
		gomega.Expect(os.WriteFile(holdsPath, body, 0o600)).To(gomega.Succeed())
		stdout, exit := dryRunRefusal(context.Background(), dryRunTestSession)
		gomega.Expect(exit).To(gomega.Equal(1))
		gomega.Expect(stdout).To(gomega.Equal(
			"held-session\n❌ held-session: held: operator pause\n"))
	})

	ginkgo.It("refuses held-session with the default reason when the hold carries none", func() {
		writeDryRunRegistry(dir, "a.json", map[string]any{
			"sessionId": dryRunTestSession, "status": "idle", "pid": 1,
		})
		body, _ := json.Marshal(map[string]any{"holds": map[string]any{
			dryRunTestSession: map[string]any{},
		}})
		gomega.Expect(os.WriteFile(holdsPath, body, 0o600)).To(gomega.Succeed())
		stdout, exit := dryRunRefusal(context.Background(), dryRunTestSession)
		gomega.Expect(exit).To(gomega.Equal(1))
		gomega.Expect(stdout).To(gomega.Equal("held-session\n❌ held-session: held: held\n"))
	})

	ginkgo.It("reads a corrupt holds store as nothing held", func() {
		writeDryRunRegistry(dir, "a.json", map[string]any{
			"sessionId": dryRunTestSession, "status": "idle", "pid": 1,
		})
		gomega.Expect(os.WriteFile(holdsPath, []byte("{not json"), 0o600)).To(gomega.Succeed())
		stdout, exit := dryRunRefusal(context.Background(), dryRunTestSession)
		gomega.Expect(exit).To(gomega.Equal(0))
		gomega.Expect(stdout).To(gomega.Equal("would-restart\n"))
	})

	ginkgo.It("falls back to the legacy holds store when the moved store is missing", func() {
		// `scripts/tests/test_restart_worker_holds.py` case 1: the pre-move store at
		// ~/.claude/state/session-holds.json is read when the moved XDG store does not
		// exist yet, so an operator hold set before the move is not read as not-held.
		home := ginkgo.GinkgoT().TempDir()
		xdg := ginkgo.GinkgoT().TempDir()
		ginkgo.GinkgoT().Setenv("HOME", home)
		ginkgo.GinkgoT().Setenv("XDG_STATE_HOME", xdg)
		ginkgo.GinkgoT().Setenv("SUPERVISOR_SESSION_HOLDS", "")
		writeDryRunRegistry(dir, "a.json", map[string]any{
			"sessionId": dryRunTestSession, "status": "idle", "pid": 1,
		})
		holdsDir := filepath.Join(home, ".claude", "state")
		gomega.Expect(os.MkdirAll(holdsDir, 0o755)).To(gomega.Succeed())
		body, _ := json.Marshal(map[string]any{"holds": map[string]any{
			dryRunTestSession: map[string]any{"reason": "operator pause"},
		}})
		gomega.Expect(os.WriteFile(
			filepath.Join(holdsDir, "session-holds.json"), body, 0o600)).To(gomega.Succeed())
		stdout, exit := dryRunRefusal(context.Background(), dryRunTestSession)
		gomega.Expect(exit).To(gomega.Equal(1))
		gomega.Expect(stdout).To(gomega.Equal(
			"held-session\n❌ held-session: held: operator pause\n"))
	})

	ginkgo.It("never falls back to the legacy store when an explicit path is set", func() {
		// `scripts/tests/test_restart_worker_holds.py` case 2: SUPERVISOR_SESSION_HOLDS
		// names the one store to read; a legacy file beside it is never consulted.
		home := ginkgo.GinkgoT().TempDir()
		xdg := ginkgo.GinkgoT().TempDir()
		ginkgo.GinkgoT().Setenv("HOME", home)
		ginkgo.GinkgoT().Setenv("XDG_STATE_HOME", xdg)
		ginkgo.GinkgoT().Setenv("SUPERVISOR_SESSION_HOLDS",
			filepath.Join(home, "explicit-missing.json"))
		writeDryRunRegistry(dir, "a.json", map[string]any{
			"sessionId": dryRunTestSession, "status": "idle", "pid": 1,
		})
		holdsDir := filepath.Join(home, ".claude", "state")
		gomega.Expect(os.MkdirAll(holdsDir, 0o755)).To(gomega.Succeed())
		body, _ := json.Marshal(map[string]any{"holds": map[string]any{
			dryRunTestSession: map[string]any{"reason": "operator pause"},
		}})
		gomega.Expect(os.WriteFile(
			filepath.Join(holdsDir, "session-holds.json"), body, 0o600)).To(gomega.Succeed())
		stdout, exit := dryRunRefusal(context.Background(), dryRunTestSession)
		gomega.Expect(exit).To(gomega.Equal(0))
		gomega.Expect(stdout).To(gomega.Equal("would-restart\n"))
	})
})
