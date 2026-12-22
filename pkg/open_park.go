// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"context"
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

// pageSaysNotRunning reports whether the page explicitly carries `running: false`
// and no operator flag: an operator-flagged row counts as running whatever its
// `running` key says, so it is never stood down by that key. A finished page
// (`completed`, `aborted`) or one on hold gets no such override. A future defer is
// not looked at: Park checks it next and names it. A reader with no such check uses
// pageStoodDown.
//
// Absent, empty, or unparseable `running` is NOT a stand-down: the field is written
// by the cutover, so reading absence as "stopped" would retire every pre-cutover
// subject on deploy.
func pageSaysNotRunning(fields map[string]string) bool {
	raw, ok := fields["running"]
	if !ok || (flagKeepsRunning(fields) && strings.TrimSpace(fields["status"]) != "hold") {
		return false
	}
	return runningSaysStopped(raw)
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
	root := defaultStateRoot()
	if root == "" {
		return "", errors.Errorf(ctx, "resolve state root failed: home directory unavailable")
	}
	return filepath.Join(root, "sweep-gate"), nil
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
