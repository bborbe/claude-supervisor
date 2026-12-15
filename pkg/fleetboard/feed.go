// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package fleetboard

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"time"

	"github.com/golang/glog"
)

const (
	// PaneListTimeout is the budget for one `wezterm cli list`. The distribution is
	// bimodal — a quiet mux answers in well under a second, a contended one in tens
	// of seconds (observed max 88.78 s) — so a short budget reads a healthy mux as
	// dead.
	PaneListTimeout = 120 * time.Second
	// PaneListRetryTimeout is the shorter budget for the single retry.
	PaneListRetryTimeout = 30 * time.Second
)

// PaneFailure is why a `wezterm cli list` read failed. The empty value means the
// read succeeded.
type PaneFailure string

const (
	// PaneFailTimeout means the mux is alive and slow.
	PaneFailTimeout PaneFailure = "timeout"
	// PaneFailUnreadable means the socket is not answering.
	PaneFailUnreadable PaneFailure = "unreadable"
)

// PaneFailures lists every failure value the reader can return.
type PaneFailures []PaneFailure

// AvailablePaneFailures is the closed set of PaneFailure values.
var AvailablePaneFailures = PaneFailures{PaneFailTimeout, PaneFailUnreadable}

// feedJSON is the on-disk / store shape, before reduction to FeedRecord. `pane` may
// be a string or a number, so it is decoded loosely.
type feedJSON struct {
	SessionID    string  `json:"session_id"`
	ItemID       string  `json:"item_id"`
	Type         string  `json:"type"`
	Kind         string  `json:"kind"`
	Detail       string  `json:"detail"`
	State        string  `json:"state"`
	Event        string  `json:"event"`
	Pane         any     `json:"pane"`
	TS           float64 `json:"ts"`
	StoreVouched bool    `json:"store_vouched"`
	Replayed     bool    `json:"replayed"`
}

func (j feedJSON) record() FeedRecord {
	return FeedRecord{
		SessionID:    j.SessionID,
		Pane:         paneString(j.Pane),
		Kind:         j.Kind,
		Detail:       j.Detail,
		State:        j.State,
		Event:        j.Event,
		TS:           j.TS,
		StoreVouched: j.StoreVouched,
		Replayed:     j.Replayed,
	}
}

func paneString(v any) string {
	if v == nil {
		return ""
	}
	return fmt.Sprint(v)
}

// LoadEvents folds each session's append-only event log into its currently-open
// items. An item is open exactly when its `item_id` has an `open` line and no
// matching `close`. `state` is reconstructed here so the downstream classification
// keeps working unchanged. A malformed line is skipped, not fatal: the hook appends
// while this reads, so a torn final line is expected.
func LoadEvents(stateDir string) []FeedRecord {
	paths, _ := filepath.Glob(filepath.Join(stateDir, "*.events.jsonl"))
	sort.Strings(paths)
	out := make([]FeedRecord, 0, len(paths))
	for _, p := range paths {
		out = append(out, loadOneEventLog(p)...)
	}
	return out
}

func loadOneEventLog(path string) []FeedRecord {
	// The path comes from a glob over the attention state dir, not from user input.
	data, err := os.ReadFile(path) //nolint:gosec // glob-derived path under the state dir
	if err != nil {
		return nil
	}
	opened, order, closed := foldEventLines(data)
	out := make([]FeedRecord, 0, len(order))
	for _, iid := range order {
		rec := opened[iid]
		rec.State = "open"
		if closed[iid] {
			rec.State = "answered"
		}
		// Replayed: these came from the event log, not the store — the flag a reader
		// uses to tell a live gate from a replayed one (who-needs-me's load_events
		// stamps it, and QuietSessionIDs keys StoreVouched on the inverse).
		rec.Replayed = true
		out = append(out, rec.record())
	}
	return out
}

// foldEventLines applies one session's append-only log: an `open` line carries the
// item, a `close` line carries only the item id it clears.
func foldEventLines(data []byte) (opened map[string]feedJSON, order []string, closed map[string]bool) {
	opened = map[string]feedJSON{}
	closed = map[string]bool{}
	for _, line := range splitLines(data) {
		if line == "" {
			continue
		}
		var r feedJSON
		if err := json.Unmarshal([]byte(line), &r); err != nil || r.ItemID == "" {
			continue
		}
		if r.Type != "open" {
			closed[r.ItemID] = true
			continue
		}
		if _, seen := opened[r.ItemID]; !seen {
			order = append(order, r.ItemID)
		}
		opened[r.ItemID] = r
	}
	return opened, order, closed
}

func splitLines(data []byte) []string {
	var out []string
	start := 0
	for i, b := range data {
		if b == '\n' {
			out = append(out, trimCR(string(data[start:i])))
			start = i + 1
		}
	}
	if start < len(data) {
		out = append(out, trimCR(string(data[start:])))
	}
	return out
}

func trimCR(s string) string {
	if len(s) > 0 && s[len(s)-1] == '\r' {
		return s[:len(s)-1]
	}
	return s
}

// Load returns attention records, minus this session's own.
//
// A session is never its own attention item: its gate is already in front of the
// operator in its own pane. The store (via `source`) is read first and the legacy
// `<sid>.<suffix>.json` snapshots second, so a stopped store does not empty the
// feed. A snapshot for a session the primary source already covers is a stale
// duplicate, not a second item.
func Load(suffix, stateDir, ownSession string, source func() []FeedRecord) []FeedRecord {
	out := []FeedRecord{}
	covered := map[string]bool{}
	if suffix == "needs" {
		// The store wins when it answers; the event log is the fallback that keeps a
		// stopped store from emptying the feed. A source that returns nothing is the
		// same case as no source — the store did not answer — and must not silently
		// drop the log's items (chunked review, 2026-12-14, chunk 6).
		primary := primaryRecords(stateDir, source)
		for _, rec := range primary {
			if ownSession != "" && rec.SessionID == ownSession {
				continue
			}
			covered[rec.SessionID] = true
			out = append(out, rec)
		}
	}
	return append(out, loadSnapshots(stateDir, suffix, ownSession, covered)...)
}

// primaryRecords returns the store's records when it ANSWERED, else the event log.
//
// The test is `!= nil`, not `len > 0`: a healthy store with zero open items is an
// answer, and replaying the event log on it would resurrect gates the store already
// resolved — the Python's needs_source only falls back when store_items() raises.
func primaryRecords(stateDir string, source func() []FeedRecord) []FeedRecord {
	if source != nil {
		if fromSource := source(); fromSource != nil {
			return fromSource
		}
	}
	return LoadEvents(stateDir)
}

// loadSnapshots merges the legacy `<sid>.<suffix>.json` snapshots.
func loadSnapshots(stateDir, suffix, ownSession string, covered map[string]bool) []FeedRecord {
	paths, _ := filepath.Glob(filepath.Join(stateDir, "*."+suffix+".json"))
	sort.Strings(paths)
	var out []FeedRecord
	for _, p := range paths {
		data, err := os.ReadFile(p) //nolint:gosec // glob-derived path under the state dir
		if err != nil {
			continue
		}
		var j feedJSON
		if err := json.Unmarshal(data, &j); err != nil {
			continue
		}
		if ownSession != "" && j.SessionID == ownSession {
			continue
		}
		if covered[j.SessionID] {
			continue
		}
		out = append(out, j.record())
	}
	return out
}

// WeztermPanes returns the live panes (pane id -> title), or a failure reason when the
// query failed.
//
// A failed read is a non-nil failure string, never an empty map: a timeout means the
// mux is alive and slow, an unreadable socket means it is not answering, and the two
// want different words. The retry uses the shorter budget, because a read that has
// already burned the full one is unlikely to need another.
func WeztermPanes(ctx context.Context) (map[string]string, PaneFailure) {
	failure := PaneFailUnreadable
	for _, budget := range []time.Duration{PaneListTimeout, PaneListRetryTimeout} {
		panes, kind := weztermPanesOnce(ctx, budget)
		if kind == "" {
			return panes, ""
		}
		failure = kind
		// Only a timeout is worth a second attempt; a deterministic failure — a
		// missing binary, a permission error — cannot be helped by one.
		if kind != PaneFailTimeout {
			break
		}
	}
	return nil, failure
}

// weztermPanesOnce makes one `wezterm cli list` attempt inside budget.
//
// ⚠️ **The timeout test is the CONTEXT, not the error.** `exec.CommandContext`
// kills the child on its deadline and `Output()` then reports `*exec.ExitError`
// ("signal: killed"), never `context.DeadlineExceeded` — so testing the error made
// this branch unreachable, sent a slow mux down the deterministic `unreadable`
// path, and skipped the 30 s retry. That was a parity break with the Python
// (`subprocess.TimeoutExpired`) and with `pkg/sweepgate/panefor.go`, which reads
// `runCtx.Err()` for exactly this reason. Chunked review, 2026-12-13, chunk 5.
//
// The check runs BEFORE the deferred cancel, so our own deadline is still the
// context's cause; a cancelled parent is not the mux being slow, and reporting it
// as such would send the operator to restart a healthy GUI.
func weztermPanesOnce(ctx context.Context, budget time.Duration) (map[string]string, PaneFailure) {
	cctx, cancel := context.WithTimeout(ctx, budget)
	defer cancel()
	// One audit line per boundary call, success or failure — the rule
	// go-logging/external-call-logs-response. glog writes to its own sink, not
	// stderr, so this adds nothing to the board's byte-identical stderr.
	start := time.Now()
	out, err := exec.CommandContext(cctx, "wezterm", "cli", "list", "--format", "json").Output()
	if err != nil {
		glog.V(2).Infof("exec wezterm cli list elapsed_ms=%d err=%v", time.Since(start).Milliseconds(), err)
		return nil, paneFailureFor(cctx.Err())
	}
	glog.V(2).Infof("exec wezterm cli list bytes=%d elapsed_ms=%d", len(out), time.Since(start).Milliseconds())
	panes, ok := parsePaneList(out)
	if !ok {
		return nil, PaneFailUnreadable
	}
	return panes, ""
}

// paneFailureFor classifies one attempt from the CONTEXT's error.
//
// Passing the exec error here is the defect this function exists to prevent:
// `exec.CommandContext` kills the child on its deadline, so `Output()` reports
// `*exec.ExitError` and the timeout branch never fires. Only our own deadline is a
// timeout; everything else — a missing binary, a permission error, a cancelled
// parent — is deterministic.
func paneFailureFor(ctxErr error) PaneFailure {
	if errors.Is(ctxErr, context.DeadlineExceeded) {
		return PaneFailTimeout
	}
	return PaneFailUnreadable
}

// parsePaneList reads pane id -> title. The TITLE is kept because the exit-record
// check joins a manager's registry name to its pane by title (exitrecord.ResolvePane)
// — a map of ids alone makes every manager unresolvable there (chunked review,
// 2026-12-15).
func parsePaneList(out []byte) (map[string]string, bool) {
	var recs []struct {
		PaneID *int   `json:"pane_id"`
		Title  string `json:"title"`
	}
	if err := json.Unmarshal(out, &recs); err != nil {
		return nil, false
	}
	panes := make(map[string]string, len(recs))
	for _, r := range recs {
		if r.PaneID == nil {
			return nil, false
		}
		panes[strconv.Itoa(*r.PaneID)] = r.Title
	}
	return panes, true
}
