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
// ⚠️ The store is SHARED with every other vault family's gate (one TickRunner
// per family, `main_jobs.go`), and a pass runs for minutes. Persisting the
// pass-start snapshot would overwrite whatever another family wrote while this
// pass was running, so persist RE-READS the store and merges this pass's
// changes into it: an entry this pass did not change keeps the freshly loaded
// value, an entry this pass changed takes this pass's value.
//
// The merge inside the pass stays SEQUENTIAL against the running snapshot
// rather than against the loaded one: subject k's FleetSnapshot is computed
// against the snapshot subject k-1 produced, exactly as it was when each
// subject reloaded the file the previous subject had written.
type fleetSnapshotPass struct {
	path    string
	loaded  bool
	failed  bool
	loadErr error
	// prev is the snapshot loaded at the pass's first subject — the base the
	// persist-time merge compares this pass's entries against.
	prev fleetsnapshot.Snapshot
	snap fleetsnapshot.Snapshot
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
		p.prev = prev
		p.snap = prev
	}
	if p.failed {
		return
	}
	p.snap = FleetSnapshot(prepared, cfg.Now.Now().Time().Format(time.RFC3339), p.snap)
}

// persist writes the pass's snapshot once, merged over a fresh read of the store.
//
// The re-read is what keeps a concurrent writer's rows: another family's gate
// may have persisted since this pass's first subject ticked. A failed load —
// at pass start or at the re-read — is passed through to Persist, which refuses:
// overwriting a baseline the round could not read would reset every counter on
// the next round. A failed write is named on stderr and never fails the tick —
// the frame is the primary artifact. A pass that loaded nothing (no subject
// ticked) writes nothing.
func (p *fleetSnapshotPass) persist(ctx context.Context, cfg Config, stderr io.Writer) {
	if !p.loaded || p.failed {
		return
	}
	current, currentErr := fleetsnapshot.Load(ctx, p.path)
	if stderrors.Is(currentErr, fleetsnapshot.ErrCorrupt) {
		current, currentErr = quarantineFleetSnapshot(ctx, cfg, p.path, currentErr, stderr)
	}
	loadErr := p.loadErr
	if loadErr == nil {
		loadErr = currentErr
	}
	if loadErr != nil {
		if err := fleetsnapshot.Persist(ctx, p.path, p.snap, loadErr); err != nil {
			fmt.Fprintf(stderr, "sweep-gate: could not persist fleet snapshot (%v)\n", err)
		}
		return
	}
	merged := mergeFleetSnapshots(p.prev, p.snap, current)
	if err := fleetsnapshot.Persist(ctx, p.path, merged, nil); err != nil {
		fmt.Fprintf(stderr, "sweep-gate: could not persist fleet snapshot (%v)\n", err)
	}
}

// mergeFleetSnapshots folds this pass's changes into a snapshot re-read at
// persist time.
//
// base is the snapshot loaded at the pass's first subject, ours is what the
// pass accumulated, theirs is the store as it reads now.
//
//   - An entry this pass did not change keeps theirs — another family's write
//     must survive.
//   - An entry this pass changed, and the store still holds what the pass
//     loaded, takes ours.
//   - An entry another writer ADDED while the pass ran (absent from base, present
//     in theirs) keeps theirs — their write is the later one.
//   - An entry BOTH changed takes theirs for the same reason.
func mergeFleetSnapshots(
	base, ours, theirs fleetsnapshot.Snapshot,
) fleetsnapshot.Snapshot {
	out := fleetsnapshot.Snapshot{
		SweptAt:  ours.SweptAt,
		Sessions: make(map[string]fleetsnapshot.Entry, len(theirs.Sessions)+len(ours.Sessions)),
	}
	for id, entry := range theirs.Sessions {
		out.Sessions[id] = entry
	}
	for id, entry := range ours.Sessions {
		baseEntry, inBase := base.Sessions[id]
		if inBase && baseEntry == entry {
			continue // unchanged by this pass — theirs stays
		}
		theirEntry, inTheirs := theirs.Sessions[id]
		if inTheirs {
			if !inBase {
				continue // another writer added it while the pass ran — theirs wins
			}
			if theirEntry != baseEntry {
				continue // both changed — the other writer's later value wins
			}
		}
		out.Sessions[id] = entry
	}
	return out
}
