// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package sweepgate

import (
	"context"
	"io"
	"log"
	"os"
	"strings"
	"time"

	libtime "github.com/bborbe/time"
)

// wakeTimeout bounds one wake invocation. A pane wake types one prompt and
// returns; a hung wake must not stall the tick, so it is abandoned at this bound.
const wakeTimeout = 60 * time.Second

// Runner ticks every configured subject on an interval until the context ends.
type Runner interface {
	Run(ctx context.Context) error
}

// TickRunner is the periodic tick. Its collaborators are exported fields, the
// same shape as pkg.FlaggedTick, so a test can drive it without a vault.
//
// Configs carries one Config per configured subject, each with Subject set. Base
// is the config those were expanded from; when Base.Armed is set, every pass also
// ticks the subjects a live manager has armed (ArmedSubjects) — read fresh each
// pass, because a manager arms and stands down between passes.
type TickRunner struct {
	Configs  []Config
	Base     Config
	Interval time.Duration
	Logf     func(format string, args ...any)

	// Tasks is the vault-index read every pass lists and resolves through. It is
	// required: a pass with no source cannot answer which tasks exist, and the
	// fail-closed answer is a skipped tick, never an empty frame.
	Tasks TaskSource

	// NewPass builds one pass's snapshot of the subject-independent reads. It is
	// called once per pass and the result is handed to every subject in that pass,
	// which is what makes a pass read each vault's task rows once rather than
	// twice per subject. nil means NewSharedReads(Tasks); it is a field rather
	// than a direct call so a test can count the scans without a vault.
	NewPass func() *SharedReads

	// armedLast is the armed set the previous pass derived, keyed by slug. It is
	// what makes "newly armed" a fact about the arm rather than about a file.
	armedLast map[string]bool

	// events folds the attention event logs incrementally across ticks, so a
	// subject's read costs one directory listing plus the bytes appended since
	// the previous read instead of re-parsing every log. See eventLogCache.
	events *eventLogCache

	// eventIdx is the event-log snapshot's item index and sorted slice, kept
	// across passes: the memo already rebuilds when the snapshot slice is
	// replaced, so a pass whose event logs did not change reuses the index and
	// its sort instead of re-sorting ~160k records (0.07 s per pass on the
	// v0.577.0 profile).
	eventIdx *eventIndexMemo
}

// eventSnapshotFor is this subject's one read of the event logs, taken when its
// tick starts. It is per subject, not per pass, so every subject reads the feed
// as fresh as it did before the cache: a pass over a dozen subjects runs for
// minutes, and a pass-wide snapshot would hand the last subject a feed that old.
//
// The tick states its own listing bound (eventScanTTL) so a shared cache keeps
// one listing across a pass over many subjects while the board readers' 2 s
// bound still applies to them.
func (r *TickRunner) eventSnapshotFor(ctx context.Context, feedDir string) *eventSnapshot {
	if r.events == nil {
		r.events = newEventLogCache()
	}
	return &eventSnapshot{records: r.events.itemsWithTTL(ctx, feedDir, eventScanTTL)}
}

// Run ticks immediately, then waits one interval between passes.
//
// A daemon that restarts after a deploy must not wait a full interval to
// re-render, so the first pass runs before the first wait. The loop is
// sequential: a pass that overruns the interval delays the next pass rather than
// starting a second one concurrently.
func (r *TickRunner) Run(ctx context.Context) error {
	interval := r.Interval
	if interval <= 0 {
		interval = DefaultInterval
	}
	for {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		r.tickOnce(ctx)
		timer := time.NewTimer(interval)
		select {
		case <-ctx.Done():
			timer.Stop()
			return ctx.Err()
		case <-timer.C:
		}
	}
}

// tickOnce runs one pass over every configured subject, then every armed one.
//
// One SharedReads is built for the pass and handed to every subject in it, so a
// pass scans each vault's `25 Tasks/` once instead of twice per subject. It is
// NOT kept across passes: a page edited between two passes must be observed by
// the second, so the snapshot's lifetime is exactly this function's body.
func (r *TickRunner) tickOnce(ctx context.Context) {
	shared := r.newPass()
	// One read of the open cards for the whole pass: every subject's card build
	// wants the same list, and rebuilding it per subject was the daemon's largest
	// allocation term (OpenCards 595 MB cum of a 122 MB/s rate, 2026-12-11).
	cards := &cardsMemo{}
	// One index of the event-log snapshot for the whole pass: OpenCards and
	// ReadFeedRecords both build the same map and sorted slice from it. It is
	// kept on the runner across passes; the memo rebuilds when the snapshot
	// slice is replaced.
	if r.eventIdx == nil {
		r.eventIdx = &eventIndexMemo{}
	}
	eventIdx := r.eventIdx
	// One fleet snapshot load and one write for the whole pass: the store is
	// fleet-wide, so persisting it per subject re-read and re-encoded the 1.2 MB
	// document once per subject (212 MB of a 150 s profile, 2026-12-21).
	fleet := newFleetSnapshotPass()
	// One memo of the goal/topic page reads for the whole pass: a subject's own
	// page is read by ResolveSubject and again by its row, and a topic's member
	// goals are read by the topic's render as well.
	pages := newPageMemo(r.Base.SubjectPages)
	// One memo each of the worker-manager records, the attention store and the
	// legacy needs files: each is read by two consumers (SubjectHasManager and
	// CardsForSubject; ReadFeedRecords and OpenCards) that otherwise read it
	// twice per pass, and ManagerSubject read a record once per subject and card.
	manager := newManagerMemo()
	store := newStoreItemsMemo()
	legacyNeeds := newLegacyNeedsMemo()
	for _, cfg := range r.passConfigs(ctx) {
		if ctx.Err() != nil {
			break
		}
		cfg.cards = cards
		cfg.eventIdx = eventIdx
		cfg.fleet = fleet
		cfg.manager = manager
		cfg.store = store
		cfg.legacyNeeds = legacyNeeds
		if pages != nil {
			cfg.SubjectPages = pages
		}
		r.tickSubject(ctx, cfg, shared)
	}
	// The quarantine path inside persist reads cfg.Now; a hand-built runner's
	// Base carries no clock, so default it here rather than panic.
	base := r.Base
	if base.Now == nil {
		base.Now = libtime.NewCurrentDateTime()
	}
	fleet.persist(ctx, base, newLogWriter(r.logfFor(r.Base), ""))
}

// newPass builds the snapshot one pass reads through.
func (r *TickRunner) newPass() *SharedReads {
	if r.NewPass != nil {
		return r.NewPass()
	}
	return NewSharedReads(r.taskSource())
}

// taskSource is the index read this runner's passes go through.
//
// It prefers the runner's own field, then the base config's, then the first
// configured subject's: a pass must read the tasks through the SAME source the
// config was wired with, and a runner assembled by hand in a test carries the
// source on whichever of the three it set. A pass that found none fails closed
// at the scan (ErrNoTaskSource) rather than rendering over zero tasks.
func (r *TickRunner) taskSource() TaskSource {
	if r.Tasks != nil {
		return r.Tasks
	}
	if r.Base.Tasks != nil {
		return r.Base.Tasks
	}
	for _, cfg := range r.Configs {
		if cfg.Tasks != nil {
			return cfg.Tasks
		}
	}
	return nil
}

// passConfigs is this pass's subject set: the configured subjects, then the
// armed subjects that are not already configured.
//
// The enumeration is logged on EVERY pass, including one that adds nothing: a
// pass that found no armed subject and a pass that never looked must not read
// the same in the log.
func (r *TickRunner) passConfigs(ctx context.Context) []Config {
	if !r.Base.Armed {
		return r.Configs
	}
	logf := r.logfFor(r.Base)
	seen := make(map[string]bool, len(r.Configs))
	for _, cfg := range r.Configs {
		seen[foldSubject(ctx, cfg.Subject)] = true
	}
	armed, withheld := ArmedSubjects(ctx, r.Base)
	configs := append([]Config{}, r.Configs...)
	added := make([]string, 0, len(armed))
	armedNow := make(map[string]bool, len(armed))
	for _, subject := range armed {
		key := foldSubject(ctx, subject)
		armedNow[key] = true
		if seen[key] {
			continue
		}
		seen[key] = true
		child := childConfig(r.Base, subject)
		child.newlyArmed = !r.armedLast[key]
		configs = append(configs, child)
		added = append(added, subject)
	}
	r.armedLast = armedNow
	logf("sweep-gate subjects: configured=%d armed=%d added=%d [%s]",
		len(r.Configs), len(armed), len(added), strings.Join(added, "; "))
	if len(withheld) > 0 {
		logf("sweep-gate subjects: withheld=%d [%s]", len(withheld), strings.Join(withheld, "; "))
	}
	return configs
}

// tickSubject ticks one subject and never stops the pass.
//
// shared is the pass's snapshot, built by tickOnce; every subject of the pass
// reads through the same one.
//
// stdout is discarded: the daemon has no Monitor, so the change signal is the
// log line plus the tick file's mtime. A subject that fails is named through the
// stderr line's prefix and the next subject still runs.
func (r *TickRunner) tickSubject(ctx context.Context, cfg Config, shared *SharedReads) {
	cfg.events = r.eventSnapshotFor(ctx, cfg.FeedDir)
	logf := r.logfFor(cfg)
	stderr := newLogWriter(logf, "sweep-gate "+cfg.Subject+": ")
	reason := "digest differs"
	baseline := false
	var prevState State
	if statePath, err := StatePath(ctx, cfg, cfg.Subject); err == nil {
		if _, failReason, _ := LoadStored(ctx, statePath); failReason != "" {
			reason = failReason
		}
		baseline = r.baselineTick(cfg, statePath)
		prevState, _ = LoadState(ctx, statePath)
	}
	if exit := Tick(ctx, cfg, shared, io.Discard, stderr, CardBuilder(cfg)); exit == ExitChange {
		logf("sweep-gate %s: VERDICT change (%s)", cfg.Subject, reason)
		if baseline {
			// A newly armed subject's first tick reads as a change against no
			// digest, or against a stale one, and its manager has just run the round
			// that armed it. Waking on it would type one prompt per newly armed
			// subject in a single pass. The tick has recorded the digest, so the
			// next real change wakes.
			logf("sweep-gate %s: WAKE skipped (baseline tick of a newly armed subject)",
				cfg.Subject)
			return
		}
		if wake, why := r.wakeDecision(ctx, cfg, prevState); !wake {
			logf("sweep-gate %s: WAKE skipped (non-actionable change: %s)",
				cfg.Subject, why)
			return
		}
		r.wake(ctx, cfg, logf)
	}
}

// wakeDecision reports whether the digest change just ticked wakes the manager,
// and, when it does not, the reason the wake is skipped.
//
// It compares prev — the state read from the state file before Tick ran —
// against the state this tick stored, so a change that only moves a
// non-actionable input (session, a row removed, a rename, a stuck falling) wakes
// nobody. A sleep-state flip wakes on its own: the digest's `|asleep` suffix
// moves with it while the rows are identical. A missing baseline or an
// unreadable state fails open: it wakes.
func (r *TickRunner) wakeDecision(ctx context.Context, cfg Config, prev State) (bool, string) {
	statePath, err := StatePath(ctx, cfg, cfg.Subject)
	if err != nil {
		return true, ""
	}
	cur, _ := LoadState(ctx, statePath)
	if prev.Asleep != cur.Asleep {
		return true, ""
	}
	return WakeActionable(prev.Wake, cur.Wake)
}

// baselineTick reports whether this tick only records a baseline for a newly
// armed subject, so a change it reads wakes nobody.
//
// "Newly armed" is a fact about the arm: the previous pass did not derive this
// subject. It used to be read off the state file's absence, which is a fact
// about a file — a subject ticked long ago (it was configured once, or armed by
// an earlier manager) kept a stale digest, read as a change on its first pass
// back, and was woken straight after the round that armed it.
//
// The stored digest still decides one case: a subject the previous pass did not
// derive whose digest is FRESH (younger than two intervals) is not new at all —
// the daemon restarted, and its in-memory armed set is empty. Treating that as
// a baseline would swallow one real change per armed subject on every restart.
func (r *TickRunner) baselineTick(cfg Config, statePath string) bool {
	if !cfg.newlyArmed {
		return false
	}
	info, err := os.Stat(statePath)
	if err != nil {
		return true // no digest at all, or one that cannot be dated: nothing to compare with
	}
	interval := r.Interval
	if interval <= 0 {
		interval = DefaultInterval
	}
	clock := cfg.Now
	if clock == nil {
		clock = libtime.NewCurrentDateTime()
	}
	return time.Time(clock.Now()).Sub(info.ModTime()) > 2*interval
}

// Wake runs the configured wake for a verdict change and returns the wake's own
// one-line result (`WOKEN pane=… session=… live=yes`, `SKIP skip:…`, `NO-PANE …`,
// …), trimmed, or "" when no wake is configured or it returned nothing.
//
// It is the port of the vault script's stdout CHANGE line: the vault sweep-gate.py
// woke a manager by printing a line a Monitor read; the Go tick has no Monitor, so
// on ExitChange it types the wake prompt into the subject's manager pane. A no-op
// when no wake is configured.
// Exported as a function (not only a method) so the one-shot tick mode in main can
// invoke it too — that mode calls Tick directly and bypasses TickRunner — and so
// the wake route (`handler.SweepWake`) can return the same line the tick logs.
func Wake(ctx context.Context, cfg Config, logf func(format string, args ...any)) string {
	if cfg.Wake == nil {
		return ""
	}
	wakeCtx, cancel := context.WithTimeout(ctx, wakeTimeout)
	defer cancel()
	line := strings.TrimSpace(cfg.Wake(wakeCtx, cfg.Subject, cfg.Vault))
	if line == "" {
		if logf != nil {
			logf("sweep-gate %s: WAKE returned nothing", cfg.Subject)
		}
		return ""
	}
	// The `WAKE ok (<line>)` shape is kept: the operator greps it, and the wake's own
	// line rides inside the parentheses rather than replacing the wording.
	if logf != nil {
		logf("sweep-gate %s: WAKE ok (%s)", cfg.Subject, line)
	}
	return line
}

// wake is the TickRunner's call site; it delegates to the exported Wake.
func (r *TickRunner) wake(ctx context.Context, cfg Config, logf func(format string, args ...any)) {
	Wake(ctx, cfg, logf)
}

// logfFor prefers the per-subject logger and falls back to the runner's.
func (r *TickRunner) logfFor(cfg Config) func(format string, args ...any) {
	if cfg.Logf != nil {
		return cfg.Logf
	}
	if r.Logf != nil {
		return r.Logf
	}
	return log.Printf
}

// NewTickRunner expands cfg.Subjects into one Config per subject and keeps cfg
// as the base the armed subjects are expanded from on every pass.
//
// The runner shares the process-wide event-log cache with the board readers
// (SharedFeedCache): the tick and the read-only callers folded the same feed into
// two independent caches, 142.43 MB + 76.95 MB of the v0.599.0 inuse heap at
// 17:50. One fold serves both, each caller keeping its own listing TTL.
func NewTickRunner(cfg Config) (Runner, error) {
	configs := make([]Config, 0, len(cfg.Subjects))
	for _, subject := range cfg.Subjects {
		configs = append(configs, childConfig(cfg, subject))
	}
	return &TickRunner{
		Configs:  configs,
		Base:     cfg,
		Tasks:    cfg.Tasks,
		Interval: cfg.Interval,
		Logf:     cfg.Logf,
		events:   sharedFeedCache.cache,
	}, nil
}

// childConfig is the one-subject Config a pass ticks, derived from the daemon's.
func childConfig(cfg Config, subject string) Config {
	child := cfg
	child.Subject = subject
	child.Subjects = nil
	if child.Now == nil {
		child.Now = libtime.NewCurrentDateTime()
	}
	if child.ReadTimeout <= 0 {
		child.ReadTimeout = DefaultReadTimeout
	}
	return child
}

// logWriter forwards complete lines to a log function, prefixing each.
//
// It never writes to the process's stdout: the daemon's stderr is a log line,
// not a Monitor event stream.
type logWriter struct {
	logf   func(format string, args ...any)
	prefix string
	line   strings.Builder
}

// newLogWriter builds a line writer, defaulting to the standard logger.
func newLogWriter(logf func(format string, args ...any), prefix string) *logWriter {
	if logf == nil {
		logf = log.Printf
	}
	return &logWriter{logf: logf, prefix: prefix}
}

// Write logs every complete line and buffers the trailing partial one.
func (w *logWriter) Write(p []byte) (int, error) {
	w.line.Write(p)
	for {
		text := w.line.String()
		index := strings.IndexByte(text, '\n')
		if index < 0 {
			break
		}
		w.logf("%s%s", w.prefix, text[:index])
		w.line.Reset()
		w.line.WriteString(text[index+1:])
	}
	return len(p), nil
}
