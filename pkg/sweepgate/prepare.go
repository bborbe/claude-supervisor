// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package sweepgate

import (
	"context"
	"time"

	"github.com/bborbe/errors"
)

// Prepared is one subject, fully enriched, ready to digest, render or inspect.
type Prepared struct {
	Snapshot Snapshot
	Tasks    []Task
	Holds    map[string]Hold
	Busy     map[string]BusyStamp
	// Registry is the session registry this prepare already read. It is carried
	// so the fleet snapshot's `status` comes from the SAME read the classification
	// used — a second read could disagree with the rows the same tick rendered.
	Registry map[string]RegistryRecord
	// Feed is the attention feed this prepare already read, carried for the same
	// reason: a jump link prefers the pane a session's own records carry, and
	// re-reading the store to find it would cost an HTTP call per render and could
	// disagree with the liveness the same tick rendered.
	Feed        map[string]FeedRecord
	Digest      string
	ParkBasis   string
	ParkSeconds int
	// Asleep reports whether the subject is date-gated asleep at this tick. It
	// is carried so the wake decision can treat a sleep-state flip as a change
	// of its own — the digest's `|asleep` suffix moves with it, and the rows
	// may be identical.
	Asleep bool
}

// Prepare runs the one pipeline both the tick and the invariant consume: every
// read is made here, for this one subject.
func Prepare(ctx context.Context, cfg Config) (Prepared, error) {
	return PrepareShared(ctx, cfg, nil)
}

// PrepareShared is Prepare over the subject-independent reads of one pass.
//
// A nil shared is Prepare exactly. A non-nil one answers the tracked set, the
// blocker statuses, the registry, the feed, the hold store and the transcript
// listing from a SharedReads, so a caller preparing many subjects at one instant
// scans each vault's `25 Tasks/` once instead of twice per subject. The
// enrichment below is the same code either way.
//
// The order is load-bearing: the digest is built from what the frame renders, so
// a flag resolved after the digest would move the table without moving the change
// signal. ApplyBlockedUpstream runs after ApplyStuck exactly as the reference does,
// with IsWaiting doing the suppression.
func PrepareShared(ctx context.Context, cfg Config, shared *SharedReads) (Prepared, error) {
	now := cfg.Now.Now().Time()
	if shared != nil {
		cfg.transcripts = shared.transcriptIndex(cfg.TranscriptDir)
		cfg.inFlight = shared.inFlightCache()
		if cfg.Source == nil {
			cfg.Source = &sharedSnapshotter{shared: shared, vault: cfg.Vault, subjects: cfg.SubjectPages}
		}
	} else {
		// The one-shot modes (render/check/invariant/classify) build no SharedReads,
		// but the in-flight probe must not glob the transcript directory once per
		// tracked row: carry the same one listing the tick's SharedReads does.
		cfg.transcripts = buildTranscriptIndex(cfg.TranscriptDir)
	}
	snapshot, err := snapshotBounded(ctx, cfg)
	if err != nil {
		return Prepared{}, err
	}
	branch, members, tasks := snapshot.Branch, snapshot.Members, snapshot.Tasks
	registry, err := shared.readRegistry(ctx, cfg)
	if err != nil {
		return Prepared{}, errors.Wrap(ctx, err, "read registry")
	}
	feed, records, events, err := shared.readFeedRecordsWithEvents(ctx, cfg, now)
	if err != nil {
		return Prepared{}, errors.Wrap(ctx, err, "read feed")
	}
	// Read once and carry it: every label reader downstream needs the store and
	// none of them may re-read the file.
	holds, err := shared.readHolds(ctx, cfg)
	if err != nil {
		return Prepared{}, errors.Wrap(ctx, err, "read holds")
	}
	EnrichLiveness(ctx, cfg, tasks, registry, feed, nil)
	parkSeconds, parkBasis, _ := ParkThreshold(cfg, branch, cfg.Subject, now)
	ApplyUnregisteredParks(ctx, cfg, tasks, feed, records, registry, now, parkSeconds)
	// The newest Stop record per session, from the full event-log fold — not the
	// collapsed feed — so a stale older `⏰ Ends:` record cannot paint the row
	// external and a newer one is never missed.
	ApplyExternalWaits(tasks, NewestStopRecords(events))
	ApplyDeclaredWaits(tasks)

	statePath, err := statePathForLoad(ctx, cfg, cfg.Subject)
	if err != nil {
		return Prepared{}, errors.Wrapf(ctx, err, "resolve state path for %s", cfg.Subject)
	}
	state, err := LoadState(ctx, statePath)
	if err != nil {
		return Prepared{}, errors.Wrapf(ctx, err, "load state for %s", cfg.Subject)
	}
	busy := ApplyStuck(tasks, registry, state.BusySince, now)

	statuses, err := shared.blockerStatuses(ctx, cfg)
	if err != nil {
		return Prepared{}, err
	}
	ApplyBlockedUpstream(tasks, statuses)
	ApplyDeferred(tasks, now)
	asleep := cfg.Asleep != nil && cfg.Asleep(ctx, cfg.Subject, branch, cfg.Vault)

	return Prepared{
		Snapshot:    Snapshot{Branch: branch, Members: members, Tasks: tasks},
		Tasks:       tasks,
		Holds:       holds,
		Busy:        busy,
		Registry:    registry,
		Feed:        feed,
		Digest:      subjectDigest(tasks, asleep),
		ParkBasis:   parkBasis,
		ParkSeconds: parkSeconds,
		Asleep:      asleep,
	}, nil
}

// readTimeout returns the configured bound, falling back to the package default.
func readTimeout(cfg Config) time.Duration {
	if cfg.ReadTimeout > 0 {
		return cfg.ReadTimeout
	}
	return DefaultReadTimeout
}

// snapshotBounded resolves the subject under the read bound.
//
// The bound wraps the snapshotter call itself, not only the vault reads behind
// the default source: an injected Source bypasses ResolveSubject and
// ResolveTracked, so an unbounded Snapshot would hang the whole loop.
func snapshotBounded(ctx context.Context, cfg Config) (Snapshot, error) {
	source := cfg.Source
	if source == nil {
		source = NewVaultSnapshotter(cfg)
	}
	timeout := readTimeout(cfg)
	readCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	snapshot, err := source.Snapshot(readCtx, cfg.Subject)
	if err != nil {
		return Snapshot{}, errors.Wrapf(ctx, err,
			"resolve subject %q failed (read timeout %s)", cfg.Subject, timeout)
	}
	return snapshot, nil
}

// blockerStatusesBounded reads the vault-wide blocker statuses under the read bound.
func blockerStatusesBounded(ctx context.Context, cfg Config) (map[string]string, error) {
	timeout := readTimeout(cfg)
	readCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	statuses, err := BlockerStatuses(readCtx, cfg.Tasks, cfg.Vault)
	if err != nil {
		return nil, errors.Wrapf(ctx, err,
			"read blocker statuses failed (read timeout %s)", timeout)
	}
	return statuses, nil
}
