// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package keepercensus

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/bborbe/claude-supervisor/pkg"
)

// This file is slice 3 of the `keeper-census.py` → Go port: who keeps each page's
// session alive (`owner`, `_owner`, `_page_for`, `flagged_tick_keeps`,
// `keepers_of`, `_red`, `prefetch_owners`, `goal_rung_cannot`). The parity rows
// in testdata/keepers_golden.jsonl were captured from the Python by
// testdata/capture_keepers.py before the port existed.

// OwnerVerdict is one `owner()` answer: whether the subject's session is live,
// its loop state, and the shared resolver's verdict.
type OwnerVerdict struct {
	Live    bool
	Cadence string
	Owns    bool
	Cannot  bool
	Why     string
}

// World is the census's read model: the scanned pages plus the injected probes.
type World struct {
	Vault     string
	Live      map[string]map[string]any
	BySession map[string][]*Page
	// BySessionOrder is the scan order of BySession's keys (Python's dict order).
	// Empty falls back to sorted keys.
	BySessionOrder []string
	ByName         map[PageKey]*Page
	GoalTopics     map[string][]string
	Legs           map[string]bool
	// Cadence answers one subject's loop state. nil answers UNREADABLE.
	Cadence func(subject, branch, vault string) string
	Fleet   string
	// Now is the clock `FlaggedTickKeeps` reads. nil uses time.Now.
	Now func() time.Time

	mu     sync.Mutex
	owners map[PageKey]OwnerVerdict
}

// precedence orders the page kinds when one session is recorded by several
// pages: the highest tier decides.
var precedence = map[string]int{"topic": 0, "goal": 1, "task": 2, "fleet": 3, "none": 4}

// emptyIDs are every spelling of "no id recorded", compared case-insensitively.
var emptyIDs = map[string]bool{"": true, "[]": true, "null": true, "~": true}

// pageSessionID is the manager a goal, topic or task page records, or "" — the
// port of `owner.py`'s `page_session_id()`, read from the row's typed
// `claude_session_id`.
//
// ⚠️ Every spelling of "no id" is `""` here, and this is the only place that
// decides it: `claude_session_id: null` must not reach a liveness probe as the
// four-character string `null`, which answers ABSENT and licenses a resume.
func pageSessionID(value string) string {
	value = strings.Trim(strings.TrimSpace(value), `"'`)
	value = strings.TrimSpace(value)
	if emptyIDs[strings.ToLower(value)] {
		return ""
	}
	return value
}

// Owner returns the cached owner verdict for one subject — the port of
// `keeper-census.py`'s `owner(kind, name, world)`.
//
// ⚠️ The verdict is `pkg.VerdictOf(session, loop)`, the one place in the tree
// that combines the two signals. This function supplies the two facts and reads
// the answer; it never compares them itself.
func (w *World) Owner(kind, name string) OwnerVerdict {
	key := PageKey{Kind: kind, Name: name}
	w.mu.Lock()
	if cached, ok := w.owners[key]; ok {
		w.mu.Unlock()
		return cached
	}
	w.mu.Unlock()
	verdict := w.ownerUncached(kind, name)
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.owners == nil {
		w.owners = map[PageKey]OwnerVerdict{}
	}
	if cached, ok := w.owners[key]; ok {
		return cached
	}
	w.owners[key] = verdict
	return verdict
}

func (w *World) ownerUncached(kind, name string) OwnerVerdict {
	page := w.ByName[PageKey{Kind: kind, Name: name}]
	if page == nil {
		return OwnerVerdict{
			Cadence: "NO-PAGE",
			Cannot:  true,
			Why:     fmt.Sprintf("no %s page named %s", kind, name),
		}
	}
	sid := pageSessionID(page.Row.SessionID)
	session := pkg.SessionVerdictNone
	if sid != "" {
		if _, ok := w.Live[sid]; ok {
			session = pkg.SessionVerdictLive
		} else {
			session = pkg.SessionVerdictAbsent
		}
	}
	loop := pkg.LoopStateUnreadable
	if w.Cadence != nil {
		loop = w.Cadence(name, kind, w.Vault)
	}
	verdict, reason := pkg.VerdictOf(session, loop)
	return OwnerVerdict{
		Live:    session == pkg.SessionVerdictLive,
		Cadence: loop,
		Owns:    verdict == pkg.OwnershipOwner,
		Cannot:  verdict == pkg.OwnershipCannotTell,
		Why:     fmt.Sprintf("%s %s %s (%s)", kind, name, verdict, reason),
	}
}

// PageFor returns the page that decides one session's tier, or nil — the port of
// `keeper-census.py`'s `_page_for(sid, by_session)`.
func PageFor(sid string, bySession map[string][]*Page) *Page {
	pages := bySession[sid]
	if len(pages) == 0 {
		return nil
	}
	best := pages[0]
	for _, page := range pages[1:] {
		if precedence[page.Kind] < precedence[best.Kind] {
			best = page
		}
	}
	return best
}

// FlaggedTickKeeps reports whether the wrapper's flagged tick keeps this goal —
// the port of `keeper-census.py`'s `flagged_tick_keeps(page, world)`.
//
// ⚠️ Eligibility and provenance are two gates and both are required:
// `flaggedRowIneligible` asks only whether the flag is SET, and `FlagAdmitsRow`
// is the one place that decides whether a SET flag opens anything.
func FlaggedTickKeeps(ctx context.Context, page *Page, w *World) bool {
	if !w.Legs["goal"] {
		return false
	}
	now := time.Now()
	if w.Now != nil {
		now = w.Now()
	}
	// The CURRENT INSTANT, not today's date: a date reads as local midnight, which
	// would park a defer that already came due today for another full day.
	if flaggedRowIneligible(ctx, page.Row, now) {
		return false
	}
	return pkg.FlagAdmitsRow(page.Row)
}

// flaggedRowIneligible reports whether the row's flag does not make it eligible —
// the row-keyed twin of `pkg.FlaggedEligible`: the flag is set, the status is
// `in_progress`, and the defer date is neither deferred nor unreadable.
//
// The defer value is `defer_date_raw` when the index serves it (task rows) and
// `defer_date` otherwise (goal and topic rows, which serve the page scalar only
// there). A value that cannot be read is ineligible, never eligible.
func flaggedRowIneligible(ctx context.Context, row pkg.VaultAPIRow, now time.Time) bool {
	if !row.Flag {
		return true
	}
	if strings.TrimSpace(row.Status) != "in_progress" {
		return true
	}
	if row.DeferDateInvalid {
		return true
	}
	deferValue := row.DeferDateRaw
	if deferValue == "" {
		deferValue = row.DeferDate
	}
	if deferValue == "" {
		return false
	}
	state, _, err := pkg.DeferState(ctx, deferValue, now)
	if err == nil && state != pkg.DeferInvalid {
		return state == pkg.DeferDeferred
	}
	// Goal and topic rows serve the page scalar through GetString, which renders
	// a YAML timestamp as Go's time.Time.String() ("2026-12-12 00:00:00 +0000 UTC").
	// Parse that shape before calling the value unreadable.
	if instant, parseErr := time.Parse(
		"2006-01-02 15:04:05.999999999 -0700 MST", strings.TrimSpace(deferValue),
	); parseErr == nil {
		return instant.After(now)
	}
	return true
}

// KeepersOf returns (keepers, why, cannot) — who keeps this page's session
// alive, and whether the answer is a definite one — the port of
// `keeper-census.py`'s `keepers_of(page, world)`.
func KeepersOf(ctx context.Context, page *Page, w *World) ([]string, string, bool) {
	switch page.Kind {
	case "topic":
		if w.Legs["topic"] {
			return []string{"fleet round"}, "", false
		}
		return []string{}, "the fleet round has no topic keep-alive leg", false

	case "goal":
		type verdict struct {
			topic string
			v     OwnerVerdict
		}
		var verdicts []verdict
		for _, topic := range w.GoalTopics[page.Name] {
			verdicts = append(verdicts, verdict{topic, w.Owner("topic", topic)})
		}
		var claimants []string
		for _, tv := range verdicts {
			if tv.v.Owns {
				claimants = append(claimants, "topic mgr: "+tv.topic)
			}
		}
		if len(claimants) > 0 {
			return claimants, "", false
		}
		if len(verdicts) == 0 {
			if !w.Legs["goal"] {
				return []string{}, "goal is in no topic and the fleet round has no goal keep-alive leg", false
			}
			// The leg's population gate: `in_progress` / `execution` only, so any
			// other row is a green with no keeper.
			if page.Status != "in_progress" || page.Phase != "execution" {
				return []string{}, fmt.Sprintf(
					"goal is in no topic and outside the fleet leg's population (status %s, phase %s)",
					dashIfEmpty(page.Status), dashIfEmpty(page.Phase)), false
			}
			return []string{"fleet round"}, "", false
		}
		// One keeper does reach a topic-declared goal: the wrapper's flagged tick.
		// Two guards keep this from becoming a false green:
		//   * a `cannot-tell` topic keeps the answer below — the second-writer guard;
		//   * a declaring topic whose SESSION is live keeps it too, because the tick's
		//     `open-manager` branch fires only when the subject has no live manager.
		anyCannot := false
		anyLive := false
		for _, tv := range verdicts {
			if tv.v.Cannot {
				anyCannot = true
			}
			if tv.v.Live {
				anyLive = true
			}
		}
		if !anyCannot && !anyLive && FlaggedTickKeeps(ctx, page, w) {
			return []string{"wrapper flagged tick"}, "", false
		}
		states := make([]string, 0, len(verdicts))
		for _, tv := range verdicts {
			states = append(states, fmt.Sprintf("%s [%s]", tv.topic, tv.v.Cadence))
		}
		return []string{}, "declaring topic(s) have no live armed manager: " +
			strings.Join(states, ", "), anyCannot

	case "task":
		var claimants, deferred []string
		for _, goal := range page.Goals {
			verdict := w.Owner("goal", goal)
			if verdict.Owns {
				claimants = append(claimants, "goal mgr: "+goal)
			} else if verdict.Live {
				// the worker keep-alive defers whenever the goal manager's session is
				// merely LIVE, loop unread — so the fleet leg does not pick this worker up.
				deferred = append(deferred, fmt.Sprintf("%s [%s]", goal, verdict.Cadence))
			}
		}
		if len(claimants) > 0 {
			return claimants, "", false
		}
		// A goal name that resolves to no page is a page-record defect, and the answer
		// it leaves behind is cannot-tell — not "kept by the fleet round".
		unresolved := false
		for _, goal := range page.Goals {
			if w.Owner("goal", goal).Cannot {
				unresolved = true
			}
		}
		if len(deferred) > 0 {
			return []string{}, "goal manager session LIVE but its loop is not running: " +
				strings.Join(deferred, ", "), unresolved
		}
		if w.Legs["worker"] {
			return []string{"fleet round"}, "", unresolved
		}
		if len(page.Goals) == 0 {
			return []string{}, "task has no goal and the fleet round has no worker keep-alive leg", false
		}
		states := make([]string, 0, len(page.Goals))
		for _, goal := range page.Goals {
			states = append(states, fmt.Sprintf("%s [%s]", goal, w.Owner("goal", goal).Cadence))
		}
		return []string{}, "goal manager(s) absent and the fleet round has no worker keep-alive leg: " +
			strings.Join(states, ", "), unresolved
	}
	return []string{}, fmt.Sprintf("unhandled page kind %s", page.Kind), false
}

func dashIfEmpty(value string) string {
	if value == "" {
		return "—"
	}
	return value
}

// Red returns the red verdict for one row's keepers — the port of
// `keeper-census.py`'s `_red(keepers)`: "unkept", "double-kept", or "".
func Red(keepers []string) string {
	if len(keepers) == 0 {
		return "unkept"
	}
	if len(keepers) > 1 {
		return "double-kept"
	}
	return ""
}

// PrefetchOwners warms the owner cache concurrently, so `census()` is a lookup
// pass — the port of `keeper-census.py`'s `prefetch_owners(world)`.
func PrefetchOwners(w *World) {
	type pair struct{ kind, name string }
	pairs := map[pair]struct{}{}
	for sid := range w.Live {
		page := PageFor(sid, w.BySession)
		if page == nil {
			continue
		}
		switch page.Kind {
		case "topic", "goal":
			pairs[pair{page.Kind, page.Name}] = struct{}{}
		case "task":
			for _, goal := range page.Goals {
				pairs[pair{"goal", goal}] = struct{}{}
			}
		}
		if page.Kind == "goal" {
			// A goal row consults every topic that declares it.
			for _, topic := range w.GoalTopics[page.Name] {
				pairs[pair{"topic", topic}] = struct{}{}
			}
		}
	}
	if len(pairs) == 0 {
		return
	}
	keys := make([]pair, 0, len(pairs))
	for key := range pairs {
		keys = append(keys, key)
	}
	sort.Slice(keys, func(i, j int) bool {
		if keys[i].kind != keys[j].kind {
			return keys[i].kind < keys[j].kind
		}
		return keys[i].name < keys[j].name
	})
	workers := 8
	if len(keys) < workers {
		workers = len(keys)
	}
	jobs := make(chan pair)
	var wg sync.WaitGroup
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for job := range jobs {
				w.Owner(job.kind, job.name)
			}
		}()
	}
	for _, key := range keys {
		jobs <- key
	}
	close(jobs)
	wg.Wait()
}

// GoalRungCannot counts `in_progress` goal pages whose OWN rung reads
// `cannot-tell` — the port of `keeper-census.py`'s `goal_rung_cannot(world)`.
//
// ⚠️ A different population from the header's `cannot-tell=` count: that one is
// the per-row state from `KeepersOf`, which for a goal page reads the DECLARING
// TOPICS (never the goal's own rung) and for a task page reads each declared
// goal's rung.
func GoalRungCannot(w *World) int {
	count := 0
	for key, page := range w.ByName {
		if key.Kind != "goal" || page.Status != "in_progress" {
			continue
		}
		if w.Owner("goal", key.Name).Cannot {
			count++
		}
	}
	return count
}
