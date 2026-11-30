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
	// (`topic--echo-sky-run.sleeping`), or the page field for a defer
	// (`defer_date`).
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

// Park reads the stand-down marker, then the sleep marker, then the page's
// `defer_date` — in that order, matching the precedence the wake guard already
// applies (`pkg/subject_state.go` reads `.stopped` before `.sleeping`).
func (r *sweepGateParkReader) Park(
	ctx context.Context,
	row OpenRow,
	page OpenPage,
) (OpenPark, error) {
	dir, err := r.stateDirectory(ctx)
	if err != nil {
		return OpenPark{}, err
	}
	slug := baseSlug(row.Name)
	if slug == "" {
		// A name with no slug characters cannot name a marker; fall through to
		// the page check rather than guessing a path.
		return r.deferPark(page), nil
	}
	branch := row.Kind
	if branch == "" {
		branch = OpenKindTask
	}
	marker, err := readStoppedMarker(ctx, dir, branch, slug)
	if err != nil {
		return OpenPark{}, err
	}
	if marker != "" {
		instant, err := markerInstant(ctx, dir, marker)
		if err != nil {
			return OpenPark{}, err
		}
		return OpenPark{Kind: OpenParkStopped, Marker: marker, Instant: instant}, nil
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

// deferPark reports a page `defer_date` that has not yet passed.
//
// The comparison is against the reader's own clock, not the marker's age, and
// an unparseable value is treated as no defer: a malformed date must not
// silently park a row forever.
func (r *sweepGateParkReader) deferPark(page OpenPage) OpenPark {
	raw := strings.TrimSpace(page.Fields["defer_date"])
	if raw == "" {
		return OpenPark{}
	}
	instant, ok := parseDeferDate(raw)
	if !ok || !instant.After(r.now.Now().Time()) {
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

// markerInstant returns a marker file's content, trimmed.
//
// The `.stopped` writer stores a full instant (`2026-11-30T12:08:21+0100`) and
// the `.sleeping` writer an RFC3339 one; both are carried verbatim so the
// refusal names what the file actually says.
func markerInstant(ctx context.Context, dir, marker string) (string, error) {
	raw, err := os.ReadFile(filepath.Join(dir, marker)) // #nosec G304 -- dir is the configured state dir and marker comes from readStoppedMarker
	if err != nil {
		if os.IsNotExist(err) {
			// The marker was removed between the stat and the read; report no
			// instant rather than failing a row the subject no longer parks.
			return "", nil
		}
		return "", errors.Wrapf(ctx, err, "read marker %s", marker)
	}
	return strings.TrimSpace(string(raw)), nil
}

// parseDeferDate accepts both a date-only and an RFC3339 `defer_date`.
//
// The vault rule is that a date-only value is quoted to keep that form and
// everything else is RFC3339; both shapes occur on disk, so both must parse.
func parseDeferDate(raw string) (time.Time, bool) {
	if instant, err := time.Parse(time.RFC3339, raw); err == nil {
		return instant, true
	}
	if instant, err := time.Parse("2006-01-02", raw); err == nil {
		return instant, true
	}
	return time.Time{}, false
}
