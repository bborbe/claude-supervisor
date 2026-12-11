// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package sessioncensus

import (
	"context"
	stderrors "errors"
	"fmt"
	"strings"
	"time"

	libtime "github.com/bborbe/time"
	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

// dailyClock is a mutable clock the schedule specs move by hand.
type dailyClock struct {
	now time.Time
}

// getter returns a libtime getter reading the clock's current instant.
func (c *dailyClock) getter() libtime.CurrentDateTimeGetter {
	return libtime.CurrentDateTimeGetterFunc(func() libtime.DateTime {
		return libtime.DateTime(c.now)
	})
}

// dailySleepFunc records every sleep and runs the spec's step for it.
type dailySleepFunc struct {
	clock *dailyClock
	calls []time.Duration
	step  func(call int, d time.Duration) error
}

func (s *dailySleepFunc) sleep(_ context.Context, d time.Duration) error {
	s.calls = append(s.calls, d)
	if s.step != nil {
		return s.step(len(s.calls), d)
	}
	s.clock.now = s.clock.now.Add(d)
	return nil
}

// dailyWriterFake answers HasEntry and records every Insert.
type dailyWriterFake struct {
	has       bool
	hasErr    error
	verdict   DailyVerdict
	insertErr error
	inserts   []string
}

func (w *dailyWriterFake) HasEntry(_ context.Context, _ string) (bool, error) {
	return w.has, w.hasErr
}

func (w *dailyWriterFake) Insert(_ context.Context, _ string, entry string) (DailyVerdict, error) {
	if w.insertErr != nil {
		return "", w.insertErr
	}
	w.inserts = append(w.inserts, entry)
	if w.verdict == "" {
		return DailyWritten, nil
	}
	return w.verdict, nil
}

// dailySnapshotFake answers one snapshot or an error.
type dailySnapshotFake struct {
	snap Snapshot
	err  error
}

func (f dailySnapshotFake) Snapshot(_ context.Context) (Snapshot, error) {
	return f.snap, f.err
}

// dailyActivityFake answers one activity payload or an error.
type dailyActivityFake struct {
	act Activity
	err error
}

func (f dailyActivityFake) Read(_ context.Context) (Activity, error) {
	return f.act, f.err
}

// dailyCloserFake answers one closer verdict or an error.
type dailyCloserFake struct {
	code int
	text string
	err  error
}

func (f dailyCloserFake) Verdict(_ context.Context, _ string) (int, string, error) {
	return f.code, f.text, f.err
}

// dailySpecTick builds a tick wired to the fakes and a recording logger.
func dailySpecTick(
	clock *dailyClock,
	writer *dailyWriterFake,
	sleep *dailySleepFunc,
	logs *[]string,
) *DailyTick {
	return &DailyTick{
		Source: dailySnapshotFake{snap: Snapshot{
			Sessions: []Input{{SessionID: "s1"}},
			Statuses: map[string]int{"idle": 1},
			Anchors:  map[string]*Anchor{},
		}},
		Activity: dailyActivityFake{act: Activity{
			IdleTotal:                 1,
			IdleExcludingTestSessions: 1,
			Sessions: []ActivitySession{
				{SessionID: "s1", Name: "worker one", Bucket: "idle"},
			},
		}},
		Closer: dailyCloserFake{code: CloserOpen},
		Writer: writer,
		At:     DefaultDailyAt,
		Now:    clock.getter(),
		Sleep:  sleep.sleep,
		Logf: func(format string, args ...any) {
			*logs = append(*logs, strings.TrimSpace(fmt.Sprintf(format, args...)))
		},
	}
}

var _ = ginkgo.Describe("daily-schedule: the wall clock, the catch-up and the one-shot", func() {
	var clock *dailyClock
	var sleep *dailySleepFunc
	var logs []string

	ginkgo.BeforeEach(func() {
		clock = &dailyClock{now: time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)}
		sleep = &dailySleepFunc{clock: clock}
		logs = nil
	})

	ginkgo.It("waits until the configured time and fires once", func() {
		writer := &dailyWriterFake{}
		sentinel := stderrors.New("stop")
		sleep.step = func(call int, d time.Duration) error {
			if call == 2 {
				return sentinel
			}
			clock.now = clock.now.Add(d)
			return nil
		}
		tick := dailySpecTick(clock, writer, sleep, &logs)

		err := tick.Run(context.Background())
		gomega.Expect(stderrors.Is(err, sentinel)).To(gomega.BeTrue())
		gomega.Expect(sleep.calls).To(gomega.HaveLen(2))
		gomega.Expect(sleep.calls[0]).To(gomega.Equal(11*time.Hour + 55*time.Minute))
		gomega.Expect(sleep.calls[1]).To(gomega.Equal(24 * time.Hour))
		gomega.Expect(writer.inserts).To(gomega.HaveLen(1))
	})

	ginkgo.It("does not fire early when the daemon starts before the time", func() {
		clock.now = time.Date(2026, 12, 10, 23, 54, 0, 0, time.UTC)
		writer := &dailyWriterFake{}
		sentinel := stderrors.New("stop")
		sleep.step = func(int, time.Duration) error { return sentinel }
		tick := dailySpecTick(clock, writer, sleep, &logs)

		err := tick.Run(context.Background())
		gomega.Expect(stderrors.Is(err, sentinel)).To(gomega.BeTrue())
		gomega.Expect(writer.inserts).To(gomega.BeEmpty())
		gomega.Expect(sleep.calls).To(gomega.HaveLen(1))
		gomega.Expect(sleep.calls[0]).To(gomega.Equal(time.Minute))
	})

	ginkgo.It("catches up when the daemon starts after the time with no entry", func() {
		clock.now = time.Date(2026, 12, 10, 23, 56, 0, 0, time.UTC)
		writer := &dailyWriterFake{}
		sentinel := stderrors.New("stop")
		sleep.step = func(int, time.Duration) error { return sentinel }
		tick := dailySpecTick(clock, writer, sleep, &logs)

		err := tick.Run(context.Background())
		gomega.Expect(stderrors.Is(err, sentinel)).To(gomega.BeTrue())
		gomega.Expect(writer.inserts).To(gomega.HaveLen(1))
		gomega.Expect(sleep.calls).To(gomega.HaveLen(1))
		gomega.Expect(sleep.calls[0]).To(gomega.Equal(23*time.Hour + 59*time.Minute))
	})

	ginkgo.It("does not catch up when the entry is already present", func() {
		clock.now = time.Date(2026, 12, 10, 23, 56, 0, 0, time.UTC)
		writer := &dailyWriterFake{has: true}
		sentinel := stderrors.New("stop")
		sleep.step = func(int, time.Duration) error { return sentinel }
		tick := dailySpecTick(clock, writer, sleep, &logs)

		err := tick.Run(context.Background())
		gomega.Expect(stderrors.Is(err, sentinel)).To(gomega.BeTrue())
		gomega.Expect(writer.inserts).To(gomega.BeEmpty())
		gomega.Expect(sleep.calls).To(gomega.HaveLen(1))
		gomega.Expect(sleep.calls[0]).To(gomega.Equal(23*time.Hour + 59*time.Minute))
	})

	ginkgo.It("does not write twice for one date", func() {
		clock.now = time.Date(2026, 12, 10, 23, 55, 0, 0, time.UTC)
		writer := &dailyWriterFake{}
		sentinel := stderrors.New("stop")
		sleep.step = func(call int, d time.Duration) error {
			if call == 1 {
				// The next pass sees the same date a minute later, and the
				// writer now reports the entry it just wrote.
				clock.now = time.Date(2026, 12, 10, 23, 56, 0, 0, time.UTC)
				writer.has = true
				return nil
			}
			return sentinel
		}
		tick := dailySpecTick(clock, writer, sleep, &logs)

		err := tick.Run(context.Background())
		gomega.Expect(stderrors.Is(err, sentinel)).To(gomega.BeTrue())
		gomega.Expect(writer.inserts).To(gomega.HaveLen(1))
	})

	ginkgo.It("reports a page read failure and waits for the next day", func() {
		clock.now = time.Date(2026, 12, 10, 23, 56, 0, 0, time.UTC)
		writer := &dailyWriterFake{hasErr: stderrors.New("read boom")}
		sentinel := stderrors.New("stop")
		sleep.step = func(int, time.Duration) error { return sentinel }
		tick := dailySpecTick(clock, writer, sleep, &logs)

		err := tick.Run(context.Background())
		gomega.Expect(stderrors.Is(err, sentinel)).To(gomega.BeTrue())
		gomega.Expect(writer.inserts).To(gomega.BeEmpty())
		gomega.Expect(logs).To(gomega.HaveLen(1))
		gomega.Expect(logs[0]).To(gomega.ContainSubstring("FAIL read boom"))
		gomega.Expect(sleep.calls[0]).To(gomega.Equal(23*time.Hour + 59*time.Minute))
	})

	ginkgo.It("rejects an unparseable time", func() {
		writer := &dailyWriterFake{}
		tick := dailySpecTick(clock, writer, sleep, &logs)
		tick.At = "25:99"

		err := tick.Run(context.Background())
		gomega.Expect(err).To(gomega.HaveOccurred())
		gomega.Expect(err.Error()).To(gomega.ContainSubstring("--session-census-daily-at"))
		gomega.Expect(writer.inserts).To(gomega.BeEmpty())
		gomega.Expect(sleep.calls).To(gomega.BeEmpty())
	})

	ginkgo.It("writes one entry through Once without waiting", func() {
		writer := &dailyWriterFake{}
		tick := dailySpecTick(clock, writer, sleep, &logs)

		verdict, err := tick.Once(context.Background())
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(verdict).To(gomega.Equal(DailyWritten))
		gomega.Expect(writer.inserts).To(gomega.HaveLen(1))
		gomega.Expect(sleep.calls).To(gomega.BeEmpty())
	})

	ginkgo.It("returns the writer's skip from Once", func() {
		writer := &dailyWriterFake{verdict: DailySkipped}
		tick := dailySpecTick(clock, writer, sleep, &logs)

		verdict, err := tick.Once(context.Background())
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(verdict).To(gomega.Equal(DailySkipped))
	})

	ginkgo.It("fails the run when the snapshot fails", func() {
		writer := &dailyWriterFake{}
		tick := dailySpecTick(clock, writer, sleep, &logs)
		tick.Source = dailySnapshotFake{err: stderrors.New("snapshot boom")}

		_, err := tick.Once(context.Background())
		gomega.Expect(err).To(gomega.HaveOccurred())
		gomega.Expect(writer.inserts).To(gomega.BeEmpty())
		gomega.Expect(logs).To(gomega.HaveLen(1))
		gomega.Expect(logs[0]).To(gomega.ContainSubstring("FAIL snapshot boom"))
	})

	ginkgo.It("fails the run when the closer cannot classify a session", func() {
		writer := &dailyWriterFake{}
		tick := dailySpecTick(clock, writer, sleep, &logs)
		tick.Closer = dailyCloserFake{err: stderrors.New("closer boom")}

		_, err := tick.Once(context.Background())
		gomega.Expect(err).To(gomega.HaveOccurred())
		gomega.Expect(writer.inserts).To(gomega.BeEmpty())
		gomega.Expect(logs).To(gomega.HaveLen(1))
		gomega.Expect(logs[0]).To(gomega.ContainSubstring("FAIL closer boom"))
	})

	ginkgo.It("fails the run when the writer rejects the insert", func() {
		writer := &dailyWriterFake{insertErr: stderrors.New("insert boom")}
		tick := dailySpecTick(clock, writer, sleep, &logs)

		_, err := tick.Once(context.Background())
		gomega.Expect(err).To(gomega.HaveOccurred())
		gomega.Expect(writer.inserts).To(gomega.BeEmpty())
		gomega.Expect(logs).To(gomega.HaveLen(1))
		gomega.Expect(logs[0]).To(gomega.ContainSubstring("FAIL insert boom"))
	})

	ginkgo.It("waits for the context in the default sleep", func() {
		tick := &DailyTick{}
		ctx, cancel := context.WithCancel(context.Background())
		cancel()

		err := tick.sleep(ctx, time.Hour)
		gomega.Expect(stderrors.Is(err, context.Canceled)).To(gomega.BeTrue())
	})

	ginkgo.It("fails the run when an instrument fails", func() {
		writer := &dailyWriterFake{}
		tick := dailySpecTick(clock, writer, sleep, &logs)
		tick.Activity = dailyActivityFake{err: stderrors.New("session-activity boom")}

		_, err := tick.Once(context.Background())
		gomega.Expect(err).To(gomega.HaveOccurred())
		gomega.Expect(writer.inserts).To(gomega.BeEmpty())
		gomega.Expect(logs).To(gomega.HaveLen(1))
		gomega.Expect(logs[0]).To(gomega.ContainSubstring("FAIL "))
	})
})
