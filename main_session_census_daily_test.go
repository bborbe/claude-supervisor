// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package main

import (
	"bytes"
	"context"
	stderrors "errors"
	"os"
	"path/filepath"
	"strings"
	"time"

	libtime "github.com/bborbe/time"
	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"

	"github.com/bborbe/claude-supervisor/pkg/sessioncensus"
)

// fixedDailyNow is the instant every daily-wiring spec plans against.
var fixedDailyNow = time.Date(2026, 12, 10, 23, 56, 0, 0, time.UTC)

// dailyFixedGetter returns the fixed instant as a libtime getter.
func dailyFixedGetter() libtime.CurrentDateTimeGetter {
	return libtime.CurrentDateTimeGetterFunc(func() libtime.DateTime {
		return libtime.DateTime(fixedDailyNow)
	})
}

// dailyTestSnapshot answers one live session with an empty anchor map.
type dailyTestSnapshot struct{}

func (dailyTestSnapshot) Snapshot(_ context.Context) (sessioncensus.Snapshot, error) {
	return sessioncensus.Snapshot{
		Sessions: []sessioncensus.Input{{SessionID: "s1"}},
		Subjects: map[string]bool{},
		Statuses: map[string]int{"idle": 1},
		Anchors:  map[string]*sessioncensus.Anchor{},
		Now:      fixedDailyNow,
	}, nil
}

// dailyTestActivity answers one idle, non-test session.
type dailyTestActivity struct{}

func (dailyTestActivity) Read(_ context.Context) (sessioncensus.Activity, error) {
	return sessioncensus.Activity{
		WindowMin:                 15,
		IdleTotal:                 1,
		IdleExcludingTestSessions: 1,
		Sessions: []sessioncensus.ActivitySession{
			{SessionID: "s1", Name: "worker one", Bucket: "idle"},
		},
	}, nil
}

// dailyTestCloser answers an open closer, or an error.
type dailyTestCloser struct {
	err error
}

func (c dailyTestCloser) Verdict(_ context.Context, _ string) (int, string, error) {
	if c.err != nil {
		return sessioncensus.CloserUnreadable, "", c.err
	}
	return sessioncensus.CloserOpen, "closer: OPEN", nil
}

// dailyRecordingWriter is a test writer that delegates to a real DailyWriter on
// a temp page and records every inserted entry. It reaches no production
// collaborator.
type dailyRecordingWriter struct {
	inner   sessioncensus.DailyWriter
	inserts []string
}

func (w *dailyRecordingWriter) HasEntry(ctx context.Context, day string) (bool, error) {
	return w.inner.HasEntry(ctx, day)
}

func (w *dailyRecordingWriter) Insert(
	ctx context.Context, day string, entry string,
) (sessioncensus.DailyVerdict, error) {
	verdict, err := w.inner.Insert(ctx, day, entry)
	if err == nil {
		w.inserts = append(w.inserts, entry)
	}
	return verdict, err
}

// dailyTestFlags builds the flags the constructor reads.
func dailyTestFlags(goal string) sessionCensusDailyFlags {
	at := sessioncensus.DefaultDailyAt
	once := false
	return sessionCensusDailyFlags{at: &at, once: &once, goal: &goal}
}

// writeDailyPage writes a goal page and returns its path.
func writeDailyPage(body string) string {
	path := filepath.Join(ginkgo.GinkgoT().TempDir(), "goal.md")
	gomega.Expect(os.WriteFile(path, []byte(body), 0o644)).To(gomega.Succeed())
	return path
}

// countDailyHeadings counts day-end headings for the fixed date.
func countDailyHeadings(text string) int {
	count := 0
	for _, line := range strings.SplitAfter(text, "\n") {
		if strings.HasPrefix(line, "## 2026-12-10 ") &&
			strings.Contains(line, sessioncensus.DailyEntryMarker) {
			count++
		}
	}
	return count
}

var _ = ginkgo.Describe("daily-wiring: the day-end tick is started and writes once", func() {
	ginkgo.It("writes one entry when started after the configured time", func() {
		path := writeDailyPage("# Results\n\n## 2026-12-09 23:55 — day-end idle census (older)\n")
		writer := &dailyRecordingWriter{
			inner: sessioncensus.DailyWriter{Path: path, TempDir: ginkgo.GinkgoT().TempDir()},
		}
		tick := newSessionCensusDailyTickWith(
			dailyTestFlags(path), dailyFixedGetter(), sessionCensusDailyDeps{
				Source:   dailyTestSnapshot{},
				Activity: dailyTestActivity{},
				Closer:   dailyTestCloser{},
				Writer:   writer,
			},
		)

		ctx, cancel := context.WithCancel(context.Background())
		done := make(chan error, 1)
		go func() { done <- tick.Run(ctx) }()
		time.Sleep(150 * time.Millisecond)
		cancel()

		gomega.Expect(stderrors.Is(<-done, context.Canceled)).To(gomega.BeTrue())
		data, err := os.ReadFile(path)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(countDailyHeadings(string(data))).To(gomega.Equal(1))
	})

	ginkgo.It("writes nothing when the entry is already present", func() {
		const seeded = "# Results\n\n## 2026-12-10 23:55 — day-end idle census (seeded)\n"
		path := writeDailyPage(seeded)
		writer := &dailyRecordingWriter{
			inner: sessioncensus.DailyWriter{Path: path, TempDir: ginkgo.GinkgoT().TempDir()},
		}
		tick := newSessionCensusDailyTickWith(
			dailyTestFlags(path), dailyFixedGetter(), sessionCensusDailyDeps{
				Source:   dailyTestSnapshot{},
				Activity: dailyTestActivity{},
				Closer:   dailyTestCloser{},
				Writer:   writer,
			},
		)

		ctx, cancel := context.WithCancel(context.Background())
		done := make(chan error, 1)
		go func() { done <- tick.Run(ctx) }()
		time.Sleep(150 * time.Millisecond)
		cancel()

		gomega.Expect(stderrors.Is(<-done, context.Canceled)).To(gomega.BeTrue())
		data, err := os.ReadFile(path)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(string(data)).To(gomega.Equal(seeded))
	})

	ginkgo.It("exits zero and reports skip for a date that already carries an entry", func() {
		const seeded = "# Results\n\n## 2026-12-10 23:55 — day-end idle census (seeded)\n"
		path := writeDailyPage(seeded)
		writer := &dailyRecordingWriter{
			inner: sessioncensus.DailyWriter{Path: path, TempDir: ginkgo.GinkgoT().TempDir()},
		}
		tick := newSessionCensusDailyTickWith(
			dailyTestFlags(path), dailyFixedGetter(), sessionCensusDailyDeps{
				Source:   dailyTestSnapshot{},
				Activity: dailyTestActivity{},
				Closer:   dailyTestCloser{},
				Writer:   writer,
			},
		)

		var out bytes.Buffer
		code := runSessionCensusDailyOnce(context.Background(), tick, &out)
		gomega.Expect(code).To(gomega.Equal(0))
		gomega.Expect(out.String()).To(gomega.ContainSubstring("skip"))
	})

	ginkgo.It("exits zero and reports the verdict when it writes", func() {
		path := writeDailyPage("# Results\n\n## 2026-12-09 23:55 — day-end idle census (older)\n")
		writer := &dailyRecordingWriter{
			inner: sessioncensus.DailyWriter{Path: path, TempDir: ginkgo.GinkgoT().TempDir()},
		}
		tick := newSessionCensusDailyTickWith(
			dailyTestFlags(path), dailyFixedGetter(), sessionCensusDailyDeps{
				Source:   dailyTestSnapshot{},
				Activity: dailyTestActivity{},
				Closer:   dailyTestCloser{},
				Writer:   writer,
			},
		)

		var out bytes.Buffer
		code := runSessionCensusDailyOnce(context.Background(), tick, &out)
		gomega.Expect(code).To(gomega.Equal(0))
		gomega.Expect(out.String()).To(gomega.ContainSubstring(string(sessioncensus.DailyWritten)))
		data, err := os.ReadFile(path)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(countDailyHeadings(string(data))).To(gomega.Equal(1))
	})

	ginkgo.It("exits one and names the reason when the run fails", func() {
		path := writeDailyPage("# Results\n")
		writer := &dailyRecordingWriter{
			inner: sessioncensus.DailyWriter{Path: path, TempDir: ginkgo.GinkgoT().TempDir()},
		}
		tick := newSessionCensusDailyTickWith(
			dailyTestFlags(path), dailyFixedGetter(), sessionCensusDailyDeps{
				Source:   dailyTestSnapshot{},
				Activity: dailyTestActivity{},
				Closer:   dailyTestCloser{err: stderrors.New("closer boom")},
				Writer:   writer,
			},
		)

		var out bytes.Buffer
		code := runSessionCensusDailyOnce(context.Background(), tick, &out)
		gomega.Expect(code).To(gomega.Equal(1))
		gomega.Expect(out.String()).To(gomega.ContainSubstring("FAIL"))
	})

	ginkgo.It("builds a tick with every collaborator non-nil", func() {
		tick := newSessionCensusDailyTick(
			dailyTestFlags(filepath.Join(ginkgo.GinkgoT().TempDir(), "goal.md")),
			dailyFixedGetter(),
		)
		gomega.Expect(tick.Source).NotTo(gomega.BeNil())
		gomega.Expect(tick.Activity).NotTo(gomega.BeNil())
		gomega.Expect(tick.Closer).NotTo(gomega.BeNil())
		gomega.Expect(tick.Writer).NotTo(gomega.BeNil())
	})
})
