// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import "expvar"

// spawnCensusRuns counts census runs — one increment per census() call.
//
// The spawn-cap census decodes the whole spawn ledger on every run, and that cost
// is only comparable across fleets when quoted PER RUN: the same code allocates far
// more on a 30-child fleet than on a 10-child one, so an absolute MB figure cannot
// be compared between readings. This counter supplies the divisor — a profile's
// alloc_space for census divided by the runs that produced it — and is published at
// /debug/vars, loopback-gated exactly as the pprof surface is.
//
// The unit is a CENSUS RUN, not a spawn-cap check: CheckManager runs the census
// twice per check (countManagersByKind and countWorkersByMode) and LiveCountSource
// runs it once per tick, so a run count is always at least the CheckWorker call
// count. Dividing by runs is still exact for the decode, because census pays
// exactly one readLedger — and therefore one whole-array decode — per run.
//
// It is incremented at the top of census(), not on a success path: a run whose
// liveness read failed still paid the decode it is being measured for.
var spawnCensusRuns = expvar.NewInt("spawn_census_runs")

// recordCensusRun charges one census run to the counter.
func recordCensusRun() {
	spawnCensusRuns.Add(1)
}
