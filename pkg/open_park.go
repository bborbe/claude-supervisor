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

	"github.com/bborbe/errors"
	libtime "github.com/bborbe/time"

	"github.com/bborbe/claude-supervisor/pkg/sweepgate"
)

// Park kinds a by-name open must respect.
const (
	OpenParkStopped  = "stopped"
	OpenParkSleeping = "sleeping"
	OpenParkDefer    = "defer"
)

// OpenPark is the park state of a subject, as the by-name open path reads it.
//
// The by-name open consulted none of this before: `pkg/open_decision.go` carried
// no reference to a marker or a `defer_date`, so a parked subject was resumed
// exactly like an unparked one. Measured 2026-11-30 — two topic managers were
// reopened 15 s apart with their markers intact, both logging `branch=resume
// reason=-`. The tick never did this because its row query drops a future
// `defer_date` and its own park gate holds the rest; the by-name path had no
// gate at all.
type OpenPark struct {
	// Kind is "stopped", "sleeping" or "defer"; empty means not parked.
	Kind string
	// Marker is the marker FILE name that holds the subject
	// (`topic--echo-sky-run.sleeping`), the page field `running` for a stand-down
	// read from the page, or the page field for a defer (`defer_date`).
	Marker string
	// Instant is the marker's own instant, verbatim: the stand-down time, the
	// sleep-until, or the page's `defer_date`. Never re-derived from a timestamp
	// — the state is read from the artifact, never inferred from its age.
	Instant string
}

// ParkReader answers the park question for a by-name open.
//
// It is the one chokepoint the by-name path was missing. It runs before any
// spawn or resume, on both faces (`POST /api/1.0/open` and `open_rows`), because
// both reach it through the same executor.
type ParkReader interface {
	// Park returns the subject's park, or the zero OpenPark when it is open.
	// An unreadable marker is an error, never "not parked": the guard fails
	// closed.
	Park(ctx context.Context, row OpenRow, page OpenPage) (OpenPark, error)
}

// SleepMarkerReader reads the sweep-gate `.sleeping` marker's instant for a
// subject, or nil when no marker holds it.
//
// It is the narrow half of ParkReader the flagged tick needs: the tick has its
// own defer handling, but it must see the SAME sleep marker the by-name open
// sees, or the two disagree about a row — which is how a slept goal was refused
// `parked` on every open while `/openable` reported it `open`.
type SleepMarkerReader interface {
	// SleepUntil returns the instant a `.sleeping` marker names, or nil when the
	// subject carries none. A future instant holds the row exactly as the by-name
	// open's `OpenParkSleeping` does.
	SleepUntil(ctx context.Context, kind, name string) (*time.Time, error)
}

// NewSweepGateSleepMarkerReader builds the tick's marker reader over the same
// state directory `NewSweepGateParkReader` reads.
func NewSweepGateSleepMarkerReader(
	stateDir string,
	now libtime.CurrentDateTimeGetter,
) SleepMarkerReader {
	return &sweepGateParkReader{stateDir: stateDir, now: now}
}

// StopMarker is one legacy `.stopped` marker as the by-name open reports it.
type StopMarker struct {
	// File is the marker file name, e.g. `topic--echo-sky-run.stopped`.
	File string
	// Instant is the file's content, verbatim — never re-derived from a parsed
	// time, so the refusal names what the file actually says (the OpenPark
	// contract's Marker/Instant rule).
	Instant string
}

// StopMarkerReader reads the sweep-gate `.stopped` marker holding a subject.
//
// ⚠️ TRANSITIONAL FALLBACK — goals and topics only. A task is held by an explicit
// `running: false`; a goal or topic carries no presence bit for that field (the
// vault-api projection serves `running` as a plain bool), so until vault-api gains
// one the marker is their only hold. The tick and `Park` read it for non-task
// kinds and for nothing else — never for a task, whose path must stay
// `running`-only. Delete this interface, its constructor and every read with the
// vault-api presence field.
type StopMarkerReader interface {
	// Stop returns the marker holding the subject, or false when none does. A
	// present marker whose content does not parse is an error: the caller fails
	// closed rather than reopening the row.
	Stop(ctx context.Context, kind, name string) (StopMarker, bool, error)
}

// NewSweepGateStopMarkerReader builds the goal/topic fallback reader over the
// same state directory `NewSweepGateParkReader` reads.
func NewSweepGateStopMarkerReader(
	stateDir string,
	now libtime.CurrentDateTimeGetter,
) StopMarkerReader {
	return &sweepGateParkReader{stateDir: stateDir, now: now}
}

// NewSweepGateParkReader reads the sweep-gate markers and the page's
// `defer_date`.
//
// stateDir defaults to ~/.claude/state/sweep-gate, the same directory
// `pkg/subject_state.go` and the Python tools use, so a marker written by
// `/supervisor:stop` resolves here without a second registration.
func NewSweepGateParkReader(
	stateDir string,
	now libtime.CurrentDateTimeGetter,
) ParkReader {
	return &sweepGateParkReader{stateDir: stateDir, now: now}
}

type sweepGateParkReader struct {
	stateDir string
	now      libtime.CurrentDateTimeGetter
}

// Park reads the page's `running`, then (for a goal or topic) the legacy
// `.stopped` marker, then the sleep marker, then the page's `defer_date`.
func (r *sweepGateParkReader) Park(
	ctx context.Context,
	row OpenRow,
	page OpenPage,
) (OpenPark, error) {
	dir, err := r.stateDirectory(ctx)
	if err != nil {
		return OpenPark{}, err
	}
	if pageSaysNotRunning(page.Fields) {
		// The page's `running: false` is the only stand-down. It carries no
		// instant, so it wins outright.
		return OpenPark{Kind: OpenParkStopped, Marker: "running", Instant: ""}, nil
	}
	branch := row.Kind
	if branch == "" {
		branch = OpenKindTask
	}
	// ⚠️ TRANSITIONAL FALLBACK — goals and topics only. A task is held by
	// `running: false`; a goal or topic has no presence bit for it yet, so the
	// legacy marker remains their hold. See StopMarkerReader.
	if branch != OpenKindTask {
		stop, ok, err := r.Stop(ctx, branch, row.Name)
		if err != nil {
			return OpenPark{}, err
		}
		if ok {
			return OpenPark{
				Kind:    OpenParkStopped,
				Marker:  stop.File,
				Instant: stop.Instant,
			}, nil
		}
	}
	slug := baseSlug(row.Name)
	if slug == "" {
		// A name with no slug characters cannot name a marker; fall through to
		// the page check rather than guessing a path.
		return r.deferPark(page), nil
	}
	sleepSlug := branch + "--" + slug
	until, ok, err := readSleepMarker(ctx, dir, sleepSlug)
	if err != nil {
		return OpenPark{}, err
	}
	if ok && r.now.Now().Time().Before(until) {
		return OpenPark{
			Kind:    OpenParkSleeping,
			Marker:  sleepSlug + ".sleeping",
			Instant: until.Format(time.RFC3339),
		}, nil
	}
	return r.deferPark(page), nil
}

// pageSaysNotRunning reports whether the page explicitly carries `running: false`.
//
// Absent, empty, or unparseable `running` is NOT a stand-down: the field is written
// by the cutover, so reading absence as "stopped" would retire every pre-cutover
// subject on deploy.
func pageSaysNotRunning(fields map[string]string) bool {
	raw, ok := fields["running"]
	if !ok {
		return false
	}
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "false", "no", "0":
		return true
	}
	return false
}

// deferPark reports a page `defer_date` that has not yet passed.
//
// The rule is `sweepgate.IsDeferred`, not a local comparison: that function
// already distinguishes a timed defer (compared as an instant) from a
// day-granular one (compared as a calendar date in local time). A local
// instant comparison would read a bare `YYYY-MM-DD` as midnight UTC and park a
// date-only defer that expires TODAY for the rest of the day on every UTC+ host
// — the exact over-park the sweep gate's rule exists to avoid.
func (r *sweepGateParkReader) deferPark(page OpenPage) OpenPark {
	raw := strings.TrimSpace(page.Fields["defer_date"])
	if raw == "" {
		return OpenPark{}
	}
	if !sweepgate.IsDeferred(r.now.Now().Time(), sweepgate.Task{DeferDate: raw}) {
		return OpenPark{}
	}
	return OpenPark{Kind: OpenParkDefer, Marker: "defer_date", Instant: raw}
}

// stateDirectory resolves the sweep-gate state directory.
func (r *sweepGateParkReader) stateDirectory(ctx context.Context) (string, error) {
	if r.stateDir != "" {
		return r.stateDir, nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", errors.Wrapf(ctx, err, "resolve home dir failed")
	}
	return filepath.Join(home, ".claude", "state", "sweep-gate"), nil
}

// SleepUntil implements SleepMarkerReader: the `.sleeping` marker's instant, or
// nil when the subject carries none.
//
// It reads the same `<branch>--<slug>.sleeping` file `Park` reads, so the tick's
// hold and the by-name open's `OpenParkSleeping` are the same evidence.
func (r *sweepGateParkReader) SleepUntil(
	ctx context.Context,
	kind, name string,
) (*time.Time, error) {
	dir, err := r.stateDirectory(ctx)
	if err != nil {
		return nil, err
	}
	slug := baseSlug(name)
	if slug == "" {
		return nil, nil
	}
	branch := kind
	if branch == "" {
		branch = OpenKindTask
	}
	until, ok, err := readSleepMarker(ctx, dir, branch+"--"+slug)
	if err != nil || !ok {
		return nil, err
	}
	return &until, nil
}

// Stop implements StopMarkerReader: the legacy `.stopped` marker holding the
// subject, with its file name and verbatim instant.
//
// ⚠️ TRANSITIONAL FALLBACK — goals and topics only. `Park` and the tick read it
// for non-task kinds until vault-api serves a `running` presence bit; a task never
// reads it. Delete with that field.
func (r *sweepGateParkReader) Stop(
	ctx context.Context,
	kind, name string,
) (StopMarker, bool, error) {
	dir, err := r.stateDirectory(ctx)
	if err != nil {
		return StopMarker{}, false, err
	}
	slug := baseSlug(name)
	if slug == "" {
		return StopMarker{}, false, nil
	}
	branch := kind
	if branch == "" {
		branch = OpenKindTask
	}
	marker, err := readStoppedMarker(ctx, dir, branch, slug)
	if err != nil {
		return StopMarker{}, false, err
	}
	if marker == "" {
		return StopMarker{}, false, nil
	}
	raw, err := markerInstant(ctx, dir, marker)
	if err != nil {
		return StopMarker{}, false, err
	}
	if parseStopInstant(raw) == nil {
		// A present marker whose content does not parse is fail-closed: reporting
		// none would let the tick reopen a row the by-name open still holds.
		return StopMarker{}, false, errors.Wrapf(ctx, os.ErrInvalid,
			"stop marker %s carries no parseable instant (%q)", marker, raw)
	}
	return StopMarker{File: marker, Instant: raw}, true, nil
}

// markerInstant returns a marker file's content, trimmed.
func markerInstant(ctx context.Context, dir, marker string) (string, error) {
	raw, err := os.ReadFile(filepath.Join(dir, marker)) // #nosec G304 -- dir is the configured state dir and marker comes from readStoppedMarker
	if err != nil {
		if os.IsNotExist(err) {
			return "", nil
		}
		return "", errors.Wrapf(ctx, err, "read marker %s", marker)
	}
	return strings.TrimSpace(string(raw)), nil
}

// parseStopInstant parses a stop instant from either artifact.
//
// The page writes RFC3339; the `.stopped` writer stores `...+0100`, which RFC3339
// rejects (no colon in the offset). An unparseable value is nil — fail-closed for
// a stop.
func parseStopInstant(raw string) *time.Time {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil
	}
	for _, layout := range []string{
		time.RFC3339Nano,
		time.RFC3339,
		"2006-01-02T15:04:05-0700",
	} {
		if at, err := time.Parse(layout, raw); err == nil {
			return &at
		}
	}
	return nil
}

// truthy reads a frontmatter boolean the way the vault writers emit it.
//
// It stays after the stop readers were removed because `pkg/subject_state.go`'s
// page stand-down read still uses it for the legacy `stopped:` field.
func truthy(raw string) bool {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "true", "yes", "1":
		return true
	}
	return false
}
