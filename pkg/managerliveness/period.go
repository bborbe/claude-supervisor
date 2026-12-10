// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package managerliveness

import (
	"context"
	"math"
	"sort"
	"strings"
)

// median is the TRUE median of an already-sorted slice. The upper median on an
// even count is what `PeriodCap` is measured against, so it is not cosmetic.
func median(values []float64) float64 {
	count := len(values)
	mid := count / 2
	if count%2 == 1 {
		return values[mid]
	}
	return (values[mid-1] + values[mid]) / 2
}

// percentile is the linear-interpolated percentile of a sorted slice.
func percentile(values []float64, fraction float64) float64 {
	position := float64(len(values)-1) * fraction
	low := int(position)
	high := low + 1
	if high > len(values)-1 {
		high = len(values) - 1
	}
	return values[low] + (values[high]-values[low])*(position-float64(low))
}

type span struct {
	gap      float64
	interval *int
}

// periodFloorApplies is the CONDITIONAL FLOOR: a RISE (a gap armed under a
// shorter recorded interval, or a p75 gap that already reaches half the declared
// one) and the absence of a DISPROOF (a completed gap armed under the declared
// interval that came in under half of it).
func periodFloorApplies(spans []span, declared int) bool {
	recordedRise := false
	gaps := make([]float64, 0, len(spans))
	for _, item := range spans {
		if item.interval != nil && *item.interval < declared {
			recordedRise = true
		}
		gaps = append(gaps, item.gap)
	}
	sort.Float64s(gaps)
	gapRise := percentile(gaps, 0.75) >= float64(declared)/2
	if !recordedRise && !gapRise {
		return false
	}
	for _, item := range spans {
		if item.interval != nil && *item.interval == declared && item.gap < float64(declared)/2 {
			return false
		}
	}
	return true
}

// observedPeriod is the p90 ROUND-to-round gap, capped at PeriodCap x the
// median; ok is false without enough history.
//
// Head beats only: a tail beat is the same round's closing write, and counting
// it would make the population bimodal. A ring that straddles an idle gap
// measures the IDLE, not the cadence, so it is cut at its last break.
func (r *Runner) observedPeriod(ctx context.Context, s string) (float64, bool) {
	pairs := r.readArmPairs(s)
	if len(pairs) > ArmsKeep {
		pairs = pairs[len(pairs)-ArmsKeep:]
	}
	heads := make([]armLine, 0, len(pairs))
	for _, line := range pairs {
		if !line.tail {
			heads = append(heads, line)
		}
	}
	if len(heads) < 4 {
		return 0, false
	}
	spans := make([]span, 0, len(heads)-1)
	for index := 0; index+1 < len(heads); index++ {
		spans = append(spans, span{gap: heads[index+1].epoch - heads[index].epoch, interval: heads[index].interval})
	}
	if len(spans) < 3 {
		return 0, false
	}
	gaps := sortedGaps(spans)
	p90 := percentile(gaps, 0.90)
	med := median(gaps)
	lastBreak := -1
	for index, item := range spans {
		if item.gap > IdleGapSeconds {
			lastBreak = index
		}
	}
	if lastBreak >= 0 {
		if tail := spans[lastBreak+1:]; len(tail) >= 3 {
			spans = tail
			gaps = sortedGaps(spans)
			p90 = percentile(gaps, 0.90)
			med = median(gaps)
		}
	}
	declared, hasDeclared := r.declaredInterval(s)
	// FLEET ONLY: the p90 is the wrong statistic for the fleet subject — the
	// round's own duration sits in the tail it discards by construction. The fleet
	// takes the MAXIMUM of (its ring, its persisted high-water mark), capped at
	// 2 x median rather than PeriodCap.
	fleet := strings.HasPrefix(s, "fleet--")
	var period float64
	if fleet {
		clean := true
		for _, item := range spans {
			if item.gap > IdleGapSeconds {
				clean = false
			}
		}
		ringMax := 0.0
		if clean {
			ringMax = gaps[len(gaps)-1]
		}
		mark := r.readHighWater(s)
		seed := 0.0
		if ringMax != 0 {
			seed = math.Min(ringMax, 2.0*med)
		}
		if seed > mark {
			r.writeHighWater(ctx, s, seed)
			mark = seed
		}
		period = math.Max(mark, ringMax)
		if period == 0 {
			period = p90
		}
	} else {
		period = p90
	}
	if hasDeclared && declared != 0 && periodFloorApplies(spans, declared) {
		var floorCap float64
		if fleet {
			floorCap = 2.0 * math.Max(med, float64(declared))
		} else {
			floorCap = PeriodCap * math.Max(med, float64(declared))
		}
		return math.Max(float64(declared), math.Min(period, floorCap)), true
	}
	if fleet {
		return math.Min(period, 2.0*med), true
	}
	return math.Min(period, PeriodCap*med), true
}

func sortedGaps(spans []span) []float64 {
	gaps := make([]float64, 0, len(spans))
	for _, item := range spans {
		gaps = append(gaps, item.gap)
	}
	sort.Float64s(gaps)
	return gaps
}
