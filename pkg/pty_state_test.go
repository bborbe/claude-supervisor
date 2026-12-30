// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"time"

	libtime "github.com/bborbe/time"
	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

func ptyAssistantEntry(text string) string {
	return `{"type":"assistant","timestamp":"2026-12-29T10:00:30.000Z","message":{"role":"assistant","content":[{"type":"text","text":"` + text + `"}]}}`
}

func ptyAttachmentEntry(payloadSize int) string {
	return `{"type":"attachment","timestamp":"2026-12-29T10:00:20.000Z","attachment":{"type":"file","content":"` +
		strings.Repeat("x", payloadSize) + `"}}`
}

func ptyTranscriptPath(projectsDir, cwd, sessionID string) string {
	slug := strings.NewReplacer("/", "-", ".", "-").Replace(cwd)
	return filepath.Join(projectsDir, slug, sessionID+".jsonl")
}

var _ = ginkgo.Describe("PTY transcript state", func() {
	var (
		ctx  context.Context
		dir  string
		path string
	)

	ginkgo.BeforeEach(func() {
		ctx = context.Background()
		dir = ginkgo.GinkgoT().TempDir()
		path = filepath.Join(dir, tabSessionID+".jsonl")
	})

	ginkgo.Describe("scanTranscriptTurnMarker", func() {
		ginkgo.It("derives generating from a user marker before the last 256 KB of the transcript", func() {
			appendEntries(path, userEntry("Write the numbers from 1 to 400 in words, one per line."))
			// The long turn's attachment entries push the turn-start marker far
			// beyond the 256 KB tail window the old read used.
			appendEntries(path, ptyAttachmentEntry(120*1024), ptyAttachmentEntry(120*1024), ptyAttachmentEntry(120*1024))

			info, err := os.Stat(path)
			gomega.Expect(err).NotTo(gomega.HaveOccurred())
			gomega.Expect(info.Size()).To(gomega.BeNumerically(">", 256*1024))
			raw, err := os.ReadFile(path)
			gomega.Expect(err).NotTo(gomega.HaveOccurred())
			gomega.Expect(string(raw[info.Size()-256*1024:])).NotTo(gomega.ContainSubstring(`"type":"user"`))

			offset, state, err := scanTranscriptTurnMarker(ctx, path, 0, "")
			gomega.Expect(err).NotTo(gomega.HaveOccurred())
			gomega.Expect(state).To(gomega.Equal(StateGenerating))
			gomega.Expect(offset).To(gomega.Equal(info.Size()))
		})

		ginkgo.It("keeps generating while the file does not grow and flips to idle on turn_duration", func() {
			appendEntries(path, userEntry("long essay"))

			offset, state, err := scanTranscriptTurnMarker(ctx, path, 0, "")
			gomega.Expect(err).NotTo(gomega.HaveOccurred())
			gomega.Expect(state).To(gomega.Equal(StateGenerating))

			// No growth: the turn's assistant entries flush only at turn end.
			offset, state, err = scanTranscriptTurnMarker(ctx, path, offset, state)
			gomega.Expect(err).NotTo(gomega.HaveOccurred())
			gomega.Expect(state).To(gomega.Equal(StateGenerating))

			appendEntries(path, ptyAssistantEntry("done"), turnEndEntry)
			_, state, err = scanTranscriptTurnMarker(ctx, path, offset, state)
			gomega.Expect(err).NotTo(gomega.HaveOccurred())
			gomega.Expect(state).To(gomega.Equal(StateIdle))

			// The next turn's prompt flips it back.
			appendEntries(path, userEntry("next prompt"))
			_, state, err = scanTranscriptTurnMarker(ctx, path, offset, state)
			gomega.Expect(err).NotTo(gomega.HaveOccurred())
			gomega.Expect(state).To(gomega.Equal(StateGenerating))
		})

		ginkgo.It("leaves a partial trailing line unread until its newline is written", func() {
			entry := userEntry("prompt")
			gomega.Expect(os.WriteFile(path, []byte(entry), 0o600)).To(gomega.Succeed())

			offset, state, err := scanTranscriptTurnMarker(ctx, path, 0, "")
			gomega.Expect(err).NotTo(gomega.HaveOccurred())
			gomega.Expect(state).To(gomega.Equal(State("")))
			gomega.Expect(offset).To(gomega.Equal(int64(0)))

			gomega.Expect(os.WriteFile(path, []byte(entry+"\n"), 0o600)).To(gomega.Succeed())
			_, state, err = scanTranscriptTurnMarker(ctx, path, offset, state)
			gomega.Expect(err).NotTo(gomega.HaveOccurred())
			gomega.Expect(state).To(gomega.Equal(StateGenerating))
		})

		ginkgo.It("re-reads the whole file when it shrank below the offset", func() {
			appendEntries(path, userEntry("first"))
			offset, state, err := scanTranscriptTurnMarker(ctx, path, 0, "")
			gomega.Expect(err).NotTo(gomega.HaveOccurred())
			gomega.Expect(state).To(gomega.Equal(StateGenerating))

			gomega.Expect(os.WriteFile(path, []byte(turnEndEntry+"\n"), 0o600)).To(gomega.Succeed())
			_, state, err = scanTranscriptTurnMarker(ctx, path, offset, state)
			gomega.Expect(err).NotTo(gomega.HaveOccurred())
			gomega.Expect(state).To(gomega.Equal(StateIdle))
		})

		ginkgo.It("reports no state for a transcript without a turn marker", func() {
			appendEntries(path, `{"type":"summary","summary":"x"}`, `{"type":"attachment"}`)
			_, state, err := scanTranscriptTurnMarker(ctx, path, 0, "")
			gomega.Expect(err).NotTo(gomega.HaveOccurred())
			gomega.Expect(state).To(gomega.Equal(State("")))
		})
	})

	ginkgo.Describe("ptyTranscriptState.poll", func() {
		var (
			projects string
			cwd      string
		)

		ginkgo.BeforeEach(func() {
			projects = ginkgo.GinkgoT().TempDir()
			ginkgo.GinkgoT().Setenv("CLAUDE_PROJECTS_DIR", projects)
			cwd = "/tmp/pty-spike"
		})

		ginkgo.It("locates the transcript by cwd and reports a change only when the state moves", func() {
			transcript := ptyTranscriptPath(projects, cwd, tabSessionID)
			appendEntries(transcript, userEntry("hello"))
			w := &ptyTranscriptState{sessionID: tabSessionID, cwd: cwd}

			state, changed := w.poll(ctx)
			gomega.Expect(changed).To(gomega.BeTrue())
			gomega.Expect(state).To(gomega.Equal(StateGenerating))

			state, changed = w.poll(ctx)
			gomega.Expect(changed).To(gomega.BeFalse())
			gomega.Expect(state).To(gomega.Equal(StateGenerating))

			appendEntries(transcript, turnEndEntry)
			state, changed = w.poll(ctx)
			gomega.Expect(changed).To(gomega.BeTrue())
			gomega.Expect(state).To(gomega.Equal(StateIdle))
		})

		ginkgo.It("keeps the previous state while the transcript does not exist yet", func() {
			w := &ptyTranscriptState{sessionID: tabSessionID, cwd: cwd}
			state, changed := w.poll(ctx)
			gomega.Expect(changed).To(gomega.BeFalse())
			gomega.Expect(state).To(gomega.Equal(State("")))
		})

		ginkgo.It("finds the transcript under the resolved cwd slug (the /tmp symlink)", func() {
			real := ginkgo.GinkgoT().TempDir()
			link := filepath.Join(ginkgo.GinkgoT().TempDir(), "link")
			gomega.Expect(os.Symlink(real, link)).To(gomega.Succeed())
			transcript := ptyTranscriptPath(projects, real, tabSessionID)
			appendEntries(transcript, userEntry("hello"))
			w := &ptyTranscriptState{sessionID: tabSessionID, cwd: link}

			state, changed := w.poll(ctx)
			gomega.Expect(changed).To(gomega.BeTrue())
			gomega.Expect(state).To(gomega.Equal(StateGenerating))
		})

		ginkgo.It("finds the transcript at the cwd the session registry records", func() {
			registryDir := ginkgo.GinkgoT().TempDir()
			otherCwd := "/elsewhere/vault"
			transcript := ptyTranscriptPath(projects, otherCwd, tabSessionID)
			appendEntries(transcript, userEntry("hello"))
			gomega.Expect(os.WriteFile(
				filepath.Join(registryDir, "4242.json"),
				[]byte(`{"pid":4242,"sessionId":"`+tabSessionID+`","cwd":"`+otherCwd+`","status":"idle"}`),
				0o600,
			)).To(gomega.Succeed())
			w := &ptyTranscriptState{
				sessionID: tabSessionID,
				cwd:       "/nonexistent/cwd",
				registry:  NewSessionRegistry(registryDir),
			}

			state, changed := w.poll(ctx)
			gomega.Expect(changed).To(gomega.BeTrue())
			gomega.Expect(state).To(gomega.Equal(StateGenerating))
		})
	})

	ginkgo.Describe("applyTranscriptState", func() {
		ginkgo.It("folds generating and idle into the session row", func() {
			c := &child{id: tabSessionID, session: Session{ID: tabSessionID, State: StateIdle}}
			c.applyTranscriptState(StateGenerating)
			gomega.Expect(c.snapshot().State).To(gomega.Equal(StateGenerating))
			c.applyTranscriptState(StateIdle)
			gomega.Expect(c.snapshot().State).To(gomega.Equal(StateIdle))
		})

		ginkgo.It("never resurrects an exited child and ignores non-derived states", func() {
			c := &child{id: tabSessionID, session: Session{ID: tabSessionID, State: StateExited}}
			c.applyTranscriptState(StateGenerating)
			gomega.Expect(c.snapshot().State).To(gomega.Equal(StateExited))

			live := &child{id: tabSessionID, session: Session{ID: tabSessionID, State: StateIdle}}
			live.applyTranscriptState(StateStarting)
			gomega.Expect(live.snapshot().State).To(gomega.Equal(StateIdle))
		})
	})

	ginkgo.Describe("watchPTYState", func() {
		ginkgo.It("derives the session row state from the transcript", func() {
			previousInterval := ptyStatePollInterval
			ptyStatePollInterval = 20 * time.Millisecond
			ginkgo.DeferCleanup(func() { ptyStatePollInterval = previousInterval })

			projects := ginkgo.GinkgoT().TempDir()
			ginkgo.GinkgoT().Setenv("CLAUDE_PROJECTS_DIR", projects)
			cwd := "/tmp/pty-spike"
			transcript := ptyTranscriptPath(projects, cwd, tabSessionID)

			watchCtx, cancel := context.WithCancel(context.Background())
			defer cancel()
			s, ok := NewSupervisor(
				"claude",
				libtime.NewCurrentDateTime(),
				"http://localhost:0",
				NewSessionStore(ginkgo.GinkgoT().TempDir()),
			).(*supervisor)
			gomega.Expect(ok).To(gomega.BeTrue())
			c := &child{
				id:          tabSessionID,
				owner:       s,
				now:         s.now,
				subscribers: map[int]chan Event{},
				ctx:         watchCtx,
				session: Session{
					ID:    tabSessionID,
					State: StateIdle,
					Mode:  SpawnModeInteractive,
				},
			}
			s.sessions[tabSessionID] = c
			go s.watchPTYState(tabSessionID, cwd)

			appendEntries(transcript, userEntry("long essay"))
			gomega.Eventually(func() State {
				got, err := s.Get(context.Background(), tabSessionID)
				if err != nil {
					return ""
				}
				return got.State
			}, 5*time.Second, 20*time.Millisecond).Should(gomega.Equal(StateGenerating))

			appendEntries(transcript, turnEndEntry)
			gomega.Eventually(func() State {
				got, err := s.Get(context.Background(), tabSessionID)
				if err != nil {
					return ""
				}
				return got.State
			}, 5*time.Second, 20*time.Millisecond).Should(gomega.Equal(StateIdle))
		})
	})
})
