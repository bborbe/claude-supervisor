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
	"github.com/bborbe/claude-supervisor/pkg/sweepgate"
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

// defaultNeedsSource reads the attention feed the way the Python's `needs_source()`
// does: the STORE first (it wins when it answers), the event log as the fallback.
//
// The board used to pass a nil source to Load("needs", …), which made the event log
// the only reader — so a store-only item never reached the board, and no record was
// ever marked StoreVouched, which QuietSessionIDs needs to keep a store-vouched
// session from being re-judged dead (chunked review, 2026-12-14, chunk 3).
//
// `sweepgate.ReadFeedRecords` is the repo's one store-first reader. Its records do
// not carry provenance, so StoreVouched is derived: a store item is normalized with
// a Mechanism (the answer mechanism it was raised with) and is never Replayed,
// whereas an event-log record carries Replayed and no Mechanism, and a legacy
// `.needs.json` snapshot carries neither. `!Replayed && Mechanism != ""` is therefore
// exactly the store-sourced set — the records whose producer's liveness the store has
// already decided (chunked review, 2026-12-14, chunk 4).
//
// Known gap against the Python: `needs_source()` also drops a card whose target is
// not the operator; sweepgate's reader does not carry that filter, so a goal-targeted
// card would render here. Recorded rather than re-derived — the filter belongs in the
// one reader, not a second copy here.
func defaultNeedsSource(ctx context.Context, stateDir string) func() []FeedRecord {
	return func() []FeedRecord {
		cfg, err := sweepgate.Config{FeedDir: stateDir}.WithDefaults(ctx)
		if err != nil {
			return nil
		}
		_, all, err := sweepgate.ReadFeedRecords(ctx, cfg, time.Now())
		if err != nil {
			return nil
		}
		out := make([]FeedRecord, 0, len(all))
		for _, r := range all {
			out = append(out, FeedRecord{
				SessionID:    r.SessionID,
				Pane:         r.Pane,
				Kind:         r.Kind,
				Detail:       r.Detail,
				State:        r.State,
				Event:        r.Event,
				TS:           r.TS,
				StoreVouched: !r.Replayed && r.Mechanism != "",
				Replayed:     r.Replayed,
			})
		}
		return out
	}
}

func defaultSignals(ctx context.Context,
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
		Records:        Load("needs", stateDir, own, defaultNeedsSource(ctx, stateDir)),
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
		// transcriptage.Reader.Age returns (age, FAILED) — reading the bool as `found`
		// dropped every readable session's age, disabling the Inactive column and the
		// nudge classification (chunked review, 2026-12-15, chunk 4). An unreadable age
		// is left absent, which renders as "no reading" rather than a made-up one.
		if a, failed := ages.Age(sid); !failed {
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
