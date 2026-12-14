// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package sessioncensus

import (
	"context"
	"fmt"
	"log"
	"time"

	"github.com/bborbe/errors"
	libtime "github.com/bborbe/time"
)

const (
	// DefaultDailyAt is the local wall-clock time the day-end entry is
	// written. It replaces the launchd job's StartCalendarInterval 23:55,
	// and it is a time of day, never an interval: one entry per day is the
	// contract, and an interval would make a missing entry indistinguishable
	// from a failing one.
	DefaultDailyAt = "23:55"
)

// DailySnapshotSource is the narrow half of Source the daily tick composes.
type DailySnapshotSource interface {
	Snapshot(ctx context.Context) (Snapshot, error)
}

// DailyActivitySource is the narrow half of ActivityReader the daily tick
// composes.
type DailyActivitySource interface {
	Read(ctx context.Context) (Activity, error)
}

// DailyCloserSource is the narrow half of CloserReader the daily tick composes.
type DailyCloserSource interface {
	Verdict(ctx context.Context, sessionID string) (int, string, error)
}

// DailyEntryWriter is the narrow half of DailyWriter the daily tick composes.
type DailyEntryWriter interface {
	HasEntry(ctx context.Context, day string) (bool, error)
	Insert(ctx context.Context, day string, entry string) (DailyVerdict, error)
}

// hourMinute is a parsed local wall-clock time of day. It is a value, not a
// duration: the flag names "23:55", never "23h55m after startup".
type hourMinute struct {
	hour   int
	minute int
}

// DailyTick writes one day-end entry per local date at a wall-clock time.
type DailyTick struct {
	Source   DailySnapshotSource
	Activity DailyActivitySource
	Closer   DailyCloserSource
	Writer   DailyEntryWriter
	// At is the local wall-clock time, "HH:MM". Empty uses DefaultDailyAt.
	At string
	// Carrier names the carrier in the entry; empty uses DailyCarrier.
	Carrier string
	// PID is recorded in the entry's schedule line.
	PID int
	Now libtime.CurrentDateTimeGetter
	// ReadTimeout bounds one snapshot read; zero uses DefaultPageTimeout.
	ReadTimeout time.Duration
	// Sleep waits for d or the context's end; nil uses a timer. A spec
	// injects a fake that advances the clock and returns at once, and a fake
	// that returns an error to end Run deterministically.
	Sleep func(ctx context.Context, d time.Duration) error
	Logf  func(format string, args ...any)
}

// Run ticks until the context ends.
//
// The loop is one sequential goroutine, so an overrun delays the next run
// rather than stacking a second one on top of it, and every read inside a run
// is bounded, so the daily tick can never block the daemon's other jobs.
//
// The first pass plans against the injected clock: a daemon that starts before
// the configured time waits for it, and one that starts after it with no entry
// for the date catches up at once. A run failure is logged and never ends the
// loop — the next day retries.
func (t *DailyTick) Run(ctx context.Context) error {
	parsed, err := time.Parse("15:04", t.at())
	if err != nil {
		return errors.Errorf(
			ctx, "invalid --session-census-daily-at %q (want HH:MM)", t.at(),
		)
	}
	at := hourMinute{hour: parsed.Hour(), minute: parsed.Minute()}
	for {
		now := t.now()
		fire, target := t.plan(ctx, now, at)
		if fire {
			// runOnce logs its own outcome line (ok, skip or FAIL); a failed
			// day must not stop the job, and the next day retries.
			_, _ = t.runOnce(ctx, now)
			target = atOn(now.AddDate(0, 0, 1), at)
		}
		if err := t.sleep(ctx, target.Sub(t.now())); err != nil {
			return err
		}
	}
}

// Once renders and writes one entry for the current local date. It is the
// hand-run form: same instruments, same writer, same per-date skip. It does no
// schedule arithmetic and does not retry.
func (t *DailyTick) Once(ctx context.Context) (DailyVerdict, error) {
	return t.runOnce(ctx, t.now())
}

// plan reports whether to run now and, when not, the instant to wait for.
func (t *DailyTick) plan(
	ctx context.Context, now time.Time, at hourMinute,
) (bool, time.Time) {
	todayAt := atOn(now, at)
	if now.Before(todayAt) {
		// A daemon that starts before the time never fires early.
		return false, todayAt
	}
	day := now.Format("2006-01-02")
	has, err := t.Writer.HasEntry(ctx, day)
	if err != nil {
		// An unreadable page is reported once and retried the next day. A
		// tight retry loop against a page that cannot be read is not a
		// recovery.
		t.logFail(now, err)
		return false, atOn(now.AddDate(0, 0, 1), at)
	}
	if has {
		// The start-time skip: a daemon that restarts at 23:57 after the
		// tick already wrote does nothing.
		return false, atOn(now.AddDate(0, 0, 1), at)
	}
	// The catch-up launchd gave for free by running a missed
	// StartCalendarInterval job.
	return true, now
}

// runOnce renders and writes one entry for the local date of now.
func (t *DailyTick) runOnce(ctx context.Context, now time.Time) (DailyVerdict, error) {
	day := now.Format("2006-01-02")
	readCtx, cancel := context.WithTimeout(ctx, t.readTimeout())
	snap, err := t.Source.Snapshot(readCtx)
	cancel()
	if err != nil {
		t.logFail(now, err)
		return "", err
	}
	act, err := t.Activity.Read(ctx)
	if err != nil {
		t.logFail(now, err)
		return "", err
	}
	rows, err := t.idleRows(ctx, snap, act, day)
	if err != nil {
		t.logFail(now, err)
		return "", err
	}
	entry, err := RenderDaily(ctx, DailyInput{
		Stamp:    now.Format("2006-01-02 15:04"),
		Carrier:  t.carrier(),
		At:       t.at(),
		PID:      t.PID,
		Total:    len(snap.Sessions),
		Statuses: snap.Statuses,
		Activity: act,
		Idle:     rows,
	})
	if err != nil {
		t.logFail(now, err)
		return "", err
	}
	verdict, err := t.Writer.Insert(ctx, day, entry)
	if err != nil {
		// The page is untouched by contract: an insert that failed leaves no
		// half-written entry behind.
		t.logFail(now, err)
		return "", err
	}
	t.logOK(now, day, snap, act, rows, verdict)
	return verdict, nil
}

// idleRows filters the activity probe's sessions to the idle, non-test-harness
// population, preserving the probe's order, and classifies each one's parked
// reason.
func (t *DailyTick) idleRows(
	ctx context.Context, snap Snapshot, act Activity, day string,
) ([]IdleSession, error) {
	rows := make([]IdleSession, 0, len(act.Sessions))
	for _, session := range act.Sessions {
		if session.TestSession || session.Bucket != "idle" {
			continue
		}
		parked, err := ParkedReason(
			ctx, snap.Anchors[session.SessionID], t.Closer, session.SessionID, day,
		)
		if err != nil {
			return nil, err
		}
		rows = append(rows, IdleSession{
			SessionID: session.SessionID,
			Name:      session.Name,
			Parked:    parked,
		})
	}
	return rows, nil
}

// logOK logs the one line a written or skipped run appends.
func (t *DailyTick) logOK(
	now time.Time, day string, snap Snapshot, act Activity,
	rows []IdleSession, verdict DailyVerdict,
) {
	if verdict == DailySkipped {
		t.logEntry(now, "skip entry for "+day+" already present")
		return
	}
	closable := 0
	for _, row := range rows {
		if row.Parked == "" {
			closable++
		}
	}
	t.logEntry(now, fmt.Sprintf(
		"ok total=%d idle=%d idle_excluding_test=%d closable=%d entry=%s (inserted)",
		len(snap.Sessions), act.IdleTotal, act.IdleExcludingTestSessions, closable, day,
	))
}

// logFail logs a failure line. The reason is the error's own text verbatim:
// the failure line is the only signal a retired launchd job leaves behind.
func (t *DailyTick) logFail(now time.Time, err error) {
	t.logEntry(now, "FAIL "+err.Error())
}

// logEntry logs one stamped line.
func (t *DailyTick) logEntry(now time.Time, body string) {
	t.logf("%s claude-session-census-daily: %s", now.Format(logStampLayout), body)
}

// sleep waits for d or the context's end.
func (t *DailyTick) sleep(ctx context.Context, d time.Duration) error {
	if d < 0 {
		d = 0
	}
	if t.Sleep != nil {
		return t.Sleep(ctx, d)
	}
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

// atOn builds the instant of at on day's local date.
//
// DST note: 23:55 occurs exactly once in both directions at this latitude, so
// the gap to the next run is 23 h or 25 h and the date key still yields one
// entry per date.
func atOn(day time.Time, at hourMinute) time.Time {
	return time.Date(
		day.Year(), day.Month(), day.Day(), at.hour, at.minute, 0, 0, day.Location(),
	)
}

// at is the configured wall-clock time, defaulting to DefaultDailyAt.
func (t *DailyTick) at() string {
	if t.At == "" {
		return DefaultDailyAt
	}
	return t.At
}

// carrier is the entry's carrier, defaulting to DailyCarrier.
func (t *DailyTick) carrier() string {
	if t.Carrier == "" {
		return DailyCarrier
	}
	return t.Carrier
}

// readTimeout is the snapshot read bound, defaulting to DefaultPageTimeout.
func (t *DailyTick) readTimeout() time.Duration {
	if t.ReadTimeout <= 0 {
		return DefaultPageTimeout
	}
	return t.ReadTimeout
}

// now reads the injected clock, defaulting to the real one.
func (t *DailyTick) now() time.Time {
	getter := t.Now
	if getter == nil {
		getter = libtime.NewCurrentDateTime()
	}
	return getter.Now().Time()
}

// logf logs through the injected logger, defaulting to the standard one.
func (t *DailyTick) logf(format string, args ...any) {
	if t.Logf != nil {
		t.Logf(format, args...)
		return
	}
	log.Printf(format, args...)
}
