// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package fleetboard

import (
	"context"
	"encoding/json"
	"math"
	"os"
	"path/filepath"
	"strconv"
	"sync"
	"time"

	"github.com/bborbe/claude-supervisor/pkg"
	"github.com/bborbe/claude-supervisor/pkg/declaredwait"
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
	// The vault-api task projection the closer lookup matches against, read ONCE
	// per DefaultSources call and shared by every record. A read error yields nil
	// rows, so every link answers "" and the gate stays open (fail-closed).
	vaultAPI := pkg.VaultAPIClientFromEnv(vaultAPIURL())
	var taskRowsOnce sync.Once
	var taskRows []pkg.VaultAPIRow
	loadTaskRows := func() []pkg.VaultAPIRow {
		taskRowsOnce.Do(func() { taskRows = TaskStatusRows(ctx, vaultAPI) })
		return taskRows
	}
	taskStatus := func(rec FeedRecord) string {
		path, ok := ages.TranscriptPath(rec.SessionID)
		if !ok {
			return ""
		}
		return TaskStatusFromCloser(rec, func(FeedRecord) string { return pkg.LastCloser(path) }, loadTaskRows())
	}

	return Sources{
		Registry:   func() (Registry, bool) { return RegistryRecords(reg) },
		TaskIndex:  func() fleetsessions.Index { return fleetsessions.BuildTaskIndex(ctx, fleetsessions.Config{}) },
		VaultIndex: func() *VaultIndex { return VaultIndexFromLiveVaultAPI(ctx, nil) },
		Colours:    func() map[string]string { return defaultColours(ctx) },
		LoopSlugs:  func() map[string]bool { return LoopSlugs(SweepGateDir()) },
		Signals: func() Signals {
			return defaultSignals(ctx, reg, ages, stateDir, own, stuckMin, fromTranscript, taskStatus)
		},
		FromTranscript: fromTranscript,
		Ages:           func(registry Registry) map[string]*float64 { return defaultAges(registry, ages) },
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

// ColourCensus returns `session id -> colour` from the colour census over the
// SAME directories the board reads, or an empty map when nothing can be read.
// An empty map is "not recorded", never "no managers".
func ColourCensus(ctx context.Context) map[string]string {
	return defaultColours(ctx)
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
	// The registry resolves SUPERVISOR_SESSIONS_DIR then SESSIONS_DIR; the census
	// must read the same dir, and both dirs are expanded so a `~/` override works
	// (chunked review, 2026-12-15, chunk 4).
	sessionsDir := os.Getenv("SUPERVISOR_SESSIONS_DIR")
	if sessionsDir == "" {
		sessionsDir = os.Getenv("SESSIONS_DIR")
	}
	cfg := fleetcolours.Config{
		SessionsDir: expandHome(sessionsDir),
		ProjectsDir: expandHome(os.Getenv("PROJECTS_DIR")),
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
		_, all, err := sweepgate.SharedFeedCache().ReadFeedRecords(ctx, cfg, clock())
		if err != nil {
			return nil
		}
		out := make([]FeedRecord, 0, len(all))
		// A legacy `.needs.json` snapshot can carry `store_vouched: true` itself; the
		// sweepgate record has no such field, so it is read back from the snapshot here
		// rather than lost on the way through (chunked review, 2026-12-15, chunk 4).
		legacyVouched := map[string]bool{}
		for _, s := range loadSnapshots(stateDir, "needs", "", map[string]bool{}) {
			if s.StoreVouched {
				legacyVouched[s.SessionID] = true
			}
		}
		for _, r := range all {
			out = append(out, FeedRecord{
				SessionID:    r.SessionID,
				Pane:         r.Pane,
				Kind:         r.Kind,
				Detail:       r.Detail,
				State:        r.State,
				Event:        r.Event,
				TS:           r.TS,
				StoreVouched: legacyVouched[r.SessionID] || (!r.Replayed && r.Mechanism != ""),
				Replayed:     r.Replayed,
			})
		}
		return out
	}
}

// defaultPostedCloser reads `<stateDir>/<sid>.posted.json` — the closer a session
// already posted a card for — mirroring who-needs-me's `posted_closer()`.
//
// Without it ReclassifyIdle re-derives the very echo the Stop hook suppressed and the
// ask appears on the board twice (chunked review, 2026-12-15, chunk 4). A missing or
// unreadable record returns "", which degrades to a no-op and never to a wrong
// suppression.
func defaultPostedCloser(stateDir string) func(string) string {
	return func(sid string) string {
		if sid == "" {
			return ""
		}
		raw, err := os.ReadFile(filepath.Join(stateDir, sid+".posted.json")) //nolint:gosec // state dir + session id
		if err != nil {
			return ""
		}
		var rec struct {
			TS     float64 `json:"ts"`
			Closer string  `json:"closer"`
		}
		if err := json.Unmarshal(raw, &rec); err != nil {
			return ""
		}
		now := float64(clock().Unix())
		if math.IsNaN(rec.TS) || math.IsInf(rec.TS, 0) {
			return ""
		}
		ttl := 6 * 3600.0
		// Only a finite POSITIVE window is a window: inf/nan make every comparison
		// false (never expires), zero or negative silently disables suppression —
		// anything else falls back to the 6 h default, as the Python's _ttl_from_env
		// does (chunked review, 2026-12-15, chunk 4).
		if raw := os.Getenv("ATTENTION_POSTED_CLOSER_TTL"); raw != "" {
			if v, err := strconv.ParseFloat(raw, 64); err == nil && !math.IsNaN(v) && !math.IsInf(v, 0) && v > 0 {
				ttl = v
			}
		}
		if rec.TS > now+60 || now-rec.TS > ttl {
			return ""
		}
		if rec.Closer == "" {
			return ""
		}
		return NormalizeCloser(rec.Closer)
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
	paneTitles, _ := WeztermPanes(ctx)
	var panes map[string]bool
	if paneTitles != nil {
		panes = make(map[string]bool, len(paneTitles))
		for id := range paneTitles {
			panes[id] = true
		}
	}
	waits := map[string]bool{}
	for _, sid := range declaredwait.DeclaredWaitIDs(declaredwait.Config{}) {
		waits[sid] = true
	}
	return CollectSignals(CollectSignalsInput{
		LiveIDs:        liveIDs,
		Records:        Load("needs", stateDir, own, defaultNeedsSource(ctx, stateDir)),
		Panes:          panes,
		PaneTitles:     paneTitles,
		Tool:           Load("tool", stateDir, own, nil),
		WaitIDs:        waits,
		StuckMin:       stuckMin,
		Now:            clock(),
		TranscriptAge:  ages.Age,
		FromTranscript: fromTranscript,
		PostedCloser:   defaultPostedCloser(stateDir),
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
		liveworkers.HeartbeatDir(), liveworkers.TTLSeconds*time.Second, clock())
	for _, w := range workers {
		// A stamp in the `unknown` state is deliberately NOT a row: the cluster could
		// not be read, so neither running nor idle is true of it.
		if w.State == "" || w.State == "live" {
			out[w.SessionID] = true
		}
	}
	return out
}
