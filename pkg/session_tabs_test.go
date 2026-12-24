// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

const sessionTabSocket = "/tmp/cc-detach-501/cc-7.sock"

// sessionTabWorld is one machine: its processes and its WezTerm panes. Opening a
// tab adds a client and a pane, closing one removes both — what the real
// commands do.
type sessionTabWorld struct {
	mu        sync.Mutex
	procs     DtachSnapshot
	panes     []PaneRecord
	activated []int
	opened    int
	closed    []int
	// deadClient makes an opened tab show no client, as `dtach -a` on a socket
	// nobody serves does.
	deadClient bool
	// endsWithTab makes closing a pane end the session as well.
	endsWithTab bool
	// endsOnOpen makes the session end while its new tab is being opened.
	endsOnOpen bool
	// opening, when set, is signalled on every open, which then waits for proceed.
	opening chan struct{}
	proceed chan struct{}
}

func (w *sessionTabWorld) snapshot(context.Context) (DtachSnapshot, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	return append(DtachSnapshot{}, w.procs...), nil
}

func (w *sessionTabWorld) List(context.Context) ([]PaneRecord, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	return append([]PaneRecord{}, w.panes...), nil
}

func (w *sessionTabWorld) Activate(_ context.Context, paneID int) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.activated = append(w.activated, paneID)
	return nil
}

func (w *sessionTabWorld) OpenClient(_ context.Context, socket string) (int, error) {
	if w.opening != nil {
		w.opening <- struct{}{}
		<-w.proceed
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	w.opened++
	paneID := 100 + w.opened
	w.panes = append(w.panes, PaneRecord{PaneID: paneID, TTYName: "/dev/ttys100"})
	if !w.deadClient {
		w.procs = append(w.procs, DtachProc{
			PID: 9000 + w.opened, PPID: 1, TTY: "ttys100", Args: "dtach -a " + socket + " -r ctrl_l",
		})
	}
	if w.endsOnOpen {
		w.procs = DtachSnapshot{}
	}
	return paneID, nil
}

func (w *sessionTabWorld) ClosePane(ctx context.Context, paneID int) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	w.closed = append(w.closed, paneID)
	tty := ""
	panes := []PaneRecord{}
	for _, pane := range w.panes {
		if pane.PaneID == paneID {
			tty = pane.TTYName
			continue
		}
		panes = append(panes, pane)
	}
	w.panes = panes
	procs := DtachSnapshot{}
	for _, proc := range w.procs {
		if "/dev/"+proc.TTY == tty || (w.endsWithTab && proc.PID == 42) {
			continue
		}
		procs = append(procs, proc)
	}
	w.procs = procs
	return nil
}

func (w *sessionTabWorld) has(pid int) bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	_, ok := w.procs.byPID()[pid]
	return ok
}

var _ = ginkgo.Describe("SessionTabs", func() {
	var (
		ctx      context.Context
		world    *sessionTabWorld
		registry *fakeFleetRegistry
		tabs     *sessionTabs
	)

	server := DtachProc{PID: 41, PPID: 2, TTY: "??", Args: "dtach -A " + sessionTabSocket + " -r winch"}
	claude := DtachProc{PID: 42, PPID: 41, TTY: "ttys050", Args: "claude --resume s1"}
	client := DtachProc{PID: 43, PPID: 2, TTY: "ttys010", Args: "dtach -a " + sessionTabSocket + " -r ctrl_l"}

	ginkgo.BeforeEach(func() {
		ctx = context.Background()
		world = &sessionTabWorld{procs: DtachSnapshot{server, claude}}
		registry = &fakeFleetRegistry{entries: []RegistryEntry{{SessionID: "s1", PID: 42}}}
		tabs = NewSessionTabs(registry, world, world, world.snapshot).(*sessionTabs)
		tabs.wait = 50 * time.Millisecond
		tabs.poll = time.Millisecond
	})

	expectRefusal := func(err error, token string) {
		var refusal *SessionTabRefusedError
		gomega.ExpectWithOffset(1, errors.As(err, &refusal)).To(gomega.BeTrue(), "got %v", err)
		gomega.ExpectWithOffset(1, refusal.Token).To(gomega.Equal(token))
		gomega.ExpectWithOffset(1, world.opened).To(gomega.BeZero())
		gomega.ExpectWithOffset(1, world.closed).To(gomega.BeEmpty())
	}

	ginkgo.Describe("Attach", func() {
		ginkgo.It("opens and focuses a tab for a session without one", func() {
			result, err := tabs.Attach(ctx, "s1")

			gomega.Expect(err).NotTo(gomega.HaveOccurred())
			gomega.Expect(*result).To(gomega.Equal(SessionTabAttachResult{PaneID: 101, Opened: true}))
			gomega.Expect(world.activated).To(gomega.Equal([]int{101}))
			gomega.Expect(world.has(42)).To(gomega.BeTrue())
		})

		ginkgo.It("focuses the tab a dtach session already has", func() {
			world.procs = append(world.procs, client)
			world.panes = []PaneRecord{{PaneID: 7, TTYName: "/dev/ttys010"}}

			result, err := tabs.Attach(ctx, "s1")

			gomega.Expect(err).NotTo(gomega.HaveOccurred())
			gomega.Expect(*result).To(gomega.Equal(SessionTabAttachResult{PaneID: 7}))
			gomega.Expect(world.activated).To(gomega.Equal([]int{7}))
			gomega.Expect(world.opened).To(gomega.BeZero())
		})

		ginkgo.It("focuses the tab of a session that runs without dtach", func() {
			world.procs = DtachSnapshot{{PID: 42, PPID: 2, TTY: "ttys010", Args: "claude"}}
			world.panes = []PaneRecord{{PaneID: 7, TTYName: "/dev/ttys010"}}

			result, err := tabs.Attach(ctx, "s1")

			gomega.Expect(err).NotTo(gomega.HaveOccurred())
			gomega.Expect(result.PaneID).To(gomega.Equal(7))
		})

		ginkgo.It("opens one tab for concurrent requests", func() {
			world.opening = make(chan struct{}, 8)
			world.proceed = make(chan struct{})
			var wg sync.WaitGroup
			results := make([]*SessionTabAttachResult, 8)
			for i := range results {
				wg.Add(1)
				go func() {
					defer ginkgo.GinkgoRecover()
					defer wg.Done()
					result, err := tabs.Attach(ctx, "s1")
					gomega.Expect(err).NotTo(gomega.HaveOccurred())
					results[i] = result
				}()
			}
			<-world.opening
			// One open is held in the middle; without the lock the others join it.
			gomega.Consistently(world.opening, 100*time.Millisecond).ShouldNot(gomega.Receive())
			close(world.proceed)
			wg.Wait()

			gomega.Expect(world.opened).To(gomega.Equal(1))
			for _, result := range results {
				gomega.Expect(result.PaneID).To(gomega.Equal(101))
			}
		})

		ginkgo.It("refuses a session that is open in another terminal", func() {
			world.procs = append(world.procs, client)

			_, err := tabs.Attach(ctx, "s1")

			expectRefusal(err, SessionTabElsewhere)
			gomega.Expect(err.Error()).To(gomega.ContainSubstring("ttys010"))
		})

		ginkgo.It("refuses a session whose process is gone", func() {
			world.procs = DtachSnapshot{server}
			_, err := tabs.Attach(ctx, "s1")
			expectRefusal(err, SessionTabGone)
		})

		ginkgo.It("refuses a session the registry does not list", func() {
			_, err := tabs.Attach(ctx, "unknown")
			expectRefusal(err, SessionTabGone)
		})

		ginkgo.It("refuses a session with neither a tab nor dtach", func() {
			world.procs = DtachSnapshot{{PID: 42, PPID: 2, TTY: "??", Args: "claude"}}
			_, err := tabs.Attach(ctx, "s1")
			expectRefusal(err, SessionTabNotDtach)
		})

		ginkgo.It("closes the new tab when the session ends meanwhile, and calls it a failure", func() {
			world.endsOnOpen = true

			_, err := tabs.Attach(ctx, "s1")

			var refused *SessionTabRefusedError
			gomega.Expect(errors.As(err, &refused)).To(gomega.BeFalse())
			gomega.Expect(err).To(gomega.MatchError(gomega.ContainSubstring("not running any more")))
			gomega.Expect(world.closed).To(gomega.Equal([]int{101}))
		})

		ginkgo.It("finishes the open tab when the caller disconnects", func() {
			world.opening = make(chan struct{}, 1)
			world.proceed = make(chan struct{})
			callerCtx, cancel := context.WithCancel(ctx)
			go func() {
				<-world.opening
				cancel()
				close(world.proceed)
			}()

			result, err := tabs.Attach(callerCtx, "s1")

			gomega.Expect(err).NotTo(gomega.HaveOccurred())
			gomega.Expect(result.PaneID).To(gomega.Equal(101))
		})

		ginkgo.It("refuses a pid that another program has taken over", func() {
			world.procs = DtachSnapshot{server, {PID: 42, PPID: 41, TTY: "ttys050", Args: "/bin/zsh -l"}}
			_, err := tabs.Attach(ctx, "s1")
			expectRefusal(err, SessionTabGone)
		})

		ginkgo.It("prefers the process dtach holds when two carry the session", func() {
			registry.entries = []RegistryEntry{{SessionID: "s1", PID: 60}, {SessionID: "s1", PID: 42}}
			world.procs = append(world.procs, DtachProc{PID: 60, PPID: 2, TTY: "??", Args: "claude"})

			result, err := tabs.Attach(ctx, "s1")

			gomega.Expect(err).NotTo(gomega.HaveOccurred())
			gomega.Expect(result.Opened).To(gomega.BeTrue())
		})

		ginkgo.It("closes the new tab when it does not attach", func() {
			world.deadClient = true

			_, err := tabs.Attach(ctx, "s1")

			gomega.Expect(err).To(gomega.MatchError(gomega.ContainSubstring("did not attach")))
			gomega.Expect(world.closed).To(gomega.Equal([]int{101}))
			gomega.Expect(world.panes).To(gomega.BeEmpty())
		})
	})

	ginkgo.Describe("Detach", func() {
		ginkgo.It("closes the tab and leaves the session running", func() {
			world.procs = append(world.procs, client)
			world.panes = []PaneRecord{
				{PaneID: 7, TTYName: "/dev/ttys010"}, {PaneID: 8, TTYName: "/dev/ttys011"},
			}
			// Another session's client, on its own socket.
			world.procs = append(world.procs, DtachProc{
				PID: 53, PPID: 2, TTY: "ttys011", Args: "dtach -a /tmp/cc-detach-501/cc-8.sock -r ctrl_l",
			})

			closed, err := tabs.Detach(ctx, "s1")

			gomega.Expect(err).NotTo(gomega.HaveOccurred())
			gomega.Expect(closed).To(gomega.Equal([]int{7}))
			gomega.Expect(world.panes).To(gomega.HaveLen(1), "another session's tab stays open")
			gomega.Expect(world.has(41)).To(gomega.BeTrue(), "the dtach server stays")
			gomega.Expect(world.has(42)).To(gomega.BeTrue(), "claude stays")
		})

		ginkgo.It("refuses a session that runs directly in the tab", func() {
			world.procs = DtachSnapshot{{PID: 42, PPID: 2, TTY: "ttys010", Args: "claude"}}
			world.panes = []PaneRecord{{PaneID: 7, TTYName: "/dev/ttys010"}}

			_, err := tabs.Detach(ctx, "s1")

			expectRefusal(err, SessionTabNotDtach)
			gomega.Expect(err.Error()).To(gomega.ContainSubstring("dtach"))
		})

		ginkgo.It("never closes the parent's tab for a claude started inside its shell", func() {
			registry.entries = append(registry.entries, RegistryEntry{SessionID: "child", PID: 45})
			world.procs = append(
				world.procs, client,
				DtachProc{PID: 44, PPID: 42, TTY: "ttys050", Args: "/bin/zsh -c claude -p hi"},
				DtachProc{PID: 45, PPID: 44, TTY: "ttys050", Args: "claude -p hi"},
			)
			world.panes = []PaneRecord{{PaneID: 7, TTYName: "/dev/ttys010"}}

			_, err := tabs.Detach(ctx, "child")

			expectRefusal(err, SessionTabNotDtach)
			gomega.Expect(world.panes).To(gomega.HaveLen(1))
		})

		ginkgo.It("refuses a session no tab shows", func() {
			_, err := tabs.Detach(ctx, "s1")
			expectRefusal(err, SessionTabNoPane)
		})

		ginkgo.It("never reports success when the session ended with its tab", func() {
			world.procs = append(world.procs, client)
			world.panes = []PaneRecord{{PaneID: 7, TTYName: "/dev/ttys010"}}
			world.endsWithTab = true

			_, err := tabs.Detach(ctx, "s1")

			var refused *SessionTabRefusedError
			gomega.Expect(errors.As(err, &refused)).To(gomega.BeFalse(), "a closed tab is no refusal")
			gomega.Expect(err).To(gomega.MatchError(gomega.ContainSubstring("not running any more")))
		})
	})
})

var _ = ginkgo.Describe("weztermPaneJoiner DtachHeldPIDs", func() {
	ginkgo.It("names only the pids under a dtach server", func() {
		joiner := &weztermPaneJoiner{
			now: time.Now,
			readSnapshot: func(context.Context) (DtachSnapshot, error) {
				return ParseDtachProcs(dtachPSFixture), nil
			},
		}
		gomega.Expect(dtachHeld(context.Background(), joiner, []int{10350, 4242})).
			To(gomega.Equal(map[int]bool{10350: true}))
	})

	ginkgo.It("answers nothing for a joiner that cannot say", func() {
		gomega.Expect(dtachHeld(context.Background(), &fakeJoiner{}, []int{1})).To(gomega.BeEmpty())
	})
})

var _ = ginkgo.Describe("weztermSessionTabTerminal", func() {
	var log string
	var terminal SessionTabTerminal

	ginkgo.BeforeEach(func() {
		log = filepath.Join(ginkgo.GinkgoT().TempDir(), "argv")
		terminal = NewWeztermSessionTabTerminal(writeFakeBinary(
			"#!/bin/sh\necho \"$@\" >> " + log + "\n" +
				"case \"$*\" in *spawn*) echo 77;; *99*) echo 'no such pane' >&2; exit 1;; esac\n",
		))
	})

	argv := func() string {
		raw, err := os.ReadFile(log)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		return strings.TrimSpace(string(raw))
	}

	ginkgo.It("attaches a client and never starts a session", func() {
		if _, err := resolveDtachBinary(); err != nil {
			ginkgo.Skip("dtach is not installed")
		}
		paneID, err := terminal.OpenClient(context.Background(), sessionTabSocket)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(paneID).To(gomega.Equal(77))
		gomega.Expect(argv()).To(gomega.MatchRegexp(
			`^cli --no-auto-start spawn -- \S*dtach -a ` + sessionTabSocket + ` -r ctrl_l$`))
	})

	ginkgo.It("closes a pane with a bare kill-pane and reports why it failed", func() {
		gomega.Expect(terminal.ClosePane(context.Background(), 7)).To(gomega.Succeed())
		gomega.Expect(argv()).To(gomega.Equal("cli --no-auto-start kill-pane --pane-id 7"))
		gomega.Expect(terminal.ClosePane(context.Background(), 99)).
			To(gomega.MatchError(gomega.ContainSubstring("no such pane")))
	})
})

var _ = ginkgo.Describe("row state dtach", func() {
	ginkgo.It("is carried per row by the single and the batch read", func() {
		joiner := &dtachJoiner{fakeJoiner: fakeJoiner{panes: map[int]string{42: "7"}}, held: map[int]bool{42: true}}
		single := &RowStateSurface{Joiner: joiner}
		gomega.Expect(single.dtachFor(context.Background(), RowSessionTypeInteractive, &RegistryEntry{PID: 42})).
			To(gomega.BeTrue())
		gomega.Expect(single.dtachFor(context.Background(), RowSessionTypeHeadless, &RegistryEntry{PID: 42})).
			To(gomega.BeFalse())

		batch := &RowStateBatchSurface{Joiner: joiner}
		rows := []RowStateResult{
			{SessionType: RowSessionTypeInteractive}, {SessionType: RowSessionTypeInteractive},
		}
		batch.fillPanes(context.Background(), rows, []rowStatePaneCandidate{
			{index: 0, entry: &RegistryEntry{PID: 42}}, {index: 1, entry: &RegistryEntry{PID: 43}},
		})
		gomega.Expect(rows[0].Dtach).To(gomega.BeTrue())
		gomega.Expect(rows[0].Pane).To(gomega.Equal("7"))
		gomega.Expect(rows[1].Dtach).To(gomega.BeFalse())
	})
})

// dtachJoiner is a fakeJoiner that also answers which pids dtach holds.
type dtachJoiner struct {
	fakeJoiner
	held map[int]bool
}

func (j *dtachJoiner) DtachHeldPIDs(context.Context, []int) (map[int]bool, error) {
	return j.held, nil
}
