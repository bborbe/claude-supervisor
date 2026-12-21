// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package sweepgate

import (
	"context"
	stderrors "errors"
	"fmt"
	"io"
	"time"

	"github.com/bborbe/claude-supervisor/pkg/fleetsnapshot"
)

// fleetSnapshotPass accumulates one pass's fleet snapshot in memory and persists
// it once, after every subject of the pass has ticked.
//
// Every subject's Tick used to load the fleet-wide store, merge its own rows
// into it and write it back: with 19 subjects in a pass that is 19 reads of the
// 1.2 MB snapshot, 19 `json.MarshalIndent` encodes and 19 atomic writes for one
// fleet-wide document. Measured 2026-12-21 on pid 20119 (v0.573.0):
// persistFleetSnapshot was 212 MB of the 819 MB sweepgate.(*TickRunner).Run
// profile (25.9 %). Loading once at the pass's first subject, merging every
// subject in memory and persisting once at the pass's end is the same document
// with one read and one write.
//
// The merge stays SEQUENTIAL against the running snapshot rather than against
// the loaded one: subject k's FleetSnapshot is computed against the snapshot
// subject k-1 produced, exactly as it was when each subject reloaded the file
// the previous subject had written.
type fleetSnapshotPass struct {
	path    string
	loaded  bool
	failed  bool
	loadErr error
	snap    fleetsnapshot.Snapshot
}

// newFleetSnapshotPass returns an empty pass accumulator; the store is loaded on
// the first add so a pass that ticks no subject touches nothing.
func newFleetSnapshotPass() *fleetSnapshotPass {
	return &fleetSnapshotPass{}
}

// add merges one subject's prepared rows into the pass's snapshot.
//
// The first add loads the store (quarantining a file that does not parse, as
// the per-tick path did) and every add merges against the running snapshot.
// Nothing is written until persist.
func (p *fleetSnapshotPass) add(
	ctx context.Context,
	cfg Config,
	prepared Prepared,
	stderr io.Writer,
) {
	if !p.loaded {
		p.loaded = true
		path, err := FleetSnapshotPath()
		if err != nil {
			p.failed = true
			fmt.Fprintf(stderr, "sweep-gate: fleet snapshot skipped (%v)\n", err)
			return
		}
		p.path = path
		prev, loadErr := fleetsnapshot.Load(ctx, path)
		if stderrors.Is(loadErr, fleetsnapshot.ErrCorrupt) {
			prev, loadErr = quarantineFleetSnapshot(ctx, cfg, path, loadErr, stderr)
		}
		p.loadErr = loadErr
		p.snap = prev
	}
	if p.failed {
		return
	}
	p.snap = FleetSnapshot(prepared, cfg.Now.Now().Time().Format(time.RFC3339), p.snap)
}

// persist writes the pass's accumulated snapshot once.
//
// A failed write is named on stderr and never fails the tick — the frame is the
// primary artifact. A pass that loaded nothing (no subject ticked) writes
// nothing.
func (p *fleetSnapshotPass) persist(ctx context.Context, logf func(format string, args ...any)) {
	if !p.loaded || p.failed {
		return
	}
	if err := fleetsnapshot.Persist(ctx, p.path, p.snap, p.loadErr); err != nil {
		if logf != nil {
			logf("sweep-gate: could not persist fleet snapshot (%v)", err)
		}
	}
}
