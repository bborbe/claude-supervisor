// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package jump

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
	"unicode"

	"github.com/bborbe/claude-supervisor/pkg/wnmsurface"
)

// AttentionQueue is `attention_queue(wnm, pmap)`: blocked sessions (permission /
// open question) joined to live panes, newest-first.
//
// The caller's own pane is excluded: jumping to yourself is a no-op, and the entry
// is usually not even yours — a headless supervisor worker inherits WEZTERM_PANE
// from the session that spawned it. Its prompts are answered via
// `mcp__supervisor__*`, never by a jump.
//
// Classification goes through `pkg/wnmsurface`, the Go port of who-needs-me.py's
// predicates, so the two surfaces cannot disagree about who needs you.
func AttentionQueue(ctx context.Context, pmap PaneMap, deps Deps, errOut io.Writer) []wnmsurface.Record {
	me := ""
	if deps.Getenv != nil {
		me = deps.Getenv("WEZTERM_PANE")
	}

	var records []wnmsurface.Record
	if deps.LoadNeeds != nil {
		records = deps.LoadNeeds()
	}
	var liveIDs map[string]struct{}
	if deps.LiveSessionIDs != nil {
		if ids, ok := deps.LiveSessionIDs(); ok {
			liveIDs = ids
		}
	}
	var transcriptAge func(string) time.Duration
	if deps.TranscriptAge != nil {
		transcriptAge = deps.TranscriptAge
	} else {
		transcriptAge = func(string) time.Duration { return 0 }
	}
	quiet := wnmsurface.QuietSessionIDs(records, liveIDs, transcriptAge, liveWindow)

	cfg := wnmsurface.Config{
		ProjectsDir:       deps.ProjectsDir,
		ObsidianRoot:      deps.ObsidianRoot,
		TaskStatusFetcher: deps.TaskStatusFetcher,
		CloserCache:       map[string]string{},
	}
	postedCloser := func(string) string { return "" }
	if deps.PostedCloser != nil {
		postedCloser = deps.PostedCloser
	}
	taskStatus := deps.TaskStatus
	if taskStatus == nil {
		taskStatus = func(rec wnmsurface.Record) string {
			status, found, err := wnmsurface.TaskStatusFromCloser(ctx, cfg, rec)
			if err != nil || !found {
				return ""
			}
			return status
		}
	}

	panesForWNM := make(map[string]wnmsurface.Pane, pmap.Len())
	for _, id := range pmap.IDs() {
		p, _ := pmap.Get(id)
		panesForWNM[id] = wnmsurface.Pane{PaneID: p.PaneID, Title: p.Title}
	}

	needs := make([]wnmsurface.Record, 0, len(records))
	for _, rec := range records {
		if !wnmsurface.IsLive(rec, panesForWNM, quiet) {
			continue
		}
		if rec.Pane == "" || rec.Pane == me {
			continue
		}
		needs = append(needs, wnmsurface.ReclassifyIdle(ctx, cfg, rec, postedCloser(rec.SessionID)))
	}

	openPanes := map[string]struct{}{}
	for _, rec := range needs {
		if wnmsurface.IsOpenGate(ctx, cfg, rec, nil, taskStatus, false) {
			openPanes[rec.Pane] = struct{}{}
		}
	}
	blocked := make([]wnmsurface.Record, 0, len(needs))
	for _, rec := range needs {
		if wnmsurface.IsOpenGate(ctx, cfg, rec, openPanes, taskStatus, false) {
			blocked = append(blocked, rec)
		}
	}

	var owners map[string]string
	var ownersOK bool
	if deps.PaneSessionsFn != nil {
		owners, ownersOK = deps.PaneSessionsFn(pmap)
	} else {
		owners, ownersOK = PaneSessions(pmap, deps)
	}
	if !ownersOK {
		_, _ = io.WriteString(errOut, "   · ⚠️ `ps` unreadable — the ownership filter did not run; every attention row below is kept unchecked\n")
	}
	kept := make([]wnmsurface.Record, 0, len(blocked))
	for _, rec := range blocked {
		if !ownersOK {
			kept = append(kept, rec)
			continue
		}
		cur, found := owners[rec.Pane]
		if !found || rec.SessionID == "" || cur == rec.SessionID {
			kept = append(kept, rec)
		}
	}
	dropped := len(blocked) - len(kept)

	sort.SliceStable(kept, func(i, j int) bool { return kept[i].TS > kept[j].TS })
	if dropped > 0 {
		_, _ = fmt.Fprintf(errOut, "   · %d stale attention row(s) hidden — their pane id now belongs to a different session\n", dropped)
	}
	return kept
}

// LoadVisited is `load_visited()`: `{session_id: last-jumped-to unix ts}`. A
// missing or corrupt file reads as empty.
func LoadVisited(deps Deps) map[string]float64 {
	visited := map[string]float64{}
	raw, err := readFile(deps.VisitedPath)
	if err != nil {
		return visited
	}
	var decoded map[string]any
	if err := json.Unmarshal(raw, &decoded); err != nil {
		return visited
	}
	if decoded == nil {
		return visited
	}
	out := make(map[string]float64, len(decoded))
	for key, value := range decoded {
		if number, ok := value.(float64); ok {
			out[key] = number
		}
	}
	return out
}

// RecordVisit is `record_visit(sid, visited)`: stamp a session as
// just-jumped-to. Best effort: a failed write costs rotation, not the jump.
func RecordVisit(sid string, visited map[string]float64, deps Deps) {
	if sid == "" {
		return
	}
	now := nowOf(deps)
	visited[sid] = float64(now.UnixNano()) / 1e9
	dir := filepath.Dir(deps.VisitedPath)
	if err := os.MkdirAll(dir, 0o750); err != nil {
		return
	}
	payload, err := json.Marshal(visited)
	if err != nil {
		return
	}
	tmp := deps.VisitedPath + ".tmp"
	if err := os.WriteFile(tmp, payload, 0o600); err != nil {
		return
	}
	_ = os.Rename(tmp, deps.VisitedPath)
}

// IsFresh is `is_fresh(rec, visited, cooldown_s, now)`: should this entry be
// offered by a bare jump right now?
//
// Three ways to be fresh, and the middle one is the point: a gate raised AFTER you
// last jumped there is new work, not the thing you skipped, so it comes back
// immediately rather than waiting out the cooldown.
func IsFresh(rec wnmsurface.Record, visited map[string]float64, cooldown time.Duration, now time.Time) bool {
	seen, found := visited[rec.SessionID]
	if !found {
		return true
	}
	if rec.TS > seen {
		return true
	}
	return now.Sub(unixFloat(seen)) > cooldown
}

// PickNext is `pick_next(q, visited, cooldown_s)`: `(record, skipped_count)`.
// Never dead-ends: with everything in cooldown it returns the least-recently-
// visited entry, so repeated calls still rotate.
func PickNext(q []wnmsurface.Record, visited map[string]float64, cooldown time.Duration, now time.Time) (wnmsurface.Record, int) {
	rec, skipped, _ := pickNextIndex(q, visited, cooldown, now)
	return rec, skipped
}

// pickNextIndex is PickNext plus the chosen queue index, so the --list renderer
// can mark the exact row the Python marks with `r is nxt`.
func pickNextIndex(q []wnmsurface.Record, visited map[string]float64, cooldown time.Duration, now time.Time) (wnmsurface.Record, int, int) {
	fresh := make([]int, 0, len(q))
	for i, rec := range q {
		if IsFresh(rec, visited, cooldown, now) {
			fresh = append(fresh, i)
		}
	}
	if len(fresh) > 0 {
		return q[fresh[0]], len(q) - len(fresh), fresh[0]
	}
	best := 0
	bestSeen := math.Inf(1)
	for i, rec := range q {
		seen, found := visited[rec.SessionID]
		if !found {
			seen = 0
		}
		if seen < bestSeen {
			bestSeen = seen
			best = i
		}
	}
	if len(q) == 0 {
		return wnmsurface.Record{}, 0, -1
	}
	return q[best], len(q), best
}

// Age is who-needs-me's `age(ts)`: `5m`, `1h05m`.
func Age(ts float64, now time.Time) string {
	seconds := float64(now.UnixNano())/1e9 - ts
	m := int(math.Floor(seconds / 60))
	if m < 60 {
		return fmt.Sprintf("%dm", m)
	}
	hours := floorDiv(m, 60)
	return fmt.Sprintf("%dh%02dm", hours, m-hours*60)
}

// StripStatusGlyph is who-needs-me's `strip_status_glyph(text)`: a name without
// Claude Code's leading status glyph.
func StripStatusGlyph(text string) string {
	runes := []rune(strings.TrimSpace(text))
	for len(runes) > 0 {
		c := runes[0]
		if unicode.IsLetter(c) || unicode.IsDigit(c) || strings.ContainsRune("/~._-", c) {
			break
		}
		runes = []rune(strings.TrimSpace(string(runes[1:])))
	}
	return string(runes)
}

// NameOf is who-needs-me's `name_of(rec, pmap, registry)`: the session's name,
// preferring the name it actually holds.
func NameOf(rec wnmsurface.Record, pmap PaneMap, registry map[string]string) string {
	if name := currentSessionName(rec, registry); name != "" {
		return name
	}
	if paneOwner(rec, pmap, registry) != "" {
		return shortID(rec.SessionID)
	}
	if p, ok := pmap.Get(rec.Pane); ok {
		if title := StripStatusGlyph(p.Title); title != "" {
			return title
		}
		return pyBasename(rec.Cwd)
	}
	return pyBasename(rec.Cwd) + " (pane gone)"
}

func currentSessionName(rec wnmsurface.Record, registry map[string]string) string {
	if len(registry) > 0 {
		if name := registry[rec.SessionID]; name != "" {
			return name
		}
	}
	return rec.SessionName
}

func paneOwner(rec wnmsurface.Record, pmap PaneMap, registry map[string]string) string {
	if len(registry) == 0 {
		return ""
	}
	p, _ := pmap.Get(rec.Pane)
	title := StripStatusGlyph(p.Title)
	if title == "" {
		return ""
	}
	keys := make([]string, 0, len(registry))
	for sid := range registry {
		keys = append(keys, sid)
	}
	sort.Strings(keys)
	for _, sid := range keys {
		if sid != rec.SessionID && StripStatusGlyph(registry[sid]) == title {
			return sid
		}
	}
	return ""
}

func shortID(sid string) string {
	if sid == "" {
		sid = "?"
	}
	runes := []rune(sid)
	if len(runes) > 8 {
		runes = runes[:8]
	}
	return "session " + string(runes)
}

func unixFloat(ts float64) time.Time {
	sec := int64(ts)
	nsec := int64((ts - float64(sec)) * 1e9)
	return time.Unix(sec, nsec)
}

func floorDiv(a, b int) int {
	q := a / b
	if (a%b != 0) && ((a < 0) != (b < 0)) {
		q--
	}
	return q
}
