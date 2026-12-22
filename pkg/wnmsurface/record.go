// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

// Package wnmsurface ports the functions the Python board script calls directly
// from `scripts/who-needs-me.py`.
//
// This is a different dependency from the eight `_load(...)` reader modules those
// two scripts share: fleet-board does not merely import who-needs-me, it calls nine
// of its functions. Each symbol here answers the same question as its Python
// counterpart and is proved against goldens captured from that counterpart, never
// from Go output. The capture harness itself (`testdata/wnmsurface/capture.py`)
// lands with the `WeztermPanes` chunk, because it reads that chunk's committed
// pane list listing.
package wnmsurface

import (
	"encoding/json"
	"fmt"

	"github.com/bborbe/claude-supervisor/pkg/closerstatus"
)

// Record is one attention row, in the shape who-needs-me classifies.
//
// The field set is the union the surface reads, not a faithful copy of any one
// writer's payload: the hook, the event log and the store each emit a subset, and
// every predicate treats an absent field as its zero value. That is deliberate —
// the Python uses `.get(...)` throughout, so a row from the log fallback and a row
// from the store classify through the same code.
type Record struct {
	SessionID string `json:"session_id"`
	// Pane is the owning pane id as text. "" means the row owns no pane — a
	// headless worker by construction — which is why IsLive exempts a
	// store-vouched row carrying it.
	Pane         string `json:"pane"`
	StoreVouched bool   `json:"store_vouched"`
	Kind         string `json:"kind"`
	State        string `json:"state"`
	Detail       string `json:"detail"`
	// Event names the writer. "Stop" marks a rendered closer panel rather than a
	// parked gate; anything else is a real tool call waiting.
	Event string `json:"event"`
	// ItemID is the attention store's own identifier. An event-log row carries it
	// so an `open` line and its `close` line can be folded into one record.
	ItemID string `json:"item_id"`
	// Replayed marks a row sourced from the event-log fallback rather than the
	// store — the log is not liveness-filtered, so a consumer must not treat it as
	// the store's own verdict.
	Replayed bool `json:"replayed"`
	// TS is the row's own timestamp, used only for ordering. It is a float
	// because that is what the reference produces: `_parse_ts` returns
	// `datetime.timestamp()`, and `_transcript_mtime` returns
	// `os.path.getmtime` — an int64 field would fail to decode every real row.
	TS float64 `json:"ts"`
	// Cwd is the session's working directory as the event carried it, "" when
	// absent. `name_of()` renders its basename when the pane is gone.
	Cwd string `json:"cwd"`
	// SessionName is the name the watcher's enrichment record carried, "" when
	// absent. `name_of()` falls back to it when the registry cannot speak for the
	// session.
	SessionName string `json:"session_name"`
}

// UnmarshalJSON decodes a row the way the reference reads one.
//
// Two fields are wider than their Go types suggest, and both would fail on real
// data if decoded naively:
//
//   - `pane` is stringified by the Python — every reader does
//     `str(rec.get("pane"))` — so a numeric pane id or a pane object must not
//     abort the decode. This accepts a string, a number, or an object carrying
//     `pane_id`, and renders each the way `str(...)` would.
//   - `ts` is epoch seconds as a float (see TS), so it is decoded into float64
//     rather than an integer.
func (r *Record) UnmarshalJSON(data []byte) error {
	type plain Record
	var raw struct {
		plain
		Pane json.RawMessage `json:"pane"`
	}
	raw.plain = plain(*r)
	if err := json.Unmarshal(data, &raw); err != nil {
		return err
	}
	pane, err := stringifyPane(raw.Pane)
	if err != nil {
		return err
	}
	*r = Record(raw.plain)
	r.Pane = pane
	return nil
}

// stringifyPane renders a `pane` value the way Python's `str()` does for the
// shapes the writers emit. An absent or null value is "", which IsLive reads as
// "this row owns no pane".
func stringifyPane(raw json.RawMessage) (string, error) {
	if len(raw) == 0 || string(raw) == "null" {
		return "", nil
	}
	var text string
	if err := json.Unmarshal(raw, &text); err == nil {
		return text, nil
	}
	var number json.Number
	if err := json.Unmarshal(raw, &number); err == nil {
		return number.String(), nil
	}
	var object map[string]interface{}
	if err := json.Unmarshal(raw, &object); err == nil {
		if id, ok := object["pane_id"]; ok {
			return fmt.Sprint(id), nil
		}
	}
	return "", nil
}

// Config carries the roots the surface reads.
//
// Injected rather than read from the environment at the point of use: a caller that
// silently depends on PROJECTS_DIR or a home directory is the defect this type
// removes, and a test can then point the whole surface at a fixture tree without
// touching global state.
type Config struct {
	// ProjectsDir holds `<encoded-cwd>/<session-id>.jsonl` transcripts.
	ProjectsDir string
	// ObsidianRoot holds one directory per vault.
	ObsidianRoot string
	// TaskStatusFetcher reads the vault-api task projection the closer lookup
	// matches against. nil (or a read error) resolves every link to "not found",
	// which keeps the record an open gate rather than suppressing it.
	TaskStatusFetcher closerstatus.Fetcher
	// CloserCache memoises transcript closer reads per session within one run — the
	// reference's per-run `_BLOCKS_CACHE`, which keeps a 60k-record attention feed
	// from re-reading the same session's transcript once per record. nil disables
	// memoisation.
	CloserCache map[string]string
}

// Pane is one entry of the pane list.
type Pane struct {
	PaneID int    `json:"pane_id"`
	TabID  int    `json:"tab_id"`
	Title  string `json:"title"`
}
