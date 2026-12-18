// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"bytes"
	"context"
	"encoding/json"
	stderrors "errors"
	"log"
	"os"
	"path/filepath"

	libtime "github.com/bborbe/time"
	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"

	"github.com/bborbe/claude-supervisor/pkg/sessionholds"
)

func newReserveTestSupervisor() *supervisor {
	s, ok := NewSupervisor(
		"claude",
		libtime.NewCurrentDateTime(),
		"http://localhost:0",
		NewSessionStore(ginkgo.GinkgoT().TempDir()),
	).(*supervisor)
	gomega.Expect(ok).To(gomega.BeTrue())
	return s
}

func captureReserveLog() (*bytes.Buffer, func()) {
	var buf bytes.Buffer
	previous := log.Writer()
	log.SetOutput(&buf)
	return &buf, func() { log.SetOutput(previous) }
}

// The durable hand-resume hold is the mark the cc-* launcher writes before exec.
// It outlives the interactive process, so the wrapper still declines to resume
// the id after the operator's tab exits — the window the measured incident fell
// into (interactive exited 18:42:18, wrapper spawned 18:42:20).
var _ = ginkgo.Describe("resume guard on an operator hold", func() {
	ginkgo.It("refuses a resume when the session is held and logs the reason", func() {
		s := newReserveTestSupervisor()
		s.hold = func(context.Context, string) (HoldState, string) {
			return HoldHeld, "operator hand-resume"
		}
		buf, restore := captureReserveLog()
		defer restore()

		err := s.reserve(context.Background(), "s1")
		gomega.Expect(err).To(gomega.HaveOccurred())
		gomega.Expect(stderrors.Is(err, ErrSessionLive)).To(gomega.BeTrue())
		gomega.Expect(buf.String()).To(gomega.ContainSubstring("agent s1: refusing resume — held: operator hand-resume"))
	})

	ginkgo.It("refuses a resume when the hold state cannot be read", func() {
		s := newReserveTestSupervisor()
		s.hold = func(context.Context, string) (HoldState, string) { return HoldUnknown, "" }
		buf, restore := captureReserveLog()
		defer restore()

		err := s.reserve(context.Background(), "s1")
		gomega.Expect(err).To(gomega.HaveOccurred())
		gomega.Expect(stderrors.Is(err, ErrSessionLive)).To(gomega.BeTrue())
		gomega.Expect(buf.String()).To(gomega.ContainSubstring("hold state of \"s1\" could not be read — refusing resume"))
	})

	ginkgo.It("allows a resume when the session is not held", func() {
		s := newReserveTestSupervisor()
		s.hold = func(context.Context, string) (HoldState, string) { return HoldNotHeld, "" }

		gomega.Expect(s.reserve(context.Background(), "s1")).To(gomega.Succeed())
	})

	ginkgo.It("skips the hold check when no hold check is wired", func() {
		s := newReserveTestSupervisor()
		s.hold = nil

		gomega.Expect(s.reserve(context.Background(), "s1")).To(gomega.Succeed())
	})
})

// NewResumeHold reads the session-holds store the launcher writes.
var _ = ginkgo.Describe("NewResumeHold", func() {
	ctx := context.Background()

	const held = "aaaaaaaa-1111-2222-3333-444444444444"

	deps := func(dir string) sessionholds.Deps {
		return sessionholds.Deps{
			StorePath:   filepath.Join(dir, "session-holds.json"),
			LockPath:    filepath.Join(dir, "session-holds.json.lock"),
			RegistryDir: filepath.Join(dir, "sessions"),
			RoleMapPath: filepath.Join(dir, "role-map.json"),
			Panes:       func(context.Context) ([]sessionholds.Pane, error) { return []sessionholds.Pane{}, nil },
		}
	}

	seed := func(dir string, entries map[string]string) {
		document := map[string]any{"version": 1, "holds": map[string]any{}}
		holds := document["holds"].(map[string]any)
		for sid, reason := range entries {
			holds[sid] = map[string]any{"reason": reason, "held_at": "2026-12-01T00:00:00Z", "held_by": "operator"}
		}
		raw, err := json.Marshal(document)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(os.WriteFile(filepath.Join(dir, "session-holds.json"), raw, 0o600)).To(gomega.Succeed())
	}

	ginkgo.It("reports HoldHeld with the reason for a store entry", func() {
		dir := ginkgo.GinkgoT().TempDir()
		seed(dir, map[string]string{held: "operator hand-resume"})
		state, reason := NewResumeHold(deps(dir))(ctx, held)
		gomega.Expect(state).To(gomega.Equal(HoldHeld))
		gomega.Expect(reason).To(gomega.Equal("operator hand-resume"))
	})

	ginkgo.It("reports HoldNotHeld for a clean session", func() {
		dir := ginkgo.GinkgoT().TempDir()
		seed(dir, map[string]string{})
		state, reason := NewResumeHold(deps(dir))(ctx, held)
		gomega.Expect(state).To(gomega.Equal(HoldNotHeld))
		gomega.Expect(reason).To(gomega.BeEmpty())
	})

	ginkgo.It("reports HoldUnknown when the pane list cannot be read and a Hold window is configured", func() {
		dir := ginkgo.GinkgoT().TempDir()
		seed(dir, map[string]string{})
		gomega.Expect(os.WriteFile(filepath.Join(dir, "role-map.json"),
			[]byte(`{"Hold": {"window_id": 11}}`), 0o600)).To(gomega.Succeed())
		broken := deps(dir)
		broken.Panes = func(context.Context) ([]sessionholds.Pane, error) {
			return nil, os.ErrDeadlineExceeded
		}
		state, _ := NewResumeHold(broken)(ctx, held)
		gomega.Expect(state).To(gomega.Equal(HoldUnknown))
	})

	ginkgo.It("reports HoldNotHeld for an empty session id", func() {
		dir := ginkgo.GinkgoT().TempDir()
		seed(dir, map[string]string{held: "operator hand-resume"})
		state, _ := NewResumeHold(deps(dir))(ctx, "")
		gomega.Expect(state).To(gomega.Equal(HoldNotHeld))
	})
})

// The process-table check is the live-overlap backstop behind the hold: it must
// match the id EXACTLY and ignore `--mcp-stdio` helper grandchildren.
var _ = ginkgo.Describe("resume guard on a process-table holder", func() {
	ginkgo.It("refuses a resume when an external process holds the id in the process table", func() {
		s := newReserveTestSupervisor()
		s.ps = fakePsReader{table: PsTable{{"4242", "claude --resume s1"}}}
		buf, restore := captureReserveLog()
		defer restore()

		err := s.reserve(context.Background(), "s1")
		gomega.Expect(err).To(gomega.HaveOccurred())
		gomega.Expect(stderrors.Is(err, ErrSessionLive)).To(gomega.BeTrue())
		gomega.Expect(buf.String()).To(gomega.ContainSubstring("refusing resume — external holder"))
		gomega.Expect(buf.String()).To(gomega.ContainSubstring("4242"))
	})

	ginkgo.It("allows a resume when the process table shows no holder", func() {
		s := newReserveTestSupervisor()
		s.ps = fakePsReader{table: PsTable{{"1", "launchd"}}}

		gomega.Expect(s.reserve(context.Background(), "s1")).To(gomega.Succeed())
	})

	ginkgo.It("skips the process-holder check when no ps reader is wired", func() {
		s := newReserveTestSupervisor()
		s.ps = nil

		gomega.Expect(s.reserve(context.Background(), "s1")).To(gomega.Succeed())
	})

	ginkgo.It("skips on a ps read error and logs a WARNING", func() {
		s := newReserveTestSupervisor()
		s.ps = fakePsReader{err: stderrors.New("ps failed")}
		buf, restore := captureReserveLog()
		defer restore()

		gomega.Expect(s.reserve(context.Background(), "s1")).To(gomega.Succeed())
		gomega.Expect(buf.String()).To(gomega.ContainSubstring("process-holder check was skipped"))
	})

	ginkgo.It("does not match a session id that is only a prefix", func() {
		s := newReserveTestSupervisor()
		s.ps = fakePsReader{table: PsTable{{"4242", "claude --resume s123"}}}

		gomega.Expect(s.reserve(context.Background(), "s1")).To(gomega.Succeed())
	})

	ginkgo.It("ignores an --mcp-stdio helper grandchild carrying the session id", func() {
		s := newReserveTestSupervisor()
		s.ps = fakePsReader{table: PsTable{
			{"4242", "claude --mcp-stdio --session-id s1"},
		}}

		gomega.Expect(s.reserve(context.Background(), "s1")).To(gomega.Succeed())
	})

	ginkgo.It("refuses when the launcher parent and its claude child both carry the id", func() {
		s := newReserveTestSupervisor()
		s.ps = fakePsReader{table: PsTable{
			{"4241", "bash cc-private-sa --resume s1"},
			{"4242", "claude --resume s1"},
		}}

		err := s.reserve(context.Background(), "s1")
		gomega.Expect(err).To(gomega.HaveOccurred())
		gomega.Expect(stderrors.Is(err, ErrSessionLive)).To(gomega.BeTrue())
	})
})
