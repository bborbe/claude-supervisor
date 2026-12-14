// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package roundreadings

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
)

// ExitRefused is the exit code a refused verify returns.
const ExitRefused = 3

// Write renders the document to `path` atomically and returns the path written.
//
// The write goes to `<path>.tmp` and is renamed into place, so a reader never sees a
// half-written receipt — the sweep reader may run between two of this process's
// writes, and a truncated JSON file would read as a refused round.
func Write(path string, doc Document) (string, error) {
	if directory := filepath.Dir(path); directory != "" && directory != "." {
		if err := os.MkdirAll(directory, 0o750); err != nil {
			return "", err
		}
	}
	body, err := json.MarshalIndent(doc, "", "  ")
	if err != nil {
		return "", err
	}
	temporary := path + ".tmp"
	if err := os.WriteFile(temporary, append(body, '\n'), 0o600); err != nil {
		return "", err
	}
	if err := os.Rename(temporary, path); err != nil {
		return "", err
	}
	return path, nil
}

// Verify answers whether there is a readings file this tick can be read from.
//
// This is the sweep reader's refusal made mechanical. The reader must not degrade to
// `UNVERIFIED` when step 2 was skipped: an `UNVERIFIED` cell renders a table, and a
// table is what made a round read as a complete sweep. A named refusal with no table
// is the honest answer.
func Verify(subject, path string, interval, now float64) (int, string) {
	body, err := os.ReadFile(path)
	if err != nil {
		return ExitRefused, fmt.Sprintf("REFUSED: no readings for %s — %s does not exist",
			subject, path)
	}
	var decoded interface{}
	if err := json.Unmarshal(body, &decoded); err != nil {
		return ExitRefused, fmt.Sprintf("REFUSED: readings for %s are unreadable — %v",
			subject, err)
	}
	document, ok := decoded.(map[string]interface{})
	if !ok {
		return ExitRefused, fmt.Sprintf("REFUSED: readings for %s carry no recorded_at", subject)
	}
	recorded, ok := asNumber(document["recorded_at"])
	if !ok {
		return ExitRefused, fmt.Sprintf("REFUSED: readings for %s carry no recorded_at", subject)
	}

	// The round's own start is the authority when a receipt exists: readings taken
	// BEFORE the round opened belong to the previous round, and an age bound alone
	// cannot tell those apart from a fresh file on a slow tick.
	if started, found := RoundStartedAt(subject); found && recorded < started {
		return ExitRefused, fmt.Sprintf(
			"REFUSED: readings for %s predate this round's start (recorded %d, "+
				"round opened %d) — step 2 did not run this tick",
			subject, int(recorded), int(started))
	}
	if age := now - recorded; age > interval {
		return ExitRefused, fmt.Sprintf(
			"REFUSED: readings for %s are %ds old (limit %ds) — step 2 did not run this tick",
			subject, int(age), int(interval))
	}

	stamp := asString(document["recorded_at_iso"])
	if stamp == "" {
		stamp = fmt.Sprintf("%d", int(recorded))
	}
	return 0, fmt.Sprintf("OK: readings for %s recorded %s", subject, stamp)
}

// RoundStartedAt returns the receipt's `round_started_at`, or false when there is no
// readable receipt.
func RoundStartedAt(subject string) (float64, bool) {
	path := filepath.Join(ReceiptsDir(), Slug(subject)+".json")
	body, err := os.ReadFile(path)
	if err != nil {
		return 0, false
	}
	var decoded interface{}
	if err := json.Unmarshal(body, &decoded); err != nil {
		return 0, false
	}
	receipt, ok := decoded.(map[string]interface{})
	if !ok {
		return 0, false
	}
	return asNumber(receipt["round_started_at"])
}

// RoundHeadOpen reports whether the round's receipt window was opened by a head that ran
// THIS round, and returns that round's start.
//
// ⚠️ **A positive `round_started_at` is not enough, and reading it alone was a false
// green.** The receipt persists across rounds, so a manager that skips
// `manager-receipt.py --start` on any tick after its first still finds the PREVIOUS
// round's positive start — and a leg that accepted it would write a document claiming a
// window that this round never opened. Caught in review 2026-12-12 on the first cut of
// this guard, which checked only `started > 0`.
//
// The discriminator is the documented meaning of `--start`: it **clears `fields`**, and
// every leg records into `fields` as it produces its artifact. The readings leg runs
// before any `--record` of its own round, so at that moment `fields` is empty if and only
// if a head has run since the previous round wrote its legs. A non-empty map is therefore
// positive evidence that `--start` did NOT run this tick — no clock, no staleness guess.
//
// ⚠️ **The residual gap, stated rather than hidden:** a round that skipped `--start`
// immediately after a round that recorded nothing (an absorbed or gated tick) leaves
// `fields` empty too, and this check cannot see that. Closing it needs a round id the leg
// can compare against, which is a `--start` contract change and out of this guard's
// scope; `--check`'s tail still reports the skipped head in that case.
func RoundHeadOpen(subject string) (float64, bool) {
	path := filepath.Join(ReceiptsDir(), Slug(subject)+".json")
	body, err := os.ReadFile(path)
	if err != nil {
		return 0, false
	}
	var decoded interface{}
	if err := json.Unmarshal(body, &decoded); err != nil {
		return 0, false
	}
	receipt, ok := decoded.(map[string]interface{})
	if !ok {
		return 0, false
	}
	started, ok := asNumber(receipt["round_started_at"])
	if !ok || started <= 0 {
		return 0, false
	}
	if fields, present := receipt["fields"].(map[string]interface{}); present && len(fields) > 0 {
		return started, false
	}
	return started, true
}

// ClampInterval applies the loop's own 5-minute floor.
func ClampInterval(interval int) int {
	if interval < 300 {
		return 300
	}
	return interval
}
