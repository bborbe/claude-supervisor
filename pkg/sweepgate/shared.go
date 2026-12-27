// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package sweepgate

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/bborbe/errors"
)

// SharedReads memoises the reads of Prepare that do not depend on the subject,
// so a caller preparing many subjects in one pass pays for each of them once.
//
// Prepare makes, per subject: two full reads of the vault's `25 Tasks/` (the
// tracked set and the vault-wide blocker statuses), one of the session registry,
// one of the attention feed and one of the hold store. That is the right shape
// for the tick, which prepares one subject at a time. A pass that classifies N
// subjects at ONE instant would repeat every one of those N times over the same
// bytes — on a vault holding ~14,000 task pages, 2N directory scans where one
// answers them all.
//
// One SharedReads is one pass's snapshot: build it, prepare the pass's subjects
// through PrepareShared, drop it. The first read of each kind is the answer for
// the rest of the pass, including its Config's directories and clock, so every
// subject of a pass must share those. It is not safe for concurrent use.
type SharedReads struct {
	vaults map[string]*vaultTasks

	// tasks is the vault-index read this pass lists and resolves through. It is
	// required: a pass with no source cannot answer "which tasks exist", and the
	// fail-closed answer is an error, never an empty set (see ErrNoTaskSource).
	tasks TaskSource

	registry     map[string]RegistryRecord
	registryRead bool
	feed         map[string]FeedRecord
	records      []FeedRecord
	events       []FeedRecord
	feedRead     bool
	holds        map[string]Hold
	holdsRead    bool
	transcripts  transcriptIndex
	inFlight     *inFlightCache

	taskScans int
}

// inFlightCache returns the pass's cache of the in-flight filesystem facts,
// building it on first use.
func (s *SharedReads) inFlightCache() *inFlightCache {
	if s.inFlight == nil {
		s.inFlight = newInFlightCache()
	}
	return s.inFlight
}

// transcriptIndex is one listing of the transcript directory's project folders:
// a session id to the nested transcripts `<dir>/*/<session>.jsonl` names.
//
// The in-flight probe globs that pattern once per tracked row, and a glob lists
// every project folder each time. Measured 2026-11-29 on a pass over 16 subjects
// tracking ~2,400 rows across 128 project folders: 19.0 s of a 25.9 s profiled
// pass was that glob, and the same pass took 3.5 s from the index. The index is
// the same candidates from one listing.
type transcriptIndex map[string][]string

// transcriptIndex returns the pass's listing of dir, building it on first use.
// It is never nil, so a caller can tell "indexed, and nothing matched" from "not
// indexed".
func (s *SharedReads) transcriptIndex(dir string) transcriptIndex {
	if s.transcripts != nil {
		return s.transcripts
	}
	s.transcripts = buildTranscriptIndex(dir)
	return s.transcripts
}

// buildTranscriptIndex is one listing of dir's project folders. Both the tick's
// SharedReads and the one-shot modes use it, so a one-shot render pays the same
// single listing the tick does instead of globbing once per tracked row.
func buildTranscriptIndex(dir string) transcriptIndex {
	index := transcriptIndex{}
	// An unreadable directory is an empty index, as it is an empty glob.
	entries, _ := os.ReadDir(dir)
	for _, entry := range entries {
		project := filepath.Join(dir, entry.Name())
		// A plain file is not a project folder: listing it fails and it is skipped,
		// exactly as the glob skips it.
		names, err := os.ReadDir(project)
		if err != nil {
			continue
		}
		for _, name := range names {
			if session, ok := strings.CutSuffix(name.Name(), ".jsonl"); ok {
				index[session] = append(index[session], filepath.Join(project, name.Name()))
			}
		}
	}
	return index
}

// NewSharedReads returns an empty snapshot for one pass, reading tasks through
// the given source.
//
// The source is a parameter, not a field set later: a pass that starts without
// one would scan nothing and render an empty frame, and that defect is cheaper
// to make impossible than to diagnose.
func NewSharedReads(tasks TaskSource) *SharedReads {
	return &SharedReads{vaults: map[string]*vaultTasks{}, tasks: tasks}
}

// TaskScans is how many times this snapshot listed and read a `25 Tasks/`
// directory: one per distinct vault, however many subjects were prepared.
func (s *SharedReads) TaskScans() int {
	return s.taskScans
}

// CheckTasks reports why a vault's `25 Tasks/` could not be listed, nil when it
// could. It scans the vault on first use and answers from that scan afterwards.
//
// ResolveTracked answers an unreadable directory with an empty set and no error,
// and the shared path keeps that. A caller for whom "no tasks" and "could not
// read the tasks" must differ asks here first.
func (s *SharedReads) CheckTasks(ctx context.Context, vault string) error {
	scan, err := s.vaultTasks(ctx, vault)
	if err != nil {
		return errors.Wrapf(ctx, err, "scan tasks of %s", vault)
	}
	return scan.listErr
}

// taskPage is one task row of a vault: its shallow index row, and the id its
// body and omitted frontmatter can be read by when a subject actually tracks it.
type taskPage struct {
	task Task
	id   string
}

// vaultTasks is one read of a vault's `25 Tasks/`.
type vaultTasks struct {
	// pages is every page's frontmatter-only read, sorted by name.
	//
	// ⚠️ The body is deliberately not kept. A scan that parses every page in
	// full retains the whole vault — measured 2026-12-11 at 1,885 pages: 225 MB
	// live, which the collector then had to mark on every cycle and which put
	// gcBgMarkWorker at 75 % of the daemon's CPU. Admission and the status map
	// both need only the frontmatter (see ReadTaskShallow), so the snapshot
	// keeps that and tracked reads a body only for the handful of pages one
	// subject admits.
	pages []taskPage
	// byName and byGoal index pages by the task's own name and by each goal it
	// declares, so a subject's tracked set is the union of its members' buckets
	// instead of a scan of every page in the vault per subject.
	byName map[string][]taskPage
	byGoal map[string][]taskPage
	// statuses is every parsed page's status by name — what BlockerStatuses
	// answers, except that a page with no frontmatter is absent rather than "".
	// ApplyBlockedUpstream reads both as "not completed".
	statuses map[string]string
	// listErr is set when the directory could not be listed.
	listErr error
}

// vaultTasks returns the vault's scan, performing it on first use.
//
// Only a completed scan is memoised: a cancelled one returns an error and the
// next caller scans again.
func (s *SharedReads) vaultTasks(ctx context.Context, vault string) (*vaultTasks, error) {
	if scan, ok := s.vaults[vault]; ok {
		return scan, nil
	}
	s.taskScans++
	scan, err := s.scanVaultTasks(ctx, vault)
	if err != nil {
		return nil, errors.Wrapf(ctx, err, "scan vault %s", vault)
	}
	s.vaults[vault] = scan
	return scan, nil
}

// scanVaultTasks lists the vault's task rows once, through the index.
//
// It replaces the directory listing and the per-page frontmatter parse: the
// index already holds every page's frontmatter, so the scan is one HTTP read
// instead of N file reads. Measured 2026-12-11: the file scan cost 8.87 s user
// + 5.96 s sys over a 15,397-page snapshot, per subject, and the daemon ticks
// nine subjects per family every 15 minutes.
//
// ⚠️ A source error is returned, NOT recorded in listErr. listErr means "the
// directory could not be listed" and callers tolerate it as an empty set; an
// unreachable index must skip the tick instead, or the frame renders over zero
// tasks and reads as a quiet vault (SC4).
func (s *SharedReads) scanVaultTasks(ctx context.Context, vault string) (*vaultTasks, error) {
	scan := &vaultTasks{pages: []taskPage{}, statuses: map[string]string{}}
	if s.tasks == nil {
		return nil, errors.Wrapf(ctx, ErrNoTaskSource, "scan tasks of %s", vault)
	}
	tasks, err := s.tasks.ListTasks(ctx, vault)
	if err != nil {
		return nil, errors.Wrapf(ctx, err, "list tasks of %s", vault)
	}
	for _, task := range tasks {
		if err := ctx.Err(); err != nil {
			return nil, errors.Wrapf(ctx, err, "scan of %s abandoned", vault)
		}
		scan.pages = append(scan.pages, taskPage{task: task, id: task.ID})
		scan.statuses[task.Name] = task.Status
	}
	sort.Slice(scan.pages, func(i, j int) bool { return scan.pages[i].task.Name < scan.pages[j].task.Name })
	scan.byName = make(map[string][]taskPage, len(scan.pages))
	scan.byGoal = make(map[string][]taskPage)
	for _, page := range scan.pages {
		scan.byName[page.task.Name] = append(scan.byName[page.task.Name], page)
		for _, goal := range page.task.Goals {
			scan.byGoal[goal] = append(scan.byGoal[goal], page)
		}
	}
	return scan, nil
}

// tracked returns the members' tracked set, by ResolveTracked's admission rule.
//
// Admission reads Name and Goals, both on the shallow row, so the scan decides
// it; only an admitted row is then read in full. That is the same
// shallow-then-full split NewVaultSnapshotter makes per subject, kept here so
// the shared path never pays for a body no subject asked for.
//
// The rows are copies, slices included: the enrichment passes write onto the
// tasks they are handed, and a caller may too, so each subject gets rows that
// share nothing with the scan or with another subject's.
func (s *SharedReads) tracked(
	ctx context.Context,
	vault string,
	scan *vaultTasks,
	members []string,
) ([]Task, error) {
	// Union the members' buckets (a task by its own name, or by any goal it
	// declares) instead of scanning every page in the vault per subject, then
	// restore the Name order the scan's pages carried so the rendered table and
	// the digest are byte-identical to the full-scan form.
	seen := make(map[string]bool)
	picked := make([]taskPage, 0)
	for _, member := range members {
		for _, bucket := range [][]taskPage{scan.byName[member], scan.byGoal[member]} {
			for _, page := range bucket {
				if seen[page.task.Name] {
					continue
				}
				seen[page.task.Name] = true
				picked = append(picked, page)
			}
		}
	}
	sort.Slice(picked, func(i, j int) bool { return picked[i].task.Name < picked[j].task.Name })
	tracked := make([]Task, 0, len(picked))
	for _, page := range picked {
		// ⚠️ A row that already carries the body-derived fields needs no fetch —
		// the same rule ResolveTracked applies, and the one that turns a per-row
		// request into one request per vault.
		if page.task.BodyDerived {
			task := page.task
			task.SessionIDs = slices.Clone(task.SessionIDs)
			task.Goals = slices.Clone(task.Goals)
			task.BlockedBy = slices.Clone(task.BlockedBy)
			task.BlockedByUnmet = slices.Clone(task.BlockedByUnmet)
			tracked = append(tracked, task)
			continue
		}
		// The source enriches the shallow row: the page endpoint serves neither the
		// filename nor the mtime, so those come from the row already in hand.
		task, found, err := s.tasks.TaskByID(ctx, vault, page.task)
		if err != nil {
			return nil, errors.Wrapf(ctx, err, "read tracked task %s", page.task.Name)
		}
		if !found {
			continue
		}
		task.SessionIDs = slices.Clone(task.SessionIDs)
		task.Goals = slices.Clone(task.Goals)
		task.BlockedBy = slices.Clone(task.BlockedBy)
		task.BlockedByUnmet = slices.Clone(task.BlockedByUnmet)
		tracked = append(tracked, task)
	}
	return tracked, nil
}

// sharedSnapshotter resolves a subject against one vault's shared scan. It is
// NewVaultSnapshotter with the tracked set answered from memory.
type sharedSnapshotter struct {
	shared *SharedReads
	vault  string
	// subjects answers the subject existence and page reads this snapshotter
	// needs; the shared scan covers TASKS only.
	subjects SubjectSource
}

// Snapshot resolves one subject, scanning the vault only if no subject of this
// pass has yet.
func (s *sharedSnapshotter) Snapshot(ctx context.Context, subject string) (Snapshot, error) {
	branch, members, err := ResolveSubject(ctx, s.subjects, s.vault, subject)
	if err != nil {
		return Snapshot{}, errors.Wrapf(ctx, err, "resolve subject page")
	}
	scan, err := s.shared.vaultTasks(ctx, s.vault)
	if err != nil {
		return Snapshot{}, errors.Wrapf(ctx, err, "scan tasks of %s", s.vault)
	}
	trackedTasks, err := s.shared.tracked(ctx, s.vault, scan, members)
	if err != nil {
		return Snapshot{}, errors.Wrapf(ctx, err, "read tracked tasks of %s", s.vault)
	}
	return Snapshot{Branch: branch, Members: members, Tasks: trackedTasks}, nil
}

// readRegistry is ReadRegistry, once per pass when shared.
func (s *SharedReads) readRegistry(
	ctx context.Context,
	cfg Config,
) (map[string]RegistryRecord, error) {
	if s == nil {
		return ReadRegistry(ctx, cfg.RegistryDir)
	}
	if !s.registryRead {
		registry, err := ReadRegistry(ctx, cfg.RegistryDir)
		if err != nil {
			return nil, errors.Wrapf(ctx, err, "read registry %s", cfg.RegistryDir)
		}
		s.registry, s.registryRead = registry, true
	}
	return s.registry, nil
}

// readFeedRecords is ReadFeedRecords, once per pass when shared. It returns the
// collapsed feed and the full record list the pane set is derived from.
func (s *SharedReads) readFeedRecords(
	ctx context.Context,
	cfg Config,
	now time.Time,
) (map[string]FeedRecord, []FeedRecord, error) {
	feed, records, _, err := s.readFeedRecordsWithEvents(ctx, cfg, now)
	return feed, records, err
}

// readFeedRecordsWithEvents is readFeedRecords plus the event-log fold it
// already read — the caller's newest-Stop map reads that fold instead of
// folding the directory a second time (which defeated SharedFeedCache and
// doubled the fold in one-shot callers).
func (s *SharedReads) readFeedRecordsWithEvents(
	ctx context.Context,
	cfg Config,
	now time.Time,
) (map[string]FeedRecord, []FeedRecord, []FeedRecord, error) {
	if s == nil {
		return readFeedRecordsWithEvents(ctx, cfg, now)
	}
	if !s.feedRead {
		var (
			feed    map[string]FeedRecord
			records []FeedRecord
			events  []FeedRecord
			err     error
		)
		if cfg.events == nil {
			// A shared read with no tick snapshot (the manager census, a
			// one-shot caller) folds through the process-wide incremental feed
			// cache instead of re-reading every event log from byte zero on each
			// call. The tick keeps its own pass snapshot.
			feed, records, events, err = SharedFeedCache().readFeedRecordsWithEvents(ctx, cfg, now)
		} else {
			events = cfg.events.records
			feed, records, err = ReadFeedRecords(ctx, cfg, now)
		}
		if err != nil {
			return nil, nil, nil, errors.Wrapf(ctx, err, "read feed %s", cfg.FeedDir)
		}
		s.feed, s.records, s.feedRead = feed, records, true
		s.events = events
	}
	return s.feed, s.records, s.events, nil
}

// readHolds is ReadHolds, once per pass when shared.
func (s *SharedReads) readHolds(ctx context.Context, cfg Config) (map[string]Hold, error) {
	path := effectiveHoldsPath(cfg.HoldsPath)
	if s == nil {
		return ReadHolds(ctx, path)
	}
	if !s.holdsRead {
		holds, err := ReadHolds(ctx, path)
		if err != nil {
			return nil, errors.Wrapf(ctx, err, "read holds %s", path)
		}
		s.holds, s.holdsRead = holds, true
	}
	return s.holds, nil
}

// blockerStatuses is the vault-wide blocker read: the bounded BlockerStatuses
// scan when unshared, the pass's one scan of the vault when shared.
func (s *SharedReads) blockerStatuses(ctx context.Context, cfg Config) (map[string]string, error) {
	if s == nil {
		return blockerStatusesBounded(ctx, cfg)
	}
	scan, err := s.vaultTasks(ctx, cfg.Vault)
	if err != nil {
		return nil, errors.Wrapf(ctx, err, "scan tasks of %s", cfg.Vault)
	}
	return scan.statuses, nil
}
