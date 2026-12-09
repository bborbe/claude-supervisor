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
	// read from the page, the legacy page field `stopped` for a pre-cutover page
	// stop, or the page field for a defer (`defer_date`).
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

// StopMarkerReader reads the sweep-gate `.stopped` marker's instant for a
// subject, or nil when no marker holds it.
//
// It is the narrow half of ParkReader the flagged tick needs: the tick has its
// own defer handling, but it must see the SAME stand-down and sleep markers the
// by-name open sees, or the two disagree about a row — which is how five flagged
// goals were refused `parked` on every open while `/openable` reported them
// `open`, and then how a slept goal did the same.
type StopMarkerReader interface {
	StopInstant(ctx context.Context, kind, name string) (*time.Time, error)
	// SleepUntil returns the instant a `.sleeping` marker names, or nil when the
	// subject carries none. A future instant holds the row exactly as the by-name
	// open's `OpenParkSleeping` does.
	SleepUntil(ctx context.Context, kind, name string) (*time.Time, error)
}

// NewSweepGateStopMarkerReader builds the tick's marker reader over the same
// state directory `NewSweepGateParkReader` reads.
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
	var markerRaw string
	var markerAt *time.Time
	if marker != "" {
		markerRaw, err = markerInstant(ctx, dir, marker)
		if err != nil {
			return OpenPark{}, err
		}
		markerAt = parseStopInstant(markerRaw)
	}
	if stop := r.stopPark(marker, markerRaw, markerAt, page, branch); stop.Kind != "" {
		return stop, nil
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

// stopPark resolves the stand-down from BOTH sources with the ONE rule the tick
// runs, or returns the zero OpenPark when neither holds the row.
//
// marker/markerRaw/markerAt are the `.stopped` marker when one exists; page is
// the row's page. An unreadable stop is fail-closed from either source: a
// `stopped: true` page with no parseable `stop_date`, and a marker whose content
// does not parse, both hold.
func (r *sweepGateParkReader) stopPark(
	marker, markerRaw string, markerAt *time.Time,
	page OpenPage, branch string,
) OpenPark {
	// Preferred source: the page's `running`. An explicit false is the stand-down and
	// carries no instant, so it wins outright — there is nothing for the flag-recency
	// rule to order it by.
	if pageSaysNotRunning(page.Fields) {
		return OpenPark{Kind: OpenParkStopped, Marker: "running", Instant: ""}
	}
	// ⚠️ CUTOVER-DELETABLE: the legacy page fields and the `.stopped` marker are the
	// fallback until the cutover stops the writers and deletes the files. A WORKER's
	// bare stop writes `stopped: true` + `stop_date` on the task page and NO state
	// file, so dropping this read before the cutover lets the by-name open resume a
	// task the tick still holds.
	pageStopped := truthy(page.Fields["stopped"])
	pageStopRaw := strings.TrimSpace(page.Fields["stop_date"])
	var pageAt *time.Time
	if pageStopped {
		pageAt = parseStopInstant(pageStopRaw)
	}
	if (pageStopped && pageAt == nil) || (marker != "" && markerAt == nil) {
		return OpenPark{
			Kind:    OpenParkStopped,
			Marker:  stopMarkerName(marker),
			Instant: stopInstantRaw(marker, markerRaw, pageStopped, pageStopRaw),
		}
	}
	// Only a TASK page is read for `flag_set_at`: the tick's row source reads it
	// through taskFields, and a goal/topic row carries none. Using the page's value
	// for a goal or topic would reopen a row the tick still holds — the same
	// disagreement this rule removes, in the other direction.
	var flagSetAt *time.Time
	if branch == OpenKindTask {
		flagSetAt = pageFlagSetAt(page)
	}
	if !stopOutranksFlag(latestStop(pageAt, markerAt), flagSetAt) {
		return OpenPark{}
	}
	if pageAt != nil && (markerAt == nil || !markerAt.After(*pageAt)) {
		return OpenPark{Kind: OpenParkStopped, Marker: "stopped", Instant: pageStopRaw}
	}
	return OpenPark{Kind: OpenParkStopped, Marker: marker, Instant: markerRaw}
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

// StopInstant implements StopMarkerReader: the `.stopped` marker's instant, or
// nil when no marker holds the subject.
//
// It reads exactly the marker the Park path reads, so the tick's stand-down and
// the by-name open's park are the same evidence.
func (r *sweepGateParkReader) StopInstant(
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
	marker, err := readStoppedMarker(ctx, dir, branch, slug)
	if err != nil {
		return nil, err
	}
	if marker == "" {
		return nil, nil
	}
	raw, err := markerInstant(ctx, dir, marker)
	if err != nil {
		return nil, err
	}
	at := parseStopInstant(raw)
	if at == nil {
		// A present marker whose content does not parse is fail-closed, exactly as
		// Park reads it. Returning nil,nil here would let the tick reopen a row the
		// open endpoint refuses.
		return nil, errors.Wrapf(ctx, os.ErrInvalid,
			"stop marker %s carries no parseable instant (%q)", marker, raw)
	}
	return at, nil
}

// SleepUntil implements StopMarkerReader: the `.sleeping` marker's instant, or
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

// stopMarkerName names the source of a fail-closed stop for the refusal text:
// the marker file when one exists, otherwise the page field.
func stopMarkerName(marker string) string {
	if marker != "" {
		return marker
	}
	return "stopped"
}

// stopInstantRaw returns the instant to carry in a fail-closed refusal: the
// marker's verbatim content when a marker exists, otherwise the page's
// `stop_date` (which may be empty, and is what the refusal should name).
func stopInstantRaw(marker, markerRaw string, pageStopped bool, pageStopRaw string) string {
	if marker != "" {
		return markerRaw
	}
	if pageStopped {
		return pageStopRaw
	}
	return ""
}

// pageFlagSetAt parses the page's `flag_set_at`, or nil when absent/unparseable.
func pageFlagSetAt(page OpenPage) *time.Time {
	return parseStopInstant(page.Fields["flag_set_at"])
}

// truthy reads a frontmatter boolean the way the vault writers emit it.
func truthy(raw string) bool {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "true", "yes", "1":
		return true
	}
	return false
}

// parseStopInstant parses a stop or flag instant from either artifact.
//
// The page writes RFC3339 (`2026-12-04T23:14:45+01:00`); the `.stopped` writer
// stores `2026-12-04T23:14:45+0100`, which RFC3339 rejects (no colon in the
// offset). An unparseable value is nil — read as fail-closed for a stop and as
// "no flag instant" for a flag.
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
