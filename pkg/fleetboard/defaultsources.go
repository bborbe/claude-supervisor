// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package fleetboard

import (
	"context"
	"os"
	"time"

	"github.com/bborbe/claude-supervisor/pkg"
	"github.com/bborbe/claude-supervisor/pkg/declaredwait"
	"github.com/bborbe/claude-supervisor/pkg/exitrecord"
	"github.com/bborbe/claude-supervisor/pkg/fleetcolours"
	"github.com/bborbe/claude-supervisor/pkg/fleetsessions"
	"github.com/bborbe/claude-supervisor/pkg/liveworkers"
	"github.com/bborbe/claude-supervisor/pkg/sessionidentity"
	"github.com/bborbe/claude-supervisor/pkg/transcriptage"
)

// DefaultSources wires the board to the live system: the session registry, the
// vault, the attention feed, the pane list and the transcript ages. The store read
// is left to the event-log fallback, so a stopped store still renders.
func DefaultSources(ctx context.Context, stuckMin int) Sources {
	// The attention feed lives under ATTENTION_STATE_DIR — the same directory
	// who-needs-me's own `STATE` reads, so the two cannot disagree about which
	// records exist.
	stateDir := os.Getenv("ATTENTION_STATE_DIR")
	if stateDir == "" {
		stateDir = expandHome("~/.claude/state/attention")
	}
	own := os.Getenv("CLAUDE_CODE_SESSION_ID")

	reg := sessionidentity.NewRegistry("")
	ages := transcriptage.New(transcriptage.Config{})

	// The transcript readers the row builder and the gate predicate need. The Python
	// calls `wnm.reclassify_idle` / `wnm.task_status_from_closer` / `closer_from_transcript`
	// directly; the port injected them as callbacks and then never wired them, so the
	// production binary rendered `closer not readable` on every row and never promoted
	// an idle record to a question (chunked review, 2026-12-13, chunks 1/2/3).
	fromTranscript := func(rec FeedRecord) string {
		path, ok := ages.TranscriptPath(rec.SessionID)
		if !ok {
			return ""
		}
		return pkg.CloserFromTranscript(path)
	}
	taskStatus := func(rec FeedRecord) string {
		path, ok := ages.TranscriptPath(rec.SessionID)
		if !ok {
			return ""
		}
		return TaskStatusFromCloser(rec, func(FeedRecord) string { return pkg.LastCloser(path) }, vaultRoots())
	}

	return Sources{
		Registry:   func() (Registry, bool) { return RegistryRecords(reg) },
		TaskIndex:  func() fleetsessions.Index { return fleetsessions.BuildTaskIndex(ctx, fleetsessions.Config{}) },
		VaultIndex: func() *VaultIndex { return VaultIndexFromDisk(nil) },
		Colours:    func() map[string]string { return defaultColours(ctx) },
		LoopSlugs:  func() map[string]bool { return LoopSlugs(SweepGateDir()) },
		Signals: func() Signals {
			return defaultSignals(ctx, reg, ages, stateDir, own, stuckMin, fromTranscript, taskStatus)
		},
		FromTranscript: fromTranscript,
		Ages:           func(registry Registry) map[string]*float64 { return defaultAges(registry, ages) },
		ExitRecord: func(managers map[string]string, panes map[string]string, panesRead bool) any {
			return exitrecord.LiveCoverage(exitrecord.Config{}, managers, panes, panesRead, time.Now())
		},
		// The transcript-fresh set is the INDEPENDENT half of the coverage assertion,
		// so it is read from the transcript tree and never from the registry. It was a
		// hardcoded empty map until 2026-12-13, which made the control (and `residual`)
		// permanently inert — the chunked review caught it against the Python's
		// `transcript_fresh_ids()`.
		Fresh: func() map[string]bool {
			return ages.FreshIDs(time.Duration(LiveWindow) * time.Second)
		},
		Heartbeat: defaultHeartbeat,
		Now:       time.Now,
	}
}

// defaultColours runs the colour census over the SAME directories the board reads.
//
// `fleetcolours.Config` defaults its two dirs to the real `~/.claude` paths with no
// env override, so passing an empty Config made the census ignore SESSIONS_DIR and
// PROJECTS_DIR — the board would then colour sessions from a different registry than
// the one it renders, and every board spec read the developer's live transcripts
// (measured 2026-12-14: 83 s for one spec).
func defaultColours(ctx context.Context) map[string]string {
	out := map[string]string{}
	cfg := fleetcolours.Config{
		SessionsDir: os.Getenv("SESSIONS_DIR"),
		ProjectsDir: os.Getenv("PROJECTS_DIR"),
	}
	for _, r := range fleetcolours.Read(ctx, cfg, "").Rows {
		out[r.SessionID] = r.Colour
	}
	return out
}

func defaultSignals(
	ctx context.Context,
	reg *sessionidentity.Registry,
	ages *transcriptage.Reader,
	stateDir, own string,
	stuckMin int,
	fromTranscript func(FeedRecord) string,
	taskStatus func(FeedRecord) string,
) Signals {
	var liveIDs map[string]bool
	if registry, ok := RegistryRecords(reg); ok {
		liveIDs = make(map[string]bool, len(registry))
		for sid := range registry {
			liveIDs[sid] = true
		}
	}
	panes, _ := WeztermPanes(ctx)
	waits := map[string]bool{}
	for _, sid := range declaredwait.DeclaredWaitIDs(declaredwait.Config{}) {
		waits[sid] = true
	}
	return CollectSignals(CollectSignalsInput{
		LiveIDs:        liveIDs,
		Records:        Load("needs", stateDir, own, nil),
		Panes:          panes,
		Tool:           Load("tool", stateDir, own, nil),
		WaitIDs:        waits,
		StuckMin:       stuckMin,
		Now:            time.Now(),
		TranscriptAge:  ages.Age,
		FromTranscript: fromTranscript,
		TaskStatus:     taskStatus,
	})
}

func defaultAges(registry Registry, ages *transcriptage.Reader) map[string]*float64 {
	out := make(map[string]*float64, len(registry))
	for sid := range registry {
		if a, found := ages.Age(sid); found {
			v := a
			out[sid] = &v
		}
	}
	return out
}

func defaultHeartbeat() map[string]bool {
	out := map[string]bool{}
	workers, _ := liveworkers.ReadLive(
		liveworkers.HeartbeatDir(), liveworkers.TTLSeconds*time.Second, time.Now())
	for _, w := range workers {
		// A stamp in the `unknown` state is deliberately NOT a row: the cluster could
		// not be read, so neither running nor idle is true of it.
		if w.State == "" || w.State == "live" {
			out[w.SessionID] = true
		}
	}
	return out
}
