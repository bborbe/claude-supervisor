// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"time"

	libtime "github.com/bborbe/time"
	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"

	"github.com/bborbe/claude-supervisor/pkg/sweepgate"
)

const parkedGateSessionID = "123e4567-e89b-12d3-a456-426614174000"

// writeSessionCloser writes one real events.jsonl whose last assistant record
// carries text.
func writeSessionCloser(sessionsDir, sessionID, text string) {
	ginkgo.GinkgoT().Helper()
	dir := filepath.Join(sessionsDir, sessionID)
	gomega.Expect(os.MkdirAll(dir, 0o700)).To(gomega.Succeed())
	record := fmt.Sprintf(
		`{"type":"assistant","message":{"content":[{"type":"text","text":%q}]}}`,
		text,
	)
	gomega.Expect(
		os.WriteFile(filepath.Join(dir, sessionEventsName), []byte(record+"\n"), 0o600),
	).To(gomega.Succeed())
}

// openedCount reads the spec's "opened" column from a held answer.
func openedCount(held bool) int {
	if held {
		return 0
	}
	return 1
}

var _ = ginkgo.Describe("parked gate", func() {
	ginkgo.It("expires an unprobeable park after one hour", func() {
		ctx := context.Background()
		t0 := time.Date(2026, 11, 18, 12, 0, 0, 0, time.UTC)
		sessionsDir := ginkgo.GinkgoT().TempDir()
		parkedDir := ginkgo.GinkgoT().TempDir()
		writeSessionCloser(
			sessionsDir,
			parkedGateSessionID,
			"⏰ Ends: task ABC-123 flips to a terminal status on disk",
		)
		row := FlaggedRow{
			Kind:      "task",
			Vault:     "private-personal",
			Name:      "ABC-123",
			SessionID: parkedGateSessionID,
		}

		clock := libtime.NewCurrentDateTime()
		clock.SetNow(libtime.DateTime(t0))
		gate := NewParkedGate(sessionsDir, parkedDir, nil, nil, clock)

		_, held := gate.Hold(ctx, row)
		fmt.Printf("age=0m opened=%d\n", openedCount(held))
		gomega.Expect(held).To(gomega.BeTrue())

		clock.SetNow(libtime.DateTime(t0.Add(59 * time.Minute)))
		_, held = gate.Hold(ctx, row)
		fmt.Printf("age=59m opened=%d\n", openedCount(held))
		gomega.Expect(openedCount(held)).To(gomega.Equal(0))

		clock.SetNow(libtime.DateTime(t0.Add(61 * time.Minute)))
		_, held = gate.Hold(ctx, row)
		fmt.Printf("age=61m opened=%d\n", openedCount(held))
		gomega.Expect(held).To(gomega.BeFalse())
	})

	ginkgo.It("routes the closer read through the injected closer", func() {
		ctx := context.Background()
		t0 := time.Date(2026, 11, 18, 12, 0, 0, 0, time.UTC)
		sessionsDir := ginkgo.GinkgoT().TempDir()
		parkedDir := ginkgo.GinkgoT().TempDir()
		writeSessionCloser(
			sessionsDir,
			parkedGateSessionID,
			"⏰ Ends: task ABC-123 flips to a terminal status on disk",
		)
		row := FlaggedRow{
			Kind:      "task",
			Vault:     "private-personal",
			Name:      "ABC-123",
			SessionID: parkedGateSessionID,
		}
		clock := libtime.NewCurrentDateTime()
		clock.SetNow(libtime.DateTime(t0))
		gate := NewParkedGate(sessionsDir, parkedDir, nil, nil, clock)
		setter, ok := gate.(parkedCloserSetter)
		gomega.Expect(ok).To(gomega.BeTrue())
		calls := 0
		setter.SetCloser(func(path string) string {
			calls++
			return LastCloser(path)
		})

		_, held := gate.Hold(ctx, row)
		gomega.Expect(held).To(gomega.BeTrue())
		gomega.Expect(calls).To(gomega.Equal(1))
	})

	ginkgo.It("keeps a baseline inside its directory", func() {
		ctx := context.Background()
		parkedDir := ginkgo.GinkgoT().TempDir()
		row := FlaggedRow{Vault: "private-personal", Kind: "task", Name: "../../escape"}
		store := NewParkedStore(parkedDir)
		gomega.Expect(store.Save(ctx, row.Key(), ParkedBaseline{
			Class:       ParkedOnCard,
			Fingerprint: "open",
			FirstSeen:   time.Date(2026, 11, 18, 12, 0, 0, 0, time.UTC),
			SessionID:   parkedGateSessionID,
			CloserHash:  "hash",
		})).To(gomega.Succeed())

		entries, err := os.ReadDir(parkedDir)
		gomega.Expect(err).To(gomega.BeNil())

		outside := 0
		if _, statErr := os.Stat(filepath.Join(parkedDir, row.Key()+".json")); statErr == nil {
			outside++
		}
		name := ""
		if len(entries) == 1 {
			name = entries[0].Name()
		}
		fmt.Printf("entries=%d name=%s outside=%d\n", len(entries), name, outside)
		gomega.Expect(entries).To(gomega.HaveLen(1))
		gomega.Expect(name).To(gomega.MatchRegexp(`^[0-9a-f]{64}\.json$`))
		gomega.Expect(outside).To(gomega.Equal(0))
	})

	ginkgo.It("treats a corrupt baseline as missing and holds once", func() {
		ctx := context.Background()
		t0 := time.Date(2026, 11, 18, 12, 0, 0, 0, time.UTC)
		sessionsDir := ginkgo.GinkgoT().TempDir()
		parkedDir := ginkgo.GinkgoT().TempDir()
		writeSessionCloser(
			sessionsDir,
			parkedGateSessionID,
			"⏰ Ends: task ABC-123 flips to a terminal status on disk",
		)
		row := FlaggedRow{
			Kind:      "task",
			Vault:     "private-personal",
			Name:      "ABC-123",
			SessionID: parkedGateSessionID,
		}
		gomega.Expect(
			os.WriteFile(parkedBaselinePath(parkedDir, row.Key()), []byte("{not json"), 0o600),
		).To(gomega.Succeed())

		clock := libtime.NewCurrentDateTime()
		clock.SetNow(libtime.DateTime(t0))
		gate := NewParkedGate(sessionsDir, parkedDir, nil, nil, clock)

		reason, held := gate.Hold(ctx, row)
		fmt.Printf("corrupt held=%t reason=%s\n", held, reason)
		gomega.Expect(held).To(gomega.BeTrue())
		gomega.Expect(reason).To(gomega.Equal(string(ParkedUntil)))
		gomega.Expect(NewParkedStore(parkedDir).Load(ctx, row.Key())).NotTo(gomega.BeNil())
	})

	// appendSessionEvent grows the session's event stream, which is the movement
	// signal a no-declaration hold watches.
	appendSessionEvent := func(sessionsDir, sessionID, text string) {
		ginkgo.GinkgoT().Helper()
		record := fmt.Sprintf(
			`{"type":"assistant","message":{"content":[{"type":"text","text":%q}]}}`,
			text,
		)
		file, err := os.OpenFile(
			filepath.Join(sessionsDir, sessionID, sessionEventsName),
			os.O_APPEND|os.O_WRONLY|os.O_CREATE,
			0o600,
		)
		gomega.Expect(err).To(gomega.BeNil())
		_, err = file.WriteString(record + "\n")
		gomega.Expect(err).To(gomega.BeNil())
		gomega.Expect(file.Close()).To(gomega.Succeed())
	}

	ginkgo.Describe("a closer that declares no Ends line", func() {
		var (
			ctx         context.Context
			t0          time.Time
			sessionsDir string
			parkedDir   string
			clock       libtime.CurrentDateTime
			row         FlaggedRow
			gate        ParkedHold
		)

		ginkgo.BeforeEach(func() {
			ctx = context.Background()
			t0 = time.Date(2026, 12, 13, 8, 0, 0, 0, time.UTC)
			sessionsDir = ginkgo.GinkgoT().TempDir()
			parkedDir = ginkgo.GinkgoT().TempDir()
			writeSessionCloser(
				sessionsDir,
				parkedGateSessionID,
				"nothing to wait for, all done",
			)
			row = FlaggedRow{
				Kind:         "task",
				Vault:        "private-personal",
				Name:         "ABC-123",
				SessionID:    parkedGateSessionID,
				ProgressHash: "progress-1",
			}
			clock = libtime.NewCurrentDateTime()
			clock.SetNow(libtime.DateTime(t0))
			gate = NewParkedGate(sessionsDir, parkedDir, nil, nil, clock)
		})

		ginkgo.It("holds the first sighting under its own token", func() {
			reason, held := gate.Hold(ctx, row)
			fmt.Printf("first-sighting held=%t reason=%s\n", held, reason)
			gomega.Expect(held).To(gomega.BeTrue())
			gomega.Expect(reason).To(gomega.Equal(string(ParkedNoDeclaration)))
			gomega.Expect(reason).NotTo(gomega.HavePrefix("parked-on-"))
		})

		ginkgo.It("keeps holding while the transcript is unchanged", func() {
			_, held := gate.Hold(ctx, row)
			gomega.Expect(held).To(gomega.BeTrue())

			clock.SetNow(libtime.DateTime(t0.Add(59 * time.Minute)))
			_, held = gate.Hold(ctx, row)
			fmt.Printf("unchanged-59m held=%t\n", held)
			gomega.Expect(held).To(gomega.BeTrue())
		})

		ginkgo.It("releases when the transcript grew", func() {
			_, held := gate.Hold(ctx, row)
			gomega.Expect(held).To(gomega.BeTrue())

			appendSessionEvent(sessionsDir, parkedGateSessionID, "a new turn wrote something")
			reason, held := gate.Hold(ctx, row)
			fmt.Printf("transcript-grew held=%t reason=%q\n", held, reason)
			gomega.Expect(held).To(gomega.BeFalse())
			gomega.Expect(reason).To(gomega.Equal(""))
		})

		ginkgo.It("releases when the task page moved", func() {
			_, held := gate.Hold(ctx, row)
			gomega.Expect(held).To(gomega.BeTrue())

			moved := row
			moved.ProgressHash = "progress-2"
			_, held = gate.Hold(ctx, moved)
			fmt.Printf("progress-moved held=%t\n", held)
			gomega.Expect(held).To(gomega.BeFalse())
		})

		ginkgo.It("releases when a log-only append moves the task's progress hash", func() {
			// A log-backed task's ProgressHash is the log's dated-entry hash (the
			// flagged rows source reads it), so a log-only append moves it and
			// releases the hold while the page itself is unchanged.
			const logOne = "---\npage_type: log\n---\n\n- 2026-12-29 — log entry one\n"
			first := row
			first.ProgressHash = sweepgate.LogProgressHash(logOne)
			_, held := gate.Hold(ctx, first)
			gomega.Expect(held).To(gomega.BeTrue())

			second := first
			second.ProgressHash = sweepgate.LogProgressHash(
				logOne + "- 2026-12-29 — log entry two\n",
			)
			gomega.Expect(second.ProgressHash).NotTo(gomega.Equal(first.ProgressHash))
			_, held = gate.Hold(ctx, second)
			fmt.Printf("log-moved held=%t\n", held)
			gomega.Expect(held).To(gomega.BeFalse())
		})

		ginkgo.It("releases after one hour unchanged", func() {
			_, held := gate.Hold(ctx, row)
			gomega.Expect(held).To(gomega.BeTrue())

			clock.SetNow(libtime.DateTime(t0.Add(61 * time.Minute)))
			_, held = gate.Hold(ctx, row)
			fmt.Printf("expired held=%t\n", held)
			gomega.Expect(held).To(gomega.BeFalse())
		})

		ginkgo.It("re-arms from the post-open transcript after a successful open", func() {
			_, held := gate.Hold(ctx, row)
			gomega.Expect(held).To(gomega.BeTrue())

			appendSessionEvent(sessionsDir, parkedGateSessionID, "a new turn wrote something")
			_, held = gate.Hold(ctx, row)
			gomega.Expect(held).To(gomega.BeFalse())

			// The reopen itself appends the resumed session's closer. That growth
			// must not read as movement on the next tick, or the loop returns.
			appendSessionEvent(sessionsDir, parkedGateSessionID, "no change, still waiting")
			gate.Opened(ctx, row)
			gomega.Expect(NewParkedStore(parkedDir).Load(ctx, row.Key())).To(gomega.BeNil())

			reason, held := gate.Hold(ctx, row)
			fmt.Printf("re-armed held=%t reason=%s\n", held, reason)
			gomega.Expect(held).To(gomega.BeTrue())
			gomega.Expect(reason).To(gomega.Equal(string(ParkedNoDeclaration)))
		})

		ginkgo.It("reports the same verdict on the read path", func() {
			// The baseline is the tick's to record; Evaluate must read it without
			// writing, so seed it through Hold first.
			_, held := gate.Hold(ctx, row)
			gomega.Expect(held).To(gomega.BeTrue())

			reason, held := gate.Evaluate(ctx, row)
			fmt.Printf("evaluate-first held=%t reason=%s\n", held, reason)
			gomega.Expect(held).To(gomega.BeTrue())
			gomega.Expect(reason).To(gomega.Equal(string(ParkedNoDeclaration)))

			appendSessionEvent(sessionsDir, parkedGateSessionID, "a new turn wrote something")
			_, held = gate.Evaluate(ctx, row)
			gomega.Expect(held).To(gomega.BeFalse())
		})

		ginkgo.It("yields to the progress-stall gate for an execution row with an open box", func() {
			execution := row
			execution.Phase = "execution"
			execution.Met = "1/3"
			reason, held := gate.Hold(ctx, execution)
			fmt.Printf("stall-owned held=%t reason=%q\n", held, reason)
			gomega.Expect(held).To(gomega.BeFalse())
			gomega.Expect(reason).To(gomega.Equal(""))
		})
	})

	ginkgo.It("starts a new baseline when the closer text changed", func() {
		ctx := context.Background()
		t0 := time.Date(2026, 11, 18, 12, 0, 0, 0, time.UTC)
		sessionsDir := ginkgo.GinkgoT().TempDir()
		parkedDir := ginkgo.GinkgoT().TempDir()
		first := "⏰ Ends: task ABC-123 flips to a terminal status on disk"
		second := "⏰ Ends: task ABC-124 flips to a terminal status on disk"
		writeSessionCloser(sessionsDir, parkedGateSessionID, first)
		row := FlaggedRow{
			Kind:      "task",
			Vault:     "private-personal",
			Name:      "ABC-123",
			SessionID: parkedGateSessionID,
		}

		clock := libtime.NewCurrentDateTime()
		clock.SetNow(libtime.DateTime(t0))
		gate := NewParkedGate(sessionsDir, parkedDir, nil, nil, clock)
		store := NewParkedStore(parkedDir)

		_, held := gate.Hold(ctx, row)
		gomega.Expect(held).To(gomega.BeTrue())
		gomega.Expect(store.Load(ctx, row.Key())).NotTo(gomega.BeNil())
		gomega.Expect(store.Load(ctx, row.Key()).CloserHash).To(gomega.Equal(sha256hex(first)))

		writeSessionCloser(sessionsDir, parkedGateSessionID, second)
		_, held = gate.Hold(ctx, row)
		changed := store.Load(ctx, row.Key())
		fmt.Printf(
			"changed held=%t old_hash=%t new_hash=%t\n",
			held,
			changed != nil && changed.CloserHash == sha256hex(first),
			changed != nil && changed.CloserHash == sha256hex(second),
		)
		gomega.Expect(held).To(gomega.BeTrue())
		gomega.Expect(changed).NotTo(gomega.BeNil())
		gomega.Expect(changed.CloserHash).To(gomega.Equal(sha256hex(second)))
	})
})
