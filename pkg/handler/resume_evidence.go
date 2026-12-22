// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package handler

import (
	"context"
	"strings"
	"sync"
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

// resumeEvidenceCacheTTL bounds how long one complete transcript scan, one
// process-table read and one launch-state answer per id are reused across
// requests.
//
// The board's evidence prefetch is one ~850-id request a minute, but its lazy
// per-row fallback sends one single-id request per session — measured 1,126 in
// 110 s. Rebuilding the projects-directory scan and spawning `ps` for each of
// those turned two inputs that do not depend on the id list into the largest
// cost of the route, so both are cached for a short window.
//
// Measured 2026-12-22 on the v0.583.3 240 s profile (`/tmp/cw-cpu-post-240s-v8-try1.pb.gz`,
// 715.5 POST/min): `gatherResumeEvidence` 3.36 s (13.77 %), rebuilt ~120 times
// because requests arrived more than 2 s apart — `LaunchStates` →
// `sessionholds.(*Snapshot).State` 1.60 s, `gatherProcessTable` 0.88 s,
// `transcriptSnapshot` 0.52 s. At 12 s the same traffic rebuilds ~20 times; the
// evidence is a board display field, and the live registry, child table and
// process-table holders still answer `live` on every request.
const resumeEvidenceCacheTTL = 12 * time.Second

// resumeEvidenceCache holds the request-independent inputs of the resume
// evidence: the complete project-directory transcript scan and the process
// table. The handler owns one instance for its lifetime.
type resumeEvidenceCache struct {
	mu  sync.Mutex
	ttl time.Duration
	now func() time.Time

	transcriptDir   string
	transcriptAt    time.Time
	transcriptSet   bool
	transcriptValue sessioncensus.TranscriptEvidenceSnapshot

	tableAt  time.Time
	tableSet bool
	table    pkg.PsTable

	// launchByID is the per-id launch-state answer, reused for ttl. The
	// hold-window check reads the role map and the pane list on every call, so
	// an uncached answer paid that read once per request.
	launchByID map[string]cachedLaunchState
}

// cachedLaunchState is one id's launch state and when it was answered.
type cachedLaunchState struct {
	state pkg.LaunchState
	at    time.Time
}

// newResumeEvidenceCache builds an empty cache.
func newResumeEvidenceCache() *resumeEvidenceCache {
	return &resumeEvidenceCache{ttl: resumeEvidenceCacheTTL, now: time.Now}
}

// transcriptSnapshot returns the complete transcript scan for projectsDir,
// reusing a scan taken less than ttl ago for the same directory.
func (c *resumeEvidenceCache) transcriptSnapshot(
	ctx context.Context,
	lister pkg.TranscriptLister,
	projectsDir string,
) sessioncensus.TranscriptEvidenceSnapshot {
	c.mu.Lock()
	if c.transcriptSet && c.transcriptDir == projectsDir && c.now().Sub(c.transcriptAt) < c.ttl {
		value := c.transcriptValue
		c.mu.Unlock()
		return value
	}
	c.mu.Unlock()
	value := sessioncensus.ScanTranscriptEvidence(ctx, lister, projectsDir)
	c.mu.Lock()
	c.transcriptDir = projectsDir
	c.transcriptAt = c.now()
	c.transcriptSet = true
	c.transcriptValue = value
	c.mu.Unlock()
	return value
}

// processTable returns the process table, reusing a successful read taken less
// than ttl ago. A failed read is never cached, so the next request retries.
func (c *resumeEvidenceCache) processTable(
	ctx context.Context,
	ps pkg.PsReader,
) (pkg.PsTable, bool) {
	c.mu.Lock()
	if c.tableSet && c.now().Sub(c.tableAt) < c.ttl {
		table := c.table
		c.mu.Unlock()
		return table, true
	}
	c.mu.Unlock()
	table, err := ps.Table(ctx)
	if err != nil || table == nil {
		return nil, false
	}
	c.mu.Lock()
	c.table = table
	c.tableAt = c.now()
	c.tableSet = true
	c.mu.Unlock()
	return table, true
}

// launchStates answers the launch state of every id, reusing an answer taken
// less than ttl ago and asking the inspector only for the ids it does not hold.
// An unknown state (the hold store could not be read) is never cached, so the
// next request retries. Expired entries are pruned on every call, so the map
// stays bounded by the ids seen within one ttl.
func (c *resumeEvidenceCache) launchStates(
	ctx context.Context,
	ids []string,
	inspector pkg.LaunchStateBatchInspector,
) map[string]pkg.LaunchState {
	c.mu.Lock()
	now := c.now()
	for id, entry := range c.launchByID {
		if now.Sub(entry.at) >= c.ttl {
			delete(c.launchByID, id)
		}
	}
	states := make(map[string]pkg.LaunchState, len(ids))
	missing := make([]string, 0)
	for _, id := range ids {
		if entry, ok := c.launchByID[id]; ok {
			states[id] = entry.state
			continue
		}
		missing = append(missing, id)
	}
	c.mu.Unlock()
	if len(missing) == 0 {
		return states
	}
	fresh := inspector.LaunchStates(ctx, missing)
	c.mu.Lock()
	if c.launchByID == nil {
		c.launchByID = map[string]cachedLaunchState{}
	}
	at := c.now()
	for _, id := range missing {
		state := fresh[id]
		if state != pkg.LaunchStateUnknown {
			c.launchByID[id] = cachedLaunchState{state: state, at: at}
		}
		states[id] = state
	}
	c.mu.Unlock()
	return states
}

// gatherResumeEvidence builds the batch's shared inputs once and answers every
// requested id from them. Every source that cannot be read degrades only its
// own field to unknown, never to a confident absent.
func gatherResumeEvidence(
	ctx context.Context,
	extras SessionExtras,
	ids []string,
	cache *resumeEvidenceCache,
) map[string]resumeEvidence {
	if cache == nil {
		cache = newResumeEvidenceCache()
	}
	batch := &resumeEvidenceBatch{
		transcripts: cache.transcriptSnapshot(
			ctx, extras.TranscriptLister, resumeEvidenceProjectsDir(extras),
		),
	}
	batch.gatherRegistry(ctx, extras.Registry)
	batch.gatherChildren(ctx, extras.Supervisor)
	batch.gatherProcessTable(ctx, extras.PS, cache)
	if inspector, ok := extras.Supervisor.(pkg.LaunchStateBatchInspector); ok {
		batch.launchStates = cache.launchStates(ctx, ids, inspector)
		batch.launchBatch = true
	} else if inspector, ok := extras.Supervisor.(pkg.LaunchStateInspector); ok {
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
	holders     *pkg.HolderIndex
	psErr       bool

	inspector    pkg.LaunchStateInspector
	launchStates map[string]pkg.LaunchState
	launchBatch  bool
	ledger       pkg.LedgerLookup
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

func (b *resumeEvidenceBatch) gatherProcessTable(
	ctx context.Context,
	ps pkg.PsReader,
	cache *resumeEvidenceCache,
) {
	if ps == nil {
		b.psErr = true
		return
	}
	table, ok := cache.processTable(ctx, ps)
	if !ok {
		b.psErr = true
		return
	}
	b.holderTable = table
	// One parse of the table answers every id: HolderFromTable re-parses every
	// command line per call (O(ids × processes)).
	b.holders = pkg.NewHolderIndex(table)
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
		switch state, _ := b.holders.Lookup(b.holderTable, id); state {
		case pkg.OracleHolderHeld, pkg.OracleHolderAmbiguous:
			live = true
		case pkg.OracleHolderUnreadable:
			unknown = true
		}
	}

	if b.launchBatch {
		switch b.launchStates[id] {
		case pkg.LaunchStateStarting, pkg.LaunchStateHeld:
			starting = true
		case pkg.LaunchStateUnknown:
			unknown = true
		}
	} else if b.inspector != nil {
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
