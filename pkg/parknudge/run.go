// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package parknudge

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/bborbe/errors"
)

// Exit codes, matching the Python's contract.
const (
	// ExitOK is 0 ok, with or without nudges.
	ExitOK = 0
	// ExitUnknown is 2 unreadable input, threshold, gate or ledger. A reading that
	// could not be taken is never reported as zero.
	ExitUnknown = 2
)

// Reading is the `session-activity.py --json` payload.
type Reading struct {
	Sessions []Row `json:"sessions"`
}

// Result is one run's outcome.
type Result struct {
	Nudges   []Nudge
	Stats    Stats
	Live     int
	LimitMin int
}

// ParseReading decodes the activity reading.
//
// A reading that cannot be parsed is an error, never an empty session list: an
// unread fleet must not be reported as a clean one.
func ParseReading(ctx context.Context, data []byte) ([]Row, error) {
	reading := Reading{}
	if err := json.Unmarshal(data, &reading); err != nil {
		return nil, errors.Wrapf(ctx, err, "activity reading unreadable")
	}
	if reading.Sessions == nil {
		return nil, errors.Errorf(ctx, "`sessions` is not a list")
	}
	return reading.Sessions, nil
}

// Run reads the ledger, decides, and writes the ledger back unless dryRun is set.
//
// The evaluate-and-write pair runs inside the ledger lock so two concurrent ticks
// cannot both read "not yet nudged" and both send.
func Run(ctx context.Context, readingData []byte, opts Options, ledgerPath string, dryRun bool) (Result, error) {
	rows, err := ParseReading(ctx, readingData)
	if err != nil {
		return Result{}, err
	}
	res := Result{LimitMin: opts.LimitSeconds / 60, Live: len(rows)}
	if lockErr := WithLedgerLock(ctx, ledgerPath, func(ctx context.Context) error {
		ledger, readErr := ReadLedger(ctx, readPathFor(ledgerPath))
		if readErr != nil {
			return readErr
		}
		nudges, next, stats, evalErr := Evaluate(ctx, rows, ledger, opts)
		if evalErr != nil {
			return evalErr
		}
		if !dryRun {
			if writeErr := WriteLedger(ctx, ledgerPath, next); writeErr != nil {
				return writeErr
			}
		}
		res.Nudges = nudges
		res.Stats = stats
		return nil
	}); lockErr != nil {
		return Result{}, lockErr
	}
	return res, nil
}

// readPathFor returns the file a run reads its ledger from.
//
// It is ledgerPath itself, except when ledgerPath is the default and no ledger
// exists there yet while the legacy `~/.claude/state` one does: a ledger written
// before the move still suppresses its nudges. The write still goes to
// ledgerPath, so the first tick after the move migrates the file.
func readPathFor(ledgerPath string) string {
	if ledgerPath == "" || ledgerPath != DefaultLedgerPath() {
		return ledgerPath
	}
	if _, err := os.Stat(ledgerPath); !os.IsNotExist(err) {
		return ledgerPath
	}
	legacy := LegacyLedgerPath()
	if legacy == "" {
		return ledgerPath
	}
	if _, err := os.Stat(legacy); err != nil {
		return ledgerPath
	}
	return legacy
}

// SummaryLine renders the one summary line the round's parser reads.
//
// Every gate count is present even when zero: a zero from a round that saw no
// manager cannot be told from a round where the gate fired, and the two are
// different readings.
func SummaryLine(res Result) string {
	var b strings.Builder
	fmt.Fprintf(&b, "park-nudge: %d nudged · %d suppressed · ", len(res.Nudges), res.Stats.Suppressed)
	fmt.Fprintf(&b, "%d within %dm · %d watching · ", res.Stats.Within, res.LimitMin, res.Stats.Watching)
	fmt.Fprintf(&b, "%d live · %d manager-skipped · ", res.Live, res.Stats.Manager)
	fmt.Fprintf(&b, "%d park-event-skipped · ", res.Stats.ParkEvent)
	fmt.Fprintf(&b, "%d status-skipped · %d unanchored-skipped · ", res.Stats.StatusSkipped, res.Stats.Unanchored)
	fmt.Fprintf(&b, "%d anchor-unknown", res.Stats.AnchorUnknown)
	return b.String()
}

// NudgeLine renders one `NUDGE` line.
//
// The `quiet` field name is kept for compatibility with the round's parser even
// though the number is the watching-state duration, not transcript silence.
func NudgeLine(n Nudge) string {
	return fmt.Sprintf("NUDGE %s quiet %dm (%s) :: %s", n.SID, n.QuietMin, n.Name, n.Message)
}

// RenderText writes one NUDGE line per nudge, then exactly one summary line.
func RenderText(ctx context.Context, w io.Writer, res Result) error {
	for _, n := range res.Nudges {
		if _, err := fmt.Fprintln(w, NudgeLine(n)); err != nil {
			return errors.Wrapf(ctx, err, "write nudge line failed")
		}
	}
	_, err := fmt.Fprintln(w, SummaryLine(res))
	return err
}

// nudgeJSON is one nudge as the `--json` object renders it.
type nudgeJSON struct {
	SID      string `json:"sid"`
	Name     string `json:"name"`
	QuietMin int    `json:"quiet_min"`
	Message  string `json:"message"`
}

// statsJSON is the stats half of the `--json` object.
type statsJSON struct {
	Watching      int            `json:"watching"`
	Over          int            `json:"over"`
	Suppressed    int            `json:"suppressed"`
	Within        int            `json:"within"`
	Manager       int            `json:"manager"`
	ManagerRows   []ManagerRow   `json:"manager_rows"`
	StatusSkipped int            `json:"status_skipped"`
	Unanchored    int            `json:"unanchored"`
	AnchorUnknown int            `json:"anchor_unknown"`
	ParkEvent     int            `json:"park_event"`
	ParkEventRows []ParkEventRow `json:"park_event_rows"`
}

// resultJSON is the whole `--json` object.
//
// ⚠️ The stats fields are EMBEDDED, not nested under a `stats` key: the reference
// prints `dict(threshold_min=…, nudges=…, summary=…, **stats)`, which flattens
// every stat to the top level. A nested `"stats"` object is a shape no consumer
// of the reference's output expects.
type resultJSON struct {
	ThresholdMin int         `json:"threshold_min"`
	Nudges       []nudgeJSON `json:"nudges"`
	Summary      string      `json:"summary"`
	statsJSON
}

// RenderJSON writes the `--json` object.
func RenderJSON(ctx context.Context, w io.Writer, res Result) error {
	body := resultJSON{
		ThresholdMin: res.LimitMin,
		Nudges:       []nudgeJSON{},
		Summary:      SummaryLine(res),
		statsJSON: statsJSON{
			Watching:      res.Stats.Watching,
			Over:          res.Stats.Over,
			Suppressed:    res.Stats.Suppressed,
			Within:        res.Stats.Within,
			Manager:       res.Stats.Manager,
			ManagerRows:   res.Stats.ManagerRows,
			StatusSkipped: res.Stats.StatusSkipped,
			Unanchored:    res.Stats.Unanchored,
			AnchorUnknown: res.Stats.AnchorUnknown,
			ParkEvent:     res.Stats.ParkEvent,
			ParkEventRows: res.Stats.ParkEventRows,
		},
	}
	if body.ManagerRows == nil {
		body.ManagerRows = []ManagerRow{}
	}
	if body.ParkEventRows == nil {
		body.ParkEventRows = []ParkEventRow{}
	}
	for _, n := range res.Nudges {
		body.Nudges = append(body.Nudges, nudgeJSON{
			SID: n.SID, Name: n.Name, QuietMin: n.QuietMin, Message: n.Message,
		})
	}
	enc := json.NewEncoder(w)
	enc.SetIndent("", " ")
	if err := enc.Encode(body); err != nil {
		return errors.Wrapf(ctx, err, "write json failed")
	}
	return nil
}
