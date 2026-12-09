// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"fmt"
	"math"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
)

// This file ports `manager-liveness.py`'s period estimator: `parse_arm_lines`,
// `read_arm_pairs`, `declared_interval`, `median`, `percentile`,
// `period_floor_applies`, the high-water mark, and `observed_period` itself.
//
// It is the input to every limit the classifier computes, and it carries four
// separate corrections, each tied to a measured incident. None of them may be
// dropped in the port:
//
//   - the MEDIAN alone fires on every ordinary slow tick (5.02 events/manager-day
//     against the 2x rule's 1.35);
//   - the UNCAPPED p90 keeps one historic stop in the window for ever (~13x the
//     median);
//   - TAIL beats in the population make it bimodal and put the cap below the very
//     gap it has to cover — a false STALE on every quiet round;
//   - an IDLE GAP in the ring measures the idle, not the cadence (period 23997 s
//     from a 17 h gap).
const (
	// ArmsKeep is how many re-arm rows the ring retains.
	ArmsKeep = 12
	// PeriodCap bounds the p90 estimate against the median.
	PeriodCap = 2.5
	// IdleGapSeconds is the absolute break above which a span is an idle gap, not a
	// round cadence. Two hours is unambiguous — no round cadence in this fleet is
	// near it, and every genuine idle gap is far past it.
	IdleGapSeconds = 7200.0
	// FleetMedianCap bounds the fleet subject's high-water mark, in multiples of the
	// median. Deliberately tighter than PeriodCap: the goal tier's detection bound is
	// two observed periods, and 2.5x would let one historic stop breach it.
	FleetMedianCap = 2.0
)

// ArmBeat is one row of a `<slug>.arms` ring.
type ArmBeat struct {
	// Epoch is when the beat was written.
	Epoch float64
	// Interval is the declared interval recorded on that beat, nil when the row is
	// a LEGACY single-column write. A guessed value would either floor a subject
	// that never lengthened its interval or hide a real lapse.
	Interval *int
	// Tail marks the round's CLOSING write. A tail beat's gap is intra-round and
	// must stay out of the period population.
	Tail bool
}

// armSpan is one gap and the interval recorded on the arm that started it.
type armSpan struct {
	// Gap is the seconds between two consecutive head beats.
	Gap float64
	// Interval is the starting beat's recorded interval, nil when legacy.
	Interval *int
}

// ParseArmLines reads a `<slug>.arms` ring.
//
// Three formats are on disk and all keep working: the original single column, the
// `<epoch> <interval>` written since per-arm recording, and `<epoch> <interval> tail`
// written by the round's closing beat before the marker moved to `<slug>.tail`. That
// third column is READ-ONLY legacy — `arm()` no longer writes it, because a
// pre-upgrade session rebuilds the ring from two-tuples and erases it.
func ParseArmLines(text string) []ArmBeat {
	beats := []ArmBeat{}
	for _, line := range strings.Split(text, "\n") {
		parts := strings.Fields(line)
		if len(parts) == 0 {
			continue
		}
		epoch, err := strconv.ParseFloat(parts[0], 64)
		if err != nil {
			continue
		}
		beat := ArmBeat{Epoch: epoch}
		if len(parts) > 1 {
			// The reference parses `int(float(parts[1]))`, so `900.0` is 900.
			if value, convErr := strconv.ParseFloat(parts[1], 64); convErr == nil {
				asInt := int(value)
				beat.Interval = &asInt
			}
		}
		beat.Tail = len(parts) > 2 && parts[2] == "tail"
		beats = append(beats, beat)
	}
	return beats
}

// ReadArmPairs reads the ring and applies the tail marker from its own store.
//
// ⚠️ The tail marker lives in `<slug>.tail`, NOT in a third column of the ring: a
// session still running a pre-upgrade copy rebuilds the ring from two-tuples and
// erases a column marker on every arm it takes. A third column is still honoured
// when present, because dropping it would turn every legacy tail beat into a head,
// collapse the median, and manufacture the false STALE the marker exists to prevent.
func ReadArmPairs(stateDir, slug string) []ArmBeat {
	path, _ := ResolveRecord(stateDir, slug, "arms")
	raw, err := os.ReadFile(path)
	if err != nil {
		return []ArmBeat{}
	}
	stored := readTailEpochs(stateDir, slug)
	beats := ParseArmLines(string(raw))
	for i := range beats {
		if !beats[i].Tail {
			// `f"{epoch:.0f}"` rounds to the nearest integer.
			beats[i].Tail = stored[strconv.FormatFloat(beats[i].Epoch, 'f', 0, 64)]
		}
	}
	return beats
}

// readTailEpochs reads the tail-marker store, one epoch key per line.
func readTailEpochs(stateDir, slug string) map[string]bool {
	raw, err := os.ReadFile(filepath.Join(stateDir, slug+".tail"))
	if err != nil {
		return map[string]bool{}
	}
	out := map[string]bool{}
	for _, line := range strings.Split(string(raw), "\n") {
		if trimmed := strings.TrimSpace(line); trimmed != "" {
			out[trimmed] = true
		}
	}
	return out
}

// DeclaredInterval is the interval the manager last reported to `--arm`.
func DeclaredInterval(stateDir, slug string) (int, bool) {
	path, _ := ResolveRecord(stateDir, slug, "cadence")
	raw, err := os.ReadFile(path)
	if err != nil {
		return 0, false
	}
	value, convErr := strconv.Atoi(strings.TrimSpace(string(raw)))
	if convErr != nil {
		return 0, false
	}
	return value, true
}

// medianOf is the TRUE median of an already-sorted slice.
//
// ⚠️ `xs[len/2]` is the UPPER median on an even count, and that is not cosmetic: it
// is what PeriodCap is measured against, so a subject with 10 gaps got a cap 2.5x an
// over-estimate — measured 2026-10-20, one limit came out at 4478 s against a 3590 s
// cap.
func medianOf(xs []float64) float64 {
	n := len(xs)
	if n == 0 {
		return 0
	}
	mid := n / 2
	if n%2 == 1 {
		return xs[mid]
	}
	return (xs[mid-1] + xs[mid]) / 2
}

// percentileOf is the linear-interpolated percentile over an already-sorted slice.
func percentileOf(xs []float64, p float64) float64 {
	if len(xs) == 0 {
		return 0
	}
	k := float64(len(xs)-1) * p
	lo := int(k)
	hi := lo + 1
	if hi > len(xs)-1 {
		hi = len(xs) - 1
	}
	return xs[lo] + (xs[hi]-xs[lo])*(k-float64(lo))
}

// periodFloorApplies reports whether the CONDITIONAL FLOOR applies to this window.
//
// It needs both a RISE and the absence of a DISPROOF. Without the rise test the floor
// would lift a subject that declares 3600 and really ticks at ~900 from a 1740 s limit
// to 3780 s and hide its lapse for an hour. Without the disproof test a rise followed
// by a manager that keeps ticking at the old cadence would stay floored for the eleven
// ticks it takes the old gaps to age out.
func periodFloorApplies(spans []armSpan, declared int) bool {
	recordedRise := false
	for _, span := range spans {
		if span.Interval != nil && *span.Interval < declared {
			recordedRise = true
			break
		}
	}
	gaps := make([]float64, 0, len(spans))
	for _, span := range spans {
		gaps = append(gaps, span.Gap)
	}
	sort.Float64s(gaps)
	gapRise := percentileOf(gaps, 0.75) >= float64(declared)/2
	if !recordedRise && !gapRise {
		return false
	}
	for _, span := range spans {
		if span.Interval != nil && *span.Interval == declared && span.Gap < float64(declared)/2 {
			return false
		}
	}
	return true
}

// readHighWater is the persisted mark for a subject, or 0 when unusable.
//
// ⚠️ There is deliberately NO expiry timer. An earlier version expired the mark by
// mtime, and because the file is only rewritten when the mark grows, a stable mark
// aged out while still in use — the bound then dropped back to the p90 shortly after
// the ring rolled. Decay is the median cap applied on every read instead.
func readHighWater(stateDir, slug string) float64 {
	raw, err := os.ReadFile(filepath.Join(stateDir, slug+".hwm"))
	if err != nil {
		return 0
	}
	value, convErr := strconv.ParseFloat(strings.TrimSpace(string(raw)), 64)
	if convErr != nil || math.IsNaN(value) || math.IsInf(value, 0) || value <= 0 {
		return 0
	}
	return value
}

// writeHighWater persists a mark beside the ring so it outlives the ring's roll.
// A failure to persist is swallowed: an unwritable state dir must degrade to today's
// behaviour, never break a liveness read.
func writeHighWater(stateDir, slug string, seconds float64) {
	_ = writeAtomic(stateDir, slug+".hwm", fmt.Sprintf("%d\n", int64(seconds)))
}

// ObservedPeriod is the p90 ROUND-to-round gap, capped at PeriodCap x the median,
// or (0, false) without history.
//
// Heads only: a tail beat is the same round's closing write, so its gap is intra-round
// and stays out of the population entirely. A ring with too few heads returns false
// rather than falling back to the mixed population — "no observed cadence" makes every
// caller use the declared interval plus slack, which is the safe direction.
//
//nolint:gocognit // mirrors observed_period's four corrections; each has its own spec
func ObservedPeriod(stateDir, slug string) (float64, bool) {
	pairs := ReadArmPairs(stateDir, slug)
	if len(pairs) > ArmsKeep {
		pairs = pairs[len(pairs)-ArmsKeep:]
	}
	heads := make([]ArmBeat, 0, len(pairs))
	for _, beat := range pairs {
		if !beat.Tail {
			heads = append(heads, beat)
		}
	}
	if len(heads) < 4 {
		return 0, false
	}
	spans := spansOf(heads)
	if len(spans) < 3 {
		return 0, false
	}
	gaps := sortedGaps(spans)
	p90 := percentileOf(gaps, 0.90)
	med := medianOf(gaps)

	// ⚠️ A ring that straddles an idle gap measures the IDLE. Cut it at its last break
	// and measure only the gap-free tail. A tail too short to measure keeps the old
	// capped reading rather than returning false: false would move every caller onto
	// the declared interval, a bigger change than the gap it corrects for.
	lastBreak := -1
	for i, span := range spans {
		if span.Gap > IdleGapSeconds {
			lastBreak = i
		}
	}
	if lastBreak >= 0 {
		if tail := spans[lastBreak+1:]; len(tail) >= 3 {
			spans = tail
			gaps = sortedGaps(spans)
			p90 = percentileOf(gaps, 0.90)
			med = medianOf(gaps)
		}
	}

	declared, hasDeclared := DeclaredInterval(stateDir, slug)
	fleet := strings.HasPrefix(slug, "fleet--")

	var period float64
	if fleet {
		period = fleetPeriod(stateDir, slug, spans, gaps, med, p90)
	} else {
		period = p90
	}

	if hasDeclared && periodFloorApplies(spans, declared) {
		capBase := float64(declared)
		if med > capBase {
			capBase = med
		}
		floorCap := PeriodCap * capBase
		if fleet {
			floorCap = FleetMedianCap * capBase
		}
		return math.Max(float64(declared), math.Min(period, floorCap)), true
	}
	medianCap := PeriodCap * med
	if fleet {
		medianCap = FleetMedianCap * med
	}
	return math.Min(period, medianCap), true
}

// fleetPeriod is the fleet subject's branch: the MAXIMUM of its ring and its
// persisted high-water mark.
//
// ⚠️ The p90 is the wrong statistic for the fleet, because the round's own duration
// sits in the tail the p90 discards BY CONSTRUCTION — an arm gap is start-to-start, so
// a healthy long round reads STALE. Measured 2026-11-18: one round ran 1355 s
// start-to-start against a 1157 s limit.
func fleetPeriod(
	stateDir, slug string,
	spans []armSpan,
	gaps []float64,
	med, p90 float64,
) float64 {
	// ⚠️ Seed only from a population with NO idle gap in it: seeding from an outage
	// would pin the limit at the cap for ever.
	clean := true
	for _, span := range spans {
		if span.Gap > IdleGapSeconds {
			clean = false
			break
		}
	}
	ringMax := 0.0
	if clean && len(gaps) > 0 {
		ringMax = gaps[len(gaps)-1]
	}
	mark := readHighWater(stateDir, slug)
	seed := 0.0
	if ringMax > 0 {
		seed = math.Min(ringMax, FleetMedianCap*med)
	}
	if seed > mark {
		writeHighWater(stateDir, slug, seed)
		mark = seed
	}
	if period := math.Max(mark, ringMax); period > 0 {
		return period
	}
	return p90
}

// spansOf turns consecutive head beats into gaps.
func spansOf(heads []ArmBeat) []armSpan {
	spans := make([]armSpan, 0, len(heads)-1)
	for i := 0; i+1 < len(heads); i++ {
		spans = append(spans, armSpan{
			Gap:      heads[i+1].Epoch - heads[i].Epoch,
			Interval: heads[i].Interval,
		})
	}
	return spans
}

// sortedGaps returns the spans' gaps, sorted ascending.
func sortedGaps(spans []armSpan) []float64 {
	gaps := make([]float64, 0, len(spans))
	for _, span := range spans {
		gaps = append(gaps, span.Gap)
	}
	sort.Float64s(gaps)
	return gaps
}

// ResolveRecord is `resolve(s, ext)`: the prefixed record, else its pre-split twin.
//
// Records written before the goal/topic split live under the bare base name. A reader
// that looks only at the prefixed path reports that subject INVALID — a probe failure
// rather than the lapse (or deliberate stand-down) the record actually describes.
//
// The prefixed path is returned when neither exists, so the caller's read fails the
// same way and can tell "no record at all" from "unreadable".
func ResolveRecord(stateDir, slug, ext string) (string, bool) {
	prefixed := filepath.Join(stateDir, slug+"."+ext)
	if _, err := os.Stat(prefixed); err == nil {
		return prefixed, false
	}
	if idx := strings.Index(slug, "--"); idx >= 0 {
		legacy := filepath.Join(stateDir, slug[idx+2:]+"."+ext)
		if _, err := os.Stat(legacy); err == nil {
			return legacy, true
		}
	}
	return prefixed, false
}
