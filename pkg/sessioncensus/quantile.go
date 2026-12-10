// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package sessioncensus

import (
	"math"
	"sort"
)

// Quantile returns the nearest-rank quantile of values. ok is false for an
// empty slice.
//
// It is nearest-rank, not interpolated, on purpose: a quantile over a dozen
// rows is a position, and an interpolated value would report a time-to-open no
// row ever had. The rank is sorted[min(len-1, max(0, ceil(q*len)-1))].
func Quantile(values []float64, q float64) (float64, bool) {
	if len(values) == 0 {
		return 0, false
	}
	sorted := make([]float64, len(values))
	copy(sorted, values)
	sort.Float64s(sorted)
	rank := int(math.Ceil(q*float64(len(sorted)))) - 1
	if rank < 0 {
		rank = 0
	}
	if rank > len(sorted)-1 {
		rank = len(sorted) - 1
	}
	return sorted[rank], true
}
