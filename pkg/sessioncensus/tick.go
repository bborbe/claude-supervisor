// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package sessioncensus

import (
	"context"
	"log"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/bborbe/errors"
	libtime "github.com/bborbe/time"
)

const (
	// DefaultInterval is the census cadence. It replaces a launchd job whose
	// StartInterval was 60, and the dashboard's staleness alert is written in
	// this unit.
	DefaultInterval = 60 * time.Second
	// DefaultVaultReadTimeout bounds one read of the sources. A reader that
	// exceeds it degrades to a marked partial push rather than a missed one.
	DefaultVaultReadTimeout = 45 * time.Second
	// DefaultPushTimeout bounds one push.
	DefaultPushTimeout = 25 * time.Second
)

// SnapshotSource is the narrow half of Source the tick composes.
type SnapshotSource interface {
	Snapshot(ctx context.Context) (Snapshot, error)
}

// TokenReader is the narrow half of TokenCounter the tick composes.
type TokenReader interface {
	Counts(ctx context.Context, sessionIDs []string) map[string]int
}

// FleetSource is the narrow half of FleetReader the tick composes.
type FleetSource interface {
	Read(ctx context.Context) (*Fleet, int, error)
}

// Pusher is the narrow half of the pushgateway client the tick composes.
type Pusher interface {
	Push(ctx context.Context, body string) error
}

// Tick is the per-minute session census.
type Tick struct {
	Source SnapshotSource
	Tokens TokenReader
	Fleet  FleetSource
	// Kills reads the startup-kill count; nil, or a nil result, omits the
	// series rather than publishing a zero.
	Kills func() *int
	// KillsPath is the wrapper log the startup-kill counter reads when Kills is
	// nil. The tick reads it incrementally through a StartupKillReader: only the
	// bytes appended since the previous tick are parsed, instead of re-scanning
	// the multi-gigabyte log on every tick.
	KillsPath string
	// killsReader is the lazily built incremental reader for KillsPath.
	killsReader *StartupKillReader
	Pusher      Pusher
	// Buffer holds the rendered payloads a failed push could not land. Nil
	// disables buffering: a failed push is then lost, exactly as before.
	Buffer *Buffer
	// LogPath is the frozen log the manager round reads.
	LogPath          string
	Now              libtime.CurrentDateTimeGetter
	Interval         time.Duration
	VaultReadTimeout time.Duration
	PushTimeout      time.Duration
	Logf             func(format string, args ...any)
}

// Run ticks until the context ends.
//
// The first tick fires immediately, so a restart costs no minute of data. The
// loop is one sequential goroutine: an overrun delays the NEXT tick rather than
// stacking a second one on top of it, and every read inside a tick is bounded,
// so the census can never block the daemon's other jobs. An interval of zero
// disables the census.
func (t *Tick) Run(ctx context.Context) error {
	if t.Interval <= 0 {
		t.logf("session census disabled (--session-census-interval=%s)", t.Interval)
		return nil
	}
	ticker := time.NewTicker(t.Interval)
	defer ticker.Stop()
	for {
		if err := t.Tick(ctx); err != nil {
			t.logf("session census tick failed: %v", err)
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-ticker.C:
		}
	}
}

// Tick runs one census. It is exported so a test drives one pass.
func (t *Tick) Tick(ctx context.Context) error {
	now := t.now()
	// Replay anything the previous ticks could not push FIRST, before any step
	// that can fail early. A replay is independent of this tick's own snapshot,
	// and the recovery contract is that the buffer drains on the first tick that
	// can reach the Pushgateway — gating it behind the snapshot would let an
	// unrelated vault-read failure hold a replay back another interval.
	//
	// The FLUSH line is written here rather than after the push for the same
	// reason: a replay that landed must stay recorded even when this tick's own
	// push then fails, and the ok line it precedes cannot be mistaken for one.
	replayed := t.flush(ctx)
	if len(replayed) > 0 {
		t.writeLine(FlushLine(now, replayed))
	}
	snap, snapErr := t.snapshot(ctx)
	if snapErr != nil && len(snap.Sessions) == 0 {
		// An unreadable registry is not an empty fleet: never push
		// `claude_sessions_total 0` for it.
		t.writeLine(FailLine(now, snapErr.Error()))
		return snapErr
	}
	tokens, tokenTimedOut := t.tokens(ctx, snap.Sessions)
	census := CensusOf(snap, tokens)
	census.Fleet, census.FleetUntimed, census.FleetErr = t.fleet(ctx)
	census.Kills = t.kills()
	census.Partial, census.PartialReason = partialReason(snap, snapErr, tokenTimedOut)
	body, err := Render(ctx, census)
	if err != nil {
		// An out-of-enum label is a bug, not a partial: push nothing.
		t.writeLine(FailLine(now, err.Error()))
		return err
	}
	// The replay above already ran, so the final write the Pushgateway holds is
	// this tick's newest interval.
	if err := t.push(ctx, body); err != nil {
		// The ok line is deliberately not written: a push that did not land must
		// not read as a landing.
		t.buffer(ctx, body)
		t.writeLine(FailLine(now, err.Error()))
		return err
	}
	t.writeLine(LogLine(census, snap.Stats, FleetNote(census)))
	return nil
}

// buffer persists one payload so a later tick can replay it. A write failure is
// logged and never fails the tick: the push already failed, and the FAIL line
// still records that.
func (t *Tick) buffer(ctx context.Context, body string) {
	if t.Buffer == nil {
		return
	}
	if _, err := t.Buffer.Save(ctx, body); err != nil {
		t.logf("session census: buffer payload: %v", err)
	}
}

// flush replays every buffered payload oldest first, removing each only after
// its push landed. It returns the entries it replayed, and stops at the first
// failure so the untouched entries stay queued.
func (t *Tick) flush(ctx context.Context) []Entry {
	if t.Buffer == nil {
		return nil
	}
	entries, err := t.Buffer.Entries(ctx)
	if err != nil {
		t.logf("session census: list buffered payloads: %v", err)
		return nil
	}
	replayed := make([]Entry, 0, len(entries))
	for _, entry := range entries {
		body, readErr := os.ReadFile(entry.Path) //nolint:gosec // our own buffer directory
		if readErr != nil {
			t.logf("session census: read buffered payload %s: %v", entry.Path, readErr)
			return replayed
		}
		if pushErr := t.push(ctx, string(body)); pushErr != nil {
			t.logf("session census: replay buffered payload %s: %v", entry.Path, pushErr)
			return replayed
		}
		if removeErr := t.Buffer.Remove(ctx, entry); removeErr != nil {
			t.logf("session census: remove buffered payload %s: %v", entry.Path, removeErr)
			return replayed
		}
		replayed = append(replayed, entry)
	}
	return replayed
}

// snapshot reads the sources under the vault read bound.
func (t *Tick) snapshot(ctx context.Context) (Snapshot, error) {
	snapCtx, cancel := context.WithTimeout(ctx, t.vaultReadTimeout())
	defer cancel()
	return t.Source.Snapshot(snapCtx)
}

// tokens counts the window's output tokens under its own bound. A deadline
// here is a partial note, never a failure.
func (t *Tick) tokens(ctx context.Context, sessions []Input) (map[string]int, bool) {
	if t.Tokens == nil {
		return nil, false
	}
	tokenCtx, cancel := context.WithTimeout(ctx, t.vaultReadTimeout())
	defer cancel()
	counts := t.Tokens.Counts(tokenCtx, sessionIDs(sessions))
	return counts, tokenCtx.Err() != nil
}

// sessionIDs collects the non-empty session ids.
func sessionIDs(sessions []Input) []string {
	ids := make([]string, 0, len(sessions))
	for _, session := range sessions {
		if session.SessionID != "" {
			ids = append(ids, session.SessionID)
		}
	}
	return ids
}

// fleet reads the coverage family. A nil source publishes census_ok 0 with a
// reason instead of omitting the fact.
func (t *Tick) fleet(ctx context.Context) (*Fleet, int, string) {
	if t.Fleet == nil {
		return nil, 0, "no fleet reader wired"
	}
	fleet, untimed, err := t.Fleet.Read(ctx)
	if err != nil {
		return nil, 0, err.Error()
	}
	return fleet, untimed, ""
}

// kills reads the startup-kill count, or nil when it is not wired.
func (t *Tick) kills() *int {
	if t.Kills != nil {
		return t.Kills()
	}
	if t.KillsPath == "" {
		return nil
	}
	if t.killsReader == nil {
		t.killsReader = &StartupKillReader{Path: t.KillsPath}
	}
	return t.killsReader.Count(t.now())
}

// partialReason composes the partial marker and its reason: the snapshot's own
// notes, the snapshot error, and one entry per bound that fired.
func partialReason(snap Snapshot, snapErr error, tokenTimedOut bool) (bool, string) {
	reasons := append([]string{}, snap.Notes...)
	if snapErr != nil {
		reasons = append(reasons, snapErr.Error())
	}
	if tokenTimedOut {
		reasons = append(reasons, "token read did not finish")
	}
	if len(reasons) == 0 {
		return false, ""
	}
	return true, strings.Join(reasons, "; ")
}

// push sends one exposition body under the push bound.
func (t *Tick) push(ctx context.Context, body string) error {
	if t.Pusher == nil {
		return errors.Errorf(ctx, "no pusher wired")
	}
	pushCtx, cancel := context.WithTimeout(ctx, t.pushTimeout())
	defer cancel()
	return t.Pusher.Push(pushCtx, body)
}

// writeLine appends one line to the frozen census log. A write failure is
// logged and never fails the tick: the census landed even if the log did not.
func (t *Tick) writeLine(line string) {
	if t.LogPath == "" {
		return
	}
	if dir := filepath.Dir(t.LogPath); dir != "" {
		if err := os.MkdirAll(dir, 0o750); err != nil {
			t.logf("session census: create log dir %s: %v", dir, err)
			return
		}
	}
	//nolint:gosec // the census log is world-readable by design
	file, err := os.OpenFile(t.LogPath, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	if err != nil {
		t.logf("session census: open log %s: %v", t.LogPath, err)
		return
	}
	defer func() { _ = file.Close() }()
	if _, err := file.WriteString(line + "\n"); err != nil {
		t.logf("session census: write log %s: %v", t.LogPath, err)
	}
}

// vaultReadTimeout is the read bound, defaulting to DefaultVaultReadTimeout.
func (t *Tick) vaultReadTimeout() time.Duration {
	if t.VaultReadTimeout <= 0 {
		return DefaultVaultReadTimeout
	}
	return t.VaultReadTimeout
}

// pushTimeout is the push bound, defaulting to DefaultPushTimeout.
func (t *Tick) pushTimeout() time.Duration {
	if t.PushTimeout <= 0 {
		return DefaultPushTimeout
	}
	return t.PushTimeout
}

// now reads the injected clock, defaulting to the real one.
func (t *Tick) now() time.Time {
	getter := t.Now
	if getter == nil {
		getter = libtime.NewCurrentDateTime()
	}
	return getter.Now().Time()
}

// logf logs through the injected logger, defaulting to the standard one.
func (t *Tick) logf(format string, args ...any) {
	if t.Logf != nil {
		t.Logf(format, args...)
		return
	}
	log.Printf(format, args...)
}
