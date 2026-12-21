// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"time"

	"github.com/bborbe/errors"
)

// flaggedCacheFileName is the file the last good flagged row set is persisted to.
//
// It exists because the cache is in process only, so a restart empties it and the
// first tick after a start has nothing to decide on: it logs `flagged-tick
// skipped: predicate has not returned yet` and opens nothing until the first read
// returns. Measured 2026-11-19 over `2026-11-18 13:18:17 → 2026-11-19 13:18:17`:
// 7 starts and 7 such ticks, one per start. The daemon restarts on every deploy
// (8 releases in that window), so the dead tick is a standing cost of shipping
// the wrapper at all — and a 24 h deploy freeze is not a practice this repo has.
const flaggedCacheFileName = "flagged-rows-cache.json"

// flaggedCacheVersion is the on-disk schema version of the cache file.
//
// Version 2 is the lossless row form (flaggedCacheRow). A file written before it
// carries only the JSON-tagged FlaggedRow fields, so its state fields (Deferred,
// Phase, DeadPark, …) are absent and unmarshal zeroed — serving it would
// classify every held row as open. Version 3 added `RunningSet`, which a v2 file
// lacks. Version 4 is the same bit sourced for goals and topics from vault-api's
// `running_set`: a v3 file carries `RunningSet=false` for every goal and topic —
// the only value those kinds could have before the field existed — so serving it
// would hold nothing and the first tick after this upgrade would reopen every
// stopped goal. Version 5 added `Status`, `GoalLoop`, `Shipping`, `Target`,
// `Path`, `RawRole` and `PageCarried`, which the open path renders into the
// row's OpenPage: a v4 file carries them zeroed, so serving it would hand the
// executor a Found page with an empty Path and Status and bypass the open
// refusals that read them. loadFlaggedCache refuses a mismatched version, so the
// first tick after an upgrade opens nothing (the pre-cache dead tick) instead of
// opening deferred, stood-down or unmarked rows.
const flaggedCacheVersion = 5

// FlaggedRowCacheVersion exposes flaggedCacheVersion to callers outside this
// package. It is NOT FlaggedCacheVersion, which is the page cache's
// (flagged-rows.py) version. A test that seeds this cache file on disk must write
// the version loadFlaggedCache expects; hard-coding it in the test silently breaks
// that test on every bump, which is how the v2→v3 bump turned a passing spec into
// a 5 s timeout.
const FlaggedRowCacheVersion = flaggedCacheVersion

// flaggedCacheFile is the on-disk form of one successful predicate read.
type flaggedCacheFile struct {
	// ReadAt is when the read behind Rows started. It is what the staleness bound
	// is measured from.
	// Version is the on-disk schema version; loadFlaggedCache refuses a file whose
	// version does not equal flaggedCacheVersion.
	Version int               `json:"version"`
	ReadAt  time.Time         `json:"read_at"`
	Rows    []flaggedCacheRow `json:"rows"`
}

// flaggedCacheRow is the on-disk form of one FlaggedRow.
//
// FlaggedRow tags its state fields `json:"-"` because the exec source decodes the
// Python predicate's payload straight into it (see flagged_rows_source.go), and a
// JSON-supplied `deferred` there would let the predicate's output set
// Go-derived state. This DTO keeps that contract intact while letting the cache
// round-trip losslessly: without it, saveFlaggedCache drops every state field on
// the json.Marshal round-trip, a cache-served tick restores them all zeroed, and
// it cannot classify a row `deferred`, `awaiting-approval` or
// `progress-stalled` — so it opens every held row on the first tick after a
// restart.
type flaggedCacheRow struct {
	Kind      string `json:"kind"`
	Vault     string `json:"vault"`
	Name      string `json:"name"`
	Role      string `json:"role"`
	Mode      string `json:"mode"`
	SessionID string `json:"session_id"`
	Liveness  string `json:"liveness"`
	// RowError mirrors FlaggedRow's per-row read error, in the same position so the
	// plain struct cast below still holds. A cached unreadable row round-trips its
	// error and is re-refused on the first tick after a restart, never opened.
	RowError     string     `json:"row_error"`
	FlagSetBy    string     `json:"flag_set_by"`
	Cwd          string     `json:"cwd"`
	Branch       string     `json:"branch"`
	OwnerKind    string     `json:"owner_kind"`
	OwnerName    string     `json:"owner_name"`
	OwnerLive    *bool      `json:"owner_live"`
	BlockedBy    []string   `json:"blocked_by"`
	Refused      []string   `json:"refused"`
	Provenance   Provenance `json:"provenance"`
	ProgressHash string     `json:"progress_hash"`
	// BlockedUnresolvable mirrors FlaggedRow's field of the same name, in the same
	// position: the conversion above is a plain struct cast, so the two must stay
	// field-for-field identical.
	BlockedUnresolvable bool   `json:"blocked_unresolvable"`
	BlockedNeverClears  string `json:"blocked_never_clears"`
	// BlockedPageDefect mirrors FlaggedRow's field of the same name, in the same
	// position so the plain struct cast below still holds.
	BlockedPageDefect bool   `json:"blocked_page_defect"`
	ProgressTail      string `json:"progress_tail"`
	Met               string `json:"met"`
	Phase             string `json:"phase"`
	DeferDate         string `json:"defer_date"`
	Deferred          bool   `json:"deferred"`
	DeadPark          bool   `json:"dead_park"`
	Flag              bool   `json:"flag"`
	Priority          int    `json:"priority"`
	Running           bool   `json:"running"`
	RunningSet        bool   `json:"running_set"`
	Stopped           bool   `json:"stopped"`
	// Status, GoalLoop, Shipping, Target and Path mirror FlaggedRow's fields of
	// the same name, in the same position: the conversion above is a plain struct
	// cast, so the two must stay field-for-field identical.
	Status   string `json:"status"`
	GoalLoop bool   `json:"goal_loop"`
	Shipping bool   `json:"shipping"`
	Target   string `json:"target"`
	Path     string `json:"path"`
	RawRole  string `json:"raw_role"`
	// PageCarried mirrors FlaggedRow.PageCarried, in the same position so the
	// plain struct cast still holds.
	PageCarried bool `json:"page_carried"`
}

// toCacheRows maps a row set to its on-disk form, preserving nil as nil so an
// empty read still marshals to `null` and round-trips as the same empty set.
//
// The conversion is a plain struct cast: flaggedCacheRow mirrors FlaggedRow
// field-for-field and only the JSON tags differ, so Go converts between them
// without a hand-written copy that could drift when a field is added.
func toCacheRows(rows []FlaggedRow) []flaggedCacheRow {
	if rows == nil {
		return nil
	}
	out := make([]flaggedCacheRow, len(rows))
	for i, r := range rows {
		out[i] = flaggedCacheRow(r)
	}
	return out
}

// fromCacheRows maps an on-disk row set back to FlaggedRow, preserving nil.
func fromCacheRows(rows []flaggedCacheRow) []FlaggedRow {
	if rows == nil {
		return nil
	}
	out := make([]FlaggedRow, len(rows))
	for i, r := range rows {
		out[i] = FlaggedRow(r)
	}
	return out
}

// flaggedCachePath returns the cache file inside the daemon's state directory.
func flaggedCachePath(stateDir string) string {
	return filepath.Join(stateDir, flaggedCacheFileName)
}

// loadFlaggedCache reads the persisted row set.
//
// A missing, empty or undecodable file is not an error and never a failed start:
// the cache is an optimisation across a restart, not a source of truth, so a
// corrupt file costs one skipped tick — exactly the behaviour that predates it.
func loadFlaggedCache(stateDir string) (rows []FlaggedRow, readAt time.Time, ok bool) {
	if stateDir == "" {
		return nil, time.Time{}, false
	}
	body, err := os.ReadFile(flaggedCachePath(stateDir)) // #nosec G304 -- daemon state dir, not request input
	if err != nil {
		return nil, time.Time{}, false
	}
	var file flaggedCacheFile
	if err := json.Unmarshal(body, &file); err != nil {
		return nil, time.Time{}, false
	}
	// A version mismatch means the file predates the lossless row form; its state
	// fields are absent, so serving it would open every held row. Refuse it: one
	// dead tick is the pre-cache behaviour and is strictly safer than a wrong open.
	if file.Version != flaggedCacheVersion {
		return nil, time.Time{}, false
	}
	// ReadAt alone decides whether a cache exists. An absent or empty Rows is a
	// real answer — a predicate that found nothing eligible — so rejecting it here
	// would cost exactly the dead tick this file exists to remove.
	if file.ReadAt.IsZero() {
		return nil, time.Time{}, false
	}
	return fromCacheRows(file.Rows), file.ReadAt, true
}

// saveFlaggedCache writes the row set through a temp file and a rename, so a
// crash cannot leave a half-written body that the next start would refuse.
//
// The write is best effort: the caller logs a failure and keeps ticking on the
// in-process cache, because a read-only state directory must not cost a tick.
func saveFlaggedCache(
	ctx context.Context, stateDir string, rows []FlaggedRow, readAt time.Time,
) error {
	if stateDir == "" {
		return nil
	}
	if err := os.MkdirAll(stateDir, 0o700); err != nil {
		return errors.Wrapf(ctx, err, "create flagged cache dir %s failed", stateDir)
	}
	body, err := json.Marshal(flaggedCacheFile{Version: flaggedCacheVersion, ReadAt: readAt, Rows: toCacheRows(rows)})
	if err != nil {
		return errors.Wrapf(ctx, err, "encode flagged cache failed")
	}
	tmp, err := os.CreateTemp(stateDir, "*.json.tmp")
	if err != nil {
		return errors.Wrapf(ctx, err, "create flagged cache temp file failed")
	}
	tmpName := tmp.Name()
	// A successful rename removes the temp name, so this only cleans up a failed
	// write.
	defer func() { _ = os.Remove(tmpName) }()
	if _, err := tmp.Write(body); err != nil {
		_ = tmp.Close()
		return errors.Wrapf(ctx, err, "write flagged cache temp file failed")
	}
	if err := tmp.Close(); err != nil {
		return errors.Wrapf(ctx, err, "close flagged cache temp file failed")
	}
	if err := os.Rename(tmpName, flaggedCachePath(stateDir)); err != nil {
		return errors.Wrapf(ctx, err, "rename flagged cache failed")
	}
	return nil
}
