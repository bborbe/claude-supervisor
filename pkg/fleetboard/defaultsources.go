// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package fleetboard

import (
	"context"
	"os"
	"time"

	"github.com/bborbe/claude-supervisor/pkg/declaredwait"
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
	stateDir := os.Getenv("WHO_NEEDS_ME_STATE_DIR")
	if stateDir == "" {
		stateDir = expandHome("~/.claude/state/who-needs-me")
	}
	own := os.Getenv("CLAUDE_CODE_SESSION_ID")

	reg := sessionidentity.NewRegistry("")
	ages := transcriptage.New(transcriptage.Config{})

	return Sources{
		Registry:   func() (Registry, bool) { return RegistryRecords(reg) },
		TaskIndex:  func() fleetsessions.Index { return fleetsessions.BuildTaskIndex(ctx, fleetsessions.Config{}) },
		VaultIndex: func() *VaultIndex { return VaultIndexFromDisk(nil) },
		Colours: func() map[string]string {
			out := map[string]string{}
			for _, r := range fleetcolours.Read(ctx, fleetcolours.Config{}, "").Rows {
				out[r.SessionID] = r.Colour
			}
			return out
		},
		LoopSlugs: func() map[string]bool { return LoopSlugs(SweepGateDir()) },
		Signals: func() Signals {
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
				LiveIDs:       liveIDs,
				Records:       Load("needs", stateDir, own, nil),
				Panes:         panes,
				Tool:          Load("tool", stateDir, own, nil),
				WaitIDs:       waits,
				StuckMin:      stuckMin,
				Now:           time.Now(),
				TranscriptAge: ages.Age,
			})
		},
		Ages: func() map[string]*float64 {
			registry, ok := RegistryRecords(reg)
			if !ok {
				return nil
			}
			out := make(map[string]*float64, len(registry))
			for sid := range registry {
				if a, found := ages.Age(sid); found {
					v := a
					out[sid] = &v
				}
			}
			return out
		},
		ExitRecord: func() any { return nil },
		Fresh:      func() map[string]bool { return map[string]bool{} },
		Heartbeat: func() map[string]bool {
			out := map[string]bool{}
			workers, _ := liveworkers.ReadLive(liveworkers.HeartbeatDir(), 0, time.Now())
			for _, w := range workers {
				out[w.SessionID] = true
			}
			return out
		},
		Now: time.Now,
	}
}
