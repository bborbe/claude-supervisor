// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

// Package notifygate is the Go port of `scripts/notify-gate.py` — the layer that publishes a
// manager sweep's ACTION gates to the notification core, with cadence de-dup.
//
// Slice (a) is the **pure cadence half**: the gate identity, the per-layer ledger, the
// re-raise rule and the ownership-scoped prune. It opens no socket and reads no store, so the
// part that decides *whether the operator is notified at all* is assertable without a
// network. The store join (slice b) and the delivery (slice c) are not ported yet, and the
// script stays until they are.
//
// Why the cadence is not a nicety: the manager loop re-invokes every ~15 min (fleet) and
// ~5 min (worker), so an unbounded re-raise would put one open gate on the phone roughly 96
// times a day — the noise the TTS gate exists to prevent, moved to a louder channel.
package notifygate

import (
	"context"
	"strings"
	"time"

	"github.com/bborbe/errors"
)

// MaxDeliveries caps one gate identity at three notifications.
const MaxDeliveries = 3

// ReRaiseAfterSeconds is the re-raise schedule, measured from the FIRST raise rather than the
// last. A decided contract, not a per-install knob, so it is a constant and not config.
var ReRaiseAfterSeconds = []int{3600, 14400}

// StampLayout is the ledger's own timestamp format, `strftime("%Y-%m-%dT%H:%M:%SZ")`.
const StampLayout = "2006-01-02T15:04:05"

// Entry is one ledger record.
//
// ⚠️ **Field order is load-bearing.** The file is written with `sort_keys=True` on the Python
// side, which sorts keys *within* each entry too, so a Go struct that declared these in another
// order would write a different byte sequence for the same ledger. The order below is therefore
// alphabetical by JSON key — what `sort_keys=True` produces — not the order they mean anything
// in.
//
// ⚠️ **`LastDeliveryAt`, `Owner` and `Text` are written by the Python and read by nothing.**
// `publish_round` puts all three into every update it commits, so a writer that omitted them
// would silently drop fields a Python-written ledger already carries. Nothing reads them today,
// which is why their absence stayed invisible — but slice (d) is the writer, and a port that
// shrinks the record it writes is a behaviour change dressed as tidiness. `omitempty` on all
// three keeps a ledger written by an older Go build loadable.
type Entry struct {
	// Deliveries is how many times this gate identity has been published. Never below 1 in a
	// kept entry: `0` indexes ReRaiseAfterSeconds out of range.
	Deliveries int `json:"deliveries"`
	// EscalatedBy is the session that raised it. It namespaces the PRUNE — a layer holds many
	// managers, so "absent from my sweep" is a claim about this manager's gates only.
	EscalatedBy string `json:"escalatedBy,omitempty"`
	// FirstRaisedAt is the first raise, which every later re-raise is measured from.
	FirstRaisedAt string `json:"firstRaisedAt"`
	// LastDeliveryAt is when this identity was last published. Written, never read.
	LastDeliveryAt string `json:"lastDeliveryAt,omitempty"`
	// Owner is the gate's normalised owner at the time of the raise. Written, never read — and
	// deliberately NOT the ownership key: EscalatedBy is, because `owner` is documented as
	// "<session id or pane id>" and is unstable by construction.
	Owner string `json:"owner,omitempty"`
	// Text is the gate's normalised text at the time of the raise. Written, never read.
	Text string `json:"text,omitempty"`
}

// Normalise collapses whitespace so a re-rendered gate keeps one identity.
func Normalise(text string) string {
	return strings.Join(strings.Fields(text), " ")
}

// GateKey is the cadence identity: the owner and the normalised text, joined by the unit
// separator (which no rendered gate line carries).
//
// Safe to include `owner` here only because the ledger is PER LAYER: both halves are always
// compared within one view, so an owner that reads as a session id in one layer and a pane id
// in the other can never be compared against itself.
func GateKey(owner, text string) string {
	return Normalise(owner) + "\x1f" + Normalise(text)
}

// ParseTime reads a ledger stamp, which is UTC by construction.
func ParseTime(ctx context.Context, value string) (time.Time, error) {
	parsed, err := time.Parse(StampLayout+"Z", value)
	if err != nil {
		return time.Time{}, errors.Wrapf(ctx, err, "parse stamp %q", value)
	}
	return parsed.UTC(), nil
}

// FormatTime renders a stamp the way the Python did.
func FormatTime(moment time.Time) string {
	return moment.UTC().Format(StampLayout) + "Z"
}

// Decide reports whether this gate is due a delivery. `entry` is nil on first sight.
//
// A gate is due while it is under MaxDeliveries and its elapsed time has reached the step for
// the deliveries already made — `ReRaiseAfterSeconds[deliveries-1]`, so 1h after the first
// raise and 4h after the first raise again, not 4h after the second.
//
// ⚠️ An unparsable stamp is an ERROR, never a `false`: `false` is "not due", and a gate that
// silently stops being due is indistinguishable from a gate that cleared. LoadLedger drops
// such entries before they reach here, so this can only fire on a caller that built an Entry
// by hand.
func Decide(ctx context.Context, entry *Entry, now time.Time) (bool, error) {
	if entry == nil {
		return true, nil
	}
	if entry.Deliveries >= MaxDeliveries {
		return false, nil
	}
	if entry.Deliveries < 1 {
		return false, errors.Errorf(ctx, "deliveries %d is below 1, so there is no re-raise step", entry.Deliveries)
	}
	first, err := ParseTime(ctx, entry.FirstRaisedAt)
	if err != nil {
		return false, err
	}
	elapsed := now.Sub(first).Seconds()
	return elapsed >= float64(ReRaiseAfterSeconds[entry.Deliveries-1]), nil
}

// ValidEntry reports whether a decoded entry may be kept.
//
// A shape-malformed entry is dropped, not fatal: LoadLedger's contract is "never fatal", and
// that has to hold for entries that parse as JSON but carry the wrong shape. Dropping such an
// entry costs at most one re-notification.
func ValidEntry(ctx context.Context, entry Entry) bool {
	// A count below 1 indexes ReRaiseAfterSeconds out of range inside Decide.
	if entry.Deliveries < 1 {
		return false
	}
	_, err := ParseTime(ctx, entry.FirstRaisedAt)
	return err == nil
}
