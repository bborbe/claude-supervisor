// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package handler

import (
	"context"
	"strings"
	"time"

	"github.com/bborbe/claude-supervisor/pkg"
	"github.com/bborbe/claude-supervisor/pkg/sessioncensus"
)

// Resume evidence vocabulary on the wire. The vocabulary is closed: a caller
// can switch on these values and treat anything else as unknown.
const (
	// LocalProcessLive means a live process holds the session: a live registry
	// entry, a running child in the child table, or a process-table holder.
	LocalProcessLive = "live"
	// LocalProcessStarting means a resume is in flight: an in-flight launch
	// reservation or the durable hand-resume hold names the id.
	LocalProcessStarting = "starting"
	// LocalProcessAbsent means every source answered and none reports a process
	// or an in-flight launch for the id.
	LocalProcessAbsent = "absent"
	// LocalProcessUnknown means a source that could prove absence could not be
	// read — never folded into absent.
	LocalProcessUnknown = "unknown"

	// OriginLocal means the session's spawn ledger row or this host's own
	// records place it on this host.
	OriginLocal = "local"
	// OriginPod means the spawn ledger row places the session in a pod.
	OriginPod = "pod"
	// OriginUnknown means no source establishes where the session ran.
	OriginUnknown = "unknown"
)

// resumeEvidence is the per-session resume evidence a caller that opts into
// include_resume_evidence receives on the batched activity route.
type resumeEvidence struct {
	Transcript   transcriptEvidence `json:"transcript"`
	LocalProcess string             `json:"local_process"`
	Origin       string             `json:"origin"`
}

// transcriptEvidence is the transcript half: whether an exact-filename
// <id>.jsonl exists on this host, and when it was last written.
type transcriptEvidence struct {
	Status string     `json:"status"`
	Mtime  *time.Time `json:"mtime,omitempty"`
}

// gatherResumeEvidence builds the batch's shared inputs once and answers every
// requested id from them. Every source that cannot be read degrades only its
// own field to unknown, never to a confident absent.
func gatherResumeEvidence(
	ctx context.Context,
	extras SessionExtras,
	ids []string,
) map[string]resumeEvidence {
	batch := &resumeEvidenceBatch{
		transcripts: sessioncensus.ScanTranscriptEvidence(
			ctx, extras.TranscriptLister, resumeEvidenceProjectsDir(extras),
		),
	}
	batch.gatherRegistry(ctx, extras.Registry)
	batch.gatherChildren(ctx, extras.Supervisor)
	batch.gatherProcessTable(ctx, extras.PS)
	if inspector, ok := extras.Supervisor.(pkg.LaunchStateInspector); ok {
		batch.inspector = inspector
	}
	batch.ledger = extras.Ledger
	out := make(map[string]resumeEvidence, len(ids))
	for _, id := range ids {
		if ctx.Err() != nil {
			// A client that has gone gets no partial evidence map.
			return nil
		}
		out[id] = batch.evidenceFor(ctx, id)
	}
	return out
}

func resumeEvidenceProjectsDir(extras SessionExtras) string {
	if extras.ProjectsDir != "" {
		return extras.ProjectsDir
	}
	return pkg.DefaultProjectsDir()
}

// resumeEvidenceBatch is the shared, once-per-request state of one batch.
type resumeEvidenceBatch struct {
	transcripts sessioncensus.TranscriptEvidenceSnapshot

	registryLive  map[string]struct{}
	registryKnown map[string]struct{}
	registryErr   bool

	children map[string]bool // id -> running (no exit code yet)
	childErr bool

	holderTable pkg.PsTable
	psErr       bool

	inspector pkg.LaunchStateInspector
	ledger    pkg.LedgerLookup
}

func (b *resumeEvidenceBatch) gatherRegistry(ctx context.Context, registry pkg.SessionRegistry) {
	b.registryLive = map[string]struct{}{}
	b.registryKnown = map[string]struct{}{}
	if registry == nil {
		b.registryErr = true
		return
	}
	entries, err := registry.Entries(ctx)
	if err != nil {
		b.registryErr = true
		return
	}
	for _, entry := range entries {
		if ctx.Err() != nil {
			b.registryErr = true
			return
		}
		b.registryKnown[entry.SessionID] = struct{}{}
	}
	live, err := registry.Live(ctx)
	if err != nil {
		b.registryErr = true
		return
	}
	for _, entry := range live {
		if ctx.Err() != nil {
			b.registryErr = true
			return
		}
		b.registryLive[entry.SessionID] = struct{}{}
	}
}

func (b *resumeEvidenceBatch) gatherChildren(ctx context.Context, supervisor pkg.Supervisor) {
	b.children = map[string]bool{}
	if supervisor == nil {
		return
	}
	sessions, err := supervisor.List(ctx)
	if err != nil {
		b.childErr = true
		return
	}
	for _, session := range sessions {
		if ctx.Err() != nil {
			b.childErr = true
			return
		}
		b.children[session.ID] = session.ExitCode == nil
	}
}

func (b *resumeEvidenceBatch) gatherProcessTable(ctx context.Context, ps pkg.PsReader) {
	if ps == nil {
		b.psErr = true
		return
	}
	table, err := ps.Table(ctx)
	if err != nil || table == nil {
		b.psErr = true
		return
	}
	b.holderTable = table
}

func (b *resumeEvidenceBatch) evidenceFor(ctx context.Context, id string) resumeEvidence {
	return resumeEvidence{
		Transcript:   transcriptEvidence(b.transcripts.Lookup(ctx, id)),
		LocalProcess: b.localProcess(ctx, id),
		Origin:       b.origin(ctx, id),
	}
}

// localProcess answers whether a live process holds the id, a resume is in
// flight, or nothing does. A live signal wins over unknown: proof of life is
// never hidden by a source that failed to read.
func (b *resumeEvidenceBatch) localProcess(ctx context.Context, id string) string {
	live := false
	starting := false
	unknown := false

	if b.registryErr {
		unknown = true
	} else if _, ok := b.registryLive[id]; ok {
		live = true
	}

	if b.childErr {
		unknown = true
	} else if running, ok := b.children[id]; ok && running {
		live = true
	}

	if b.psErr {
		unknown = true
	} else {
		switch state, _ := pkg.HolderFromTable(b.holderTable, id); state {
		case pkg.OracleHolderHeld, pkg.OracleHolderAmbiguous:
			live = true
		case pkg.OracleHolderUnreadable:
			unknown = true
		}
	}

	if b.inspector != nil {
		switch b.inspector.LaunchState(ctx, id) {
		case pkg.LaunchStateStarting, pkg.LaunchStateHeld:
			starting = true
		case pkg.LaunchStateUnknown:
			unknown = true
		}
	}

	switch {
	case live:
		return LocalProcessLive
	case starting:
		return LocalProcessStarting
	case unknown:
		return LocalProcessUnknown
	default:
		return LocalProcessAbsent
	}
}

// origin answers where the session ran. The spawn ledger's location is the
// authoritative answer; this host's own registry or child record places it
// locally when the ledger has no row; anything else is unknown.
func (b *resumeEvidenceBatch) origin(ctx context.Context, id string) string {
	if b.ledger != nil {
		row, err := b.ledger.Lookup(ctx, id)
		if err == nil && row != nil {
			switch strings.ToLower(strings.TrimSpace(row.Location)) {
			case "local":
				return OriginLocal
			case "pod":
				return OriginPod
			}
		}
	}
	if _, ok := b.registryKnown[id]; ok {
		return OriginLocal
	}
	if _, ok := b.children[id]; ok {
		return OriginLocal
	}
	return OriginUnknown
}
