// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"sync"
	"time"
)

// resumeChurnFileName is the file the per-row resume counter is persisted to.
//
// It sits beside progress-stall.json for the same reason that clock does: both
// are the tick's own state, the daemon restarts on every deploy, and a counter
// that reset on each restart could never reach its limit.
const resumeChurnFileName = "resume-churn.json"

// resumeChurnLimit is how many consecutive resumes a row may take with no change
// to its progress fingerprint before the tick stops resuming it.
//
// It is the N in the criterion: the resumes land at 1, 2 and 3, and the fourth
// attempt is withheld. The absence of resume #4 is the assertion, so this number
// is load-bearing — a log-only implementation that never gates the resume would
// keep climbing past it.
const resumeChurnLimit = 3

// resumeChurnStamp is one row's resume counter.
type resumeChurnStamp struct {
	// Fingerprint is the progress reading the resumes were counted against —
	// `progressReading`, the same pair the stall clock keys on.
	Fingerprint string `json:"fingerprint"`
	// Consecutive is how many resumes have run without the fingerprint moving.
	Consecutive int `json:"consecutive"`
	// Since is when the current consecutive run started.
	Since time.Time `json:"since"`
}

// resumeChurnTracker counts consecutive resumes that produced no progress.
//
// The map is loaded once per process and persisted on every change, so a restart
// resumes the count rather than resetting it — the same contract as the stall
// clock, and for the same reason: a deploy must not hand a churning row a fresh
// allowance.
type resumeChurnTracker struct {
	dir string

	mu     sync.Mutex
	mem    map[string]resumeChurnStamp
	loaded bool
}

// newResumeChurnTracker builds a tracker over dir. An empty dir keeps the count
// in memory only, which is what a fixture without a state directory gets.
func newResumeChurnTracker(dir string) *resumeChurnTracker {
	return &resumeChurnTracker{dir: dir}
}

// Withheld reports whether the next resume of key must be withheld, and how many
// consecutive non-moving resumes are already recorded.
//
// It never mutates: the count advances only when a resume actually happens
// (Record), so a read-only caller — the GET endpoint — cannot spend a row's
// allowance. First sight and a moved fingerprint both read as not withheld, so a
// row is never held on evidence the tick has not seen.
func (p *resumeChurnTracker) Withheld(key, fingerprint string) (int, bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.loadLocked()
	stamp, ok := p.mem[key]
	if !ok || stamp.Fingerprint != fingerprint {
		return 0, false
	}
	return stamp.Consecutive, stamp.Consecutive >= resumeChurnLimit
}

// Record counts one resume of key and returns the consecutive count it landed
// on. A fingerprint that moved since the last resume restarts the count at 1, so
// a row that makes progress is never capped.
func (p *resumeChurnTracker) Record(key, fingerprint string, now time.Time) int {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.loadLocked()
	stamp, ok := p.mem[key]
	if !ok || stamp.Fingerprint != fingerprint || stamp.Consecutive < 1 {
		p.mem[key] = resumeChurnStamp{Fingerprint: fingerprint, Consecutive: 1, Since: now}
	} else {
		stamp.Consecutive++
		p.mem[key] = stamp
	}
	p.persistLocked()
	return p.mem[key].Consecutive
}

// Clear forgets the counts of keys and returns how many were counted.
func (p *resumeChurnTracker) Clear(keys []string) int {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.loadLocked()
	cleared := 0
	for _, key := range keys {
		if _, ok := p.mem[key]; !ok {
			continue
		}
		delete(p.mem, key)
		cleared++
	}
	if cleared > 0 {
		p.persistLocked()
	}
	return cleared
}

func (p *resumeChurnTracker) loadLocked() {
	if p.loaded {
		return
	}
	p.loaded = true
	p.mem = map[string]resumeChurnStamp{}
	if p.dir == "" {
		return
	}
	body, err := os.ReadFile(p.path()) // #nosec G304 -- daemon state dir, not request input
	if err != nil {
		return
	}
	// Decode into a local and adopt it only when it is a real map. A file holding
	// the JSON literal `null` unmarshals with no error and a nil map, and assigning
	// a nil map into p.mem would panic on the next write — a crash loop that the
	// file would reload on every start.
	var loaded map[string]resumeChurnStamp
	if err := json.Unmarshal(body, &loaded); err != nil || loaded == nil {
		return
	}
	p.mem = loaded
}

func (p *resumeChurnTracker) persistLocked() {
	if p.dir == "" {
		return
	}
	if err := os.MkdirAll(p.dir, 0o700); err != nil {
		return
	}
	body, err := json.Marshal(p.mem)
	if err != nil {
		return
	}
	tmp, err := os.CreateTemp(p.dir, "*.json.tmp")
	if err != nil {
		return
	}
	name := tmp.Name()
	// A successful rename removes the temp name, so this only cleans up a failed
	// write.
	defer func() { _ = os.Remove(name) }()
	if _, err := tmp.Write(body); err != nil {
		_ = tmp.Close()
		return
	}
	if err := tmp.Close(); err != nil {
		return
	}
	_ = os.Rename(name, p.path())
}

func (p *resumeChurnTracker) path() string {
	return filepath.Join(p.dir, resumeChurnFileName)
}

// resumeChurnFor builds the resume counter once per tick, over the same state
// directory the row cache uses, so the count survives a restart.
func (t *FlaggedTick) resumeChurnFor(ctx context.Context) *resumeChurnTracker {
	t.resumeChurnOnce.Do(func() {
		t.resumeChurn = newResumeChurnTracker(t.flaggedCacheDir(ctx))
	})
	return t.resumeChurn
}

// ClearResumeChurn lifts the resume-churn hold of the rows with these keys. The
// event wake calls it when the event a row waited for has happened: the earlier
// resumes found nothing to do because of that wait, which is now over.
func (t *FlaggedTick) ClearResumeChurn(ctx context.Context, keys []string) {
	if cleared := t.resumeChurnFor(ctx).Clear(keys); cleared > 0 {
		t.logf("flagged-tick: %s cleared rows=%d — the awaited event happened", reasonResumeChurn, cleared)
	}
}

// resumeChurnHold reports whether row has been resumed resumeChurnLimit times in
// a row without moving.
//
// The signal is progressReading — the same fingerprint the stall clock keys on —
// so the two gates agree about what "progress" means, and a row that writes its
// `# Progress` section or ticks a box is never held here. A row whose fingerprint
// has moved since its last resume reads as not held, and the count restarts when
// it is next resumed.
//
// It is a SKIP, not a refusal: the row is not defective, it is churning, and the
// next `# Progress` write clears it on the tick after it lands.
//
// ⚠️ A manager (goal/topic) row is never held. It has no task page, so
// progressReading is the constant `"|"` and can never move — holding it would be
// permanent, the same failure liveRowChanged's `row.Kind != "task"` guard exists
// to prevent.
//
// ⚠️ A row whose session directory is gone is never held either, for the same
// reason: the counter describes a conversation that no longer exists, so resuming
// it is a fresh start rather than a repeat. The fingerprint reads the row's own
// page, and with no session left to write one the hold could never clear — the
// row would be permanently unopenable while its flag said otherwise.
// progressStalledHold returns before arming its clock for exactly this case.
func (t *FlaggedTick) resumeChurnHold(ctx context.Context, row FlaggedRow) (string, bool) {
	if row.Kind != "task" {
		return "", false
	}
	if t.sessionStoreGone(ctx, row) {
		return "", false
	}
	count, held := t.resumeChurnFor(ctx).Withheld(row.Key(), progressReading(row))
	if !held {
		return "", false
	}
	t.logf("flagged-tick: %s row=%s consecutive=%d — not resumed", reasonResumeChurn, row.Key(), count)
	return reasonResumeChurn, true
}

// recordResume counts one row the tick has just opened and logs the per-resume
// measurement.
//
// The line is the artifact SC4's window scan reads: one per resume, carrying the
// row key and the consecutive count, so the per-row maximum over a window is a
// scan over these lines rather than a hand-kept tally.
//
// ⚠️ A manager (goal/topic) row is not counted. It is resumed every tick once the
// hold is gone, and its fingerprint is the constant `"|"`, so counting it would
// climb `consecutive` 3→4→5 forever — noise, and a false "churning" signal.
func (t *FlaggedTick) recordResume(ctx context.Context, row FlaggedRow, now time.Time) {
	if row.Kind != "task" {
		return
	}
	count := t.resumeChurnFor(ctx).Record(row.Key(), progressReading(row), now)
	t.logf("resume row=%s consecutive=%d", row.Key(), count)
}
