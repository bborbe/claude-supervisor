// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package main

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/bborbe/claude-supervisor/pkg/contextusage"
)

// `claude-wrapper context-usage` — the fleet's context-window report.

// paneListTimeout bounds the wezterm pane query. The Python delegated to
// who-needs-me.py's wezterm_panes(), which ran `wezterm cli list` with a 120 s budget
// (then a 30 s retry); the Go form runs one attempt and must not inherit an unbounded
// context.Background().
const paneListTimeout = 120 * time.Second

func init() {
	registerSubcommand("context-usage", func(argv []string) int {
		return runContextUsage(context.Background(), argv)
	})
}

// runContextUsage parses the flags, reads the stores and renders the report.
func runContextUsage(ctx context.Context, argv []string) int {
	opts := contextusage.Options{Threshold: 70}
	selfPct := false
	for i := 0; i < len(argv); i++ {
		switch argv[i] {
		case "--compactable":
			opts.Compactable = true
		case "--self-pct":
			selfPct = true
		case "--threshold", "--threshold-tokens", "--over":
			if i+1 >= len(argv) {
				return 2
			}
			value, err := strconv.ParseFloat(argv[i+1], 64)
			if err != nil {
				return 2
			}
			switch argv[i] {
			case "--threshold":
				opts.Threshold = value
			case "--threshold-tokens":
				opts.Tokens = &value
			case "--over":
				opts.Over = &value
			}
			i++
		default:
			return 2
		}
	}
	state := expandHome("~/.claude/state")
	store := loadContextStore(filepath.Join(state, "context"))
	self := os.Getenv("CLAUDE_CODE_SESSION_ID")
	if selfPct {
		return contextusage.SelfPct(os.Stdout, store, self)
	}
	// ⚠️ **Read ONCE and reuse.** The Python reads each live set a single time; calling the
	// probes twice lets the row build and the render see DIFFERENT snapshots — a session
	// that dies between the two calls renders with the old pane and the new liveness, and
	// the report contradicts itself.
	liveCtx, cancelLive := context.WithTimeout(ctx, paneListTimeout)
	live := contextusage.LivePanes(liveCtx)
	cancelLive()
	sessions := contextusage.LiveSessions(expandHome("~/.claude/sessions"))
	rows := contextusage.BuildRows(contextusage.RowDeps{
		Context:  store,
		Needs:    loadAttentionStore(filepath.Join(state, "attention"), "needs"),
		Tools:    loadAttentionStore(filepath.Join(state, "attention"), "tool"),
		Live:     live,
		Sessions: sessions,
		Self:     self,
	})
	return contextusage.Render(os.Stdout, rows, opts, live, sessions, float64(time.Now().Unix()))
}

// loadContextStore reads `<sid>.json` records, keyed by session id.
func loadContextStore(dir string) map[string]map[string]any {
	return loadJSONDir(dir, "*.json")
}

// loadAttentionStore reads `<sid>.<kind>.json` records, keyed by session id.
func loadAttentionStore(dir, suffix string) map[string]map[string]any {
	return loadJSONDir(dir, "*."+suffix+".json")
}

// loadJSONDir reads every file matching pattern, keyed by its session id.
func loadJSONDir(dir, pattern string) map[string]map[string]any {
	paths, err := filepath.Glob(filepath.Join(dir, pattern))
	if err != nil {
		return nil
	}
	out := make(map[string]map[string]any, len(paths))
	for _, path := range paths {
		raw, readErr := os.ReadFile(path)
		if readErr != nil {
			continue
		}
		var record map[string]any
		if json.Unmarshal(raw, &record) != nil {
			continue
		}
		sid, _ := record["session_id"].(string)
		if sid == "" {
			base := filepath.Base(path)
			sid = strings.SplitN(base, ".", 2)[0]
		}
		out[sid] = record
	}
	return out
}
