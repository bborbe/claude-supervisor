// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"context"
	"errors"
	"time"

	libtime "github.com/bborbe/time"
	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

type runningSessionsWorld struct {
	sessionTabWorld
	panesErr error
	reads    int
	rows     map[string][]VaultAPIRow
	rowsErr  error
	now      time.Time
}

func (w *runningSessionsWorld) List(ctx context.Context) ([]PaneRecord, error) {
	w.reads++
	if w.panesErr != nil {
		return nil, w.panesErr
	}
	return w.sessionTabWorld.List(ctx)
}

type runningSessionsVaults struct{}

func (runningSessionsVaults) List(context.Context) ([]Vault, error) {
	return []Vault{{Name: "v"}}, nil
}

func (w *runningSessionsWorld) ListRows(_ context.Context, kind, _ string) ([]VaultAPIRow, error) {
	return w.rows[kind], w.rowsErr
}

var _ = ginkgo.Describe("RunningSessions", func() {
	var (
		ctx      context.Context
		world    *runningSessionsWorld
		registry *fakeFleetRegistry
		sessions RunningSessions
	)

	ginkgo.BeforeEach(func() {
		ctx = context.Background()
		world = &runningSessionsWorld{now: time.Unix(1000, 0)}
		world.procs = DtachSnapshot{
			{PID: 41, PPID: 2, TTY: "??", Args: "dtach -A " + sessionTabSocket + " -r winch"},
			{PID: 42, PPID: 41, TTY: "ttys050", Args: "claude --resume s1"},
			{PID: 52, PPID: 2, TTY: "??", Args: "claude -p"},
			{PID: 62, PPID: 2, TTY: "ttys020", Args: "vim"},
		}
		registry = &fakeFleetRegistry{entries: []RegistryEntry{
			{SessionID: "s1", PID: 42, Name: "Tab", Entrypoint: "cli", Status: "idle", Cwd: "/w"},
			{SessionID: "s2", PID: 52, Name: "Agent", Entrypoint: "sdk-cli", Status: "busy"},
			{SessionID: "reused-pid", PID: 62, Name: "Dead"},
			{SessionID: "gone", PID: 72, Name: "Gone"},
		}}
		sessions = NewRunningSessions(registry, world, world.snapshot, runningSessionsVaults{}, world,
			libtime.CurrentDateTimeGetterFunc(func() libtime.DateTime { return libtime.DateTime(world.now) }))
	})

	list := func() *RunningSessionList {
		result, err := sessions.List(ctx)
		gomega.ExpectWithOffset(1, err).NotTo(gomega.HaveOccurred())
		return result
	}
	attachClient := func() {
		world.procs = append(world.procs, DtachProc{
			PID: 43, PPID: 2, TTY: "ttys010", Args: "dtach -a " + sessionTabSocket + " -r ctrl_l",
		})
	}

	ginkgo.It("lists every running session, by name, and no dead one", func() {
		gomega.Expect(list().Sessions).To(gomega.Equal([]RunningSession{
			{ID: "s2", Name: "Agent", Type: RunningSessionHeadless, Status: "busy", Tab: RunningSessionTabNone},
			{
				ID: "s1", Name: "Tab", Type: RunningSessionInteractive, Status: "idle", Cwd: "/w",
				Tab: RunningSessionTabNone, CanAttach: true,
			},
		}))
	})

	ginkgo.It("offers show and detach for a dtach session with a tab", func() {
		attachClient()
		world.panes = []PaneRecord{{PaneID: 7, TTYName: "/dev/ttys010"}}
		tab := list().Sessions[1]
		gomega.Expect(tab.Tab).To(gomega.Equal(RunningSessionTabOpen))
		gomega.Expect([]bool{tab.CanShow, tab.CanAttach, tab.CanDetach}).To(gomega.Equal([]bool{true, false, true}))
	})

	ginkgo.It("offers no detach without dtach: closing that tab would end the session", func() {
		world.procs = DtachSnapshot{{PID: 42, PPID: 2, TTY: "ttys010", Args: "claude"}}
		world.panes = []PaneRecord{{PaneID: 7, TTYName: "/dev/ttys010"}}
		tab := list().Sessions[0]
		gomega.Expect([]bool{tab.CanShow, tab.CanAttach, tab.CanDetach}).To(gomega.Equal([]bool{true, false, false}))
	})

	ginkgo.It("offers nothing for a session another terminal shows", func() {
		attachClient()
		tab := list().Sessions[1]
		gomega.Expect(tab.Tab).To(gomega.Equal(RunningSessionTabElsewhere))
		gomega.Expect([]bool{tab.CanShow, tab.CanAttach, tab.CanDetach}).To(gomega.Equal([]bool{false, false, false}))
	})

	ginkgo.It("names the page of a session, an open one before a finished one", func() {
		world.rows = map[string][]VaultAPIRow{
			OpenKindTask: {{Title: "Old", SessionID: "s1", Status: "completed"}},
			OpenKindGoal: {{Title: "Now", SessionID: "s1", Status: "in_progress"}, {Title: "None"}},
		}
		result := list()
		gomega.Expect(result.Sessions[0].Page).To(gomega.BeNil())
		gomega.Expect(result.Sessions[1].Page).To(gomega.Equal(
			&RunningSessionPage{Vault: "v", Kind: OpenKindGoal, Title: "Now"}))
	})

	ginkgo.It("still lists the sessions when WezTerm and the vaults cannot be read", func() {
		world.panesErr = errors.New("no wezterm")
		world.rowsErr = errors.New("no vault-api")
		result := list()
		gomega.Expect(result.Sessions).To(gomega.HaveLen(2))
		gomega.Expect(result.Sessions[1].Tab).To(gomega.Equal(RunningSessionTabUnknown))
		gomega.Expect(result.Sessions[1].CanAttach).To(gomega.BeFalse())
		gomega.Expect(result.Warnings).To(gomega.HaveLen(2))
	})

	ginkgo.It("shares one reading until it is old", func() {
		list()
		list()
		gomega.Expect(world.reads).To(gomega.Equal(1))
		world.now = world.now.Add(RunningSessionsTTL)
		list()
		gomega.Expect(world.reads).To(gomega.Equal(2))
	})
})
