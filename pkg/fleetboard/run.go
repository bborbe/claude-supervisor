// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package fleetboard

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"sort"
	"strings"
	"time"

	"github.com/bborbe/claude-supervisor/pkg"
	"github.com/bborbe/claude-supervisor/pkg/exitrecord"
	"github.com/bborbe/claude-supervisor/pkg/fleetsessions"
	"github.com/bborbe/errors"
)

// Sources supplies the board's inputs. Each function is called once per render.
type Sources struct {
	Registry   func() (Registry, bool)
	TaskIndex  func() fleetsessions.Index
	VaultIndex func() *VaultIndex
	Colours    func() map[string]string
	LoopSlugs  func() map[string]bool
	Signals    func() Signals
	Ages       func(Registry) map[string]*float64
	ExitRecord func(managers map[string]string, panes map[string]string, panesRead bool) any
	Fresh      func() map[string]bool
	Heartbeat  func() map[string]bool
	Now        func() time.Time
	// FromTranscript re-derives a session's live closer, or "" when unreadable.
	FromTranscript func(FeedRecord) string
}

// ErrRegistryUnreadable is the refusal when the session registry cannot be read.
// It is distinct from an empty registry: a failed read cannot prove a fleet is empty.
var ErrRegistryUnreadable = errors.New(context.Background(), "fleet-board: session registry unreadable")

// Run dispatches to the requested mode and writes its output.
func Run(ctx context.Context, opts Options, src Sources, stdout, stderr io.Writer) error {
	switch opts.Mode {
	case ModeManagerCount:
		return runManagerCount(src, stdout, stderr)
	case ModeMismatches:
		return runMismatches(src, stdout, stderr)
	default:
		return runBoard(ctx, opts, src, stdout, stderr)
	}
}

func runManagerCount(src Sources, stdout, stderr io.Writer) error {
	registry, ok := src.Registry()
	if !ok {
		fmt.Fprintln(stderr, "fleet-board: session registry unreadable — no manager count")
		return ErrRegistryUnreadable
	}
	// The count does not pay the task walk: grouping is built with no task titles.
	g := BuildGrouping(registry, src.VaultIndex(), src.Colours(), src.LoopSlugs(), map[string][]string{})
	names := namesOf(registry)
	count := 0
	for _, name := range ManagersOf(names, g) {
		if pkg.StripStatusGlyph(name) != RootName {
			count++
		}
	}
	fmt.Fprintln(stdout, count)
	return nil
}

func runMismatches(src Sources, stdout, stderr io.Writer) error {
	registry, ok := src.Registry()
	if !ok {
		fmt.Fprintln(stderr, "fleet-board: session registry unreadable — refusing to render a table")
		return ErrRegistryUnreadable
	}
	found := NameTitleMismatches(registry, src.TaskIndex().Titles)
	for _, m := range found {
		fmt.Fprintf(stdout, "MISMATCH\t%s\t%s\t%s\n", shortID(m.SessionID), cell(m.Name), cell(strings.Join(m.Titles, " | ")))
	}
	fmt.Fprintf(stderr, "mismatches: %d of %d sessions\n", len(found), len(registry))
	return nil
}

func runBoard(ctx context.Context, opts Options, src Sources, stdout, stderr io.Writer) error {
	registry, ok := src.Registry()
	if !ok {
		fmt.Fprintln(stderr, "fleet-board: session registry unreadable — refusing to render a table")
		return ErrRegistryUnreadable
	}
	// The heartbeat store's half of the row set. A headless or cluster worker holds
	// no registry entry at all — a headless one is an in-process SDK query, a cluster
	// one runs as a pod on another machine — so a row set built from the registry
	// alone omits both, and an omitted session is the exact failure this board exists
	// to prevent.
	//
	// ⚠️ Read ONCE and used for both the merge and the coverage assertion. The store
	// is live and its TTL is measured against `now`, so a second read seconds later
	// can drop a stamp the first one kept — and a row built from read #1 then has no
	// entry in read #2, which the coverage control reports as `rows from neither the
	// registry nor the heartbeat store` and the board exits 1. Measured 2026-12-12: a
	// healthy fleet failed twice in a row, with a different id each time, while the
	// Python (which reads `read_live()` once into `beat_ids`) rendered normally.
	heartbeats := src.Heartbeat()
	merged := mergeHeartbeats(registry, heartbeats)

	index := src.TaskIndex()
	grouping := BuildGrouping(merged, src.VaultIndex(), src.Colours(), src.LoopSlugs(), index.Titles)
	signals := src.Signals()

	rows, details := BuildRows(ctx, BuildRowsInput{
		Registry:             merged,
		GateIDs:              signals.GateIDs,
		StuckIDs:             signals.StuckIDs,
		TaskTitles:           index.Titles,
		Ages:                 src.Ages(merged),
		Grouping:             grouping,
		GateAttribution:      signals.Attribution,
		TaskMeta:             taskMeta(index),
		PanelIDs:             signals.PanelIDs,
		DeclaredWait:         signals.WaitIDs,
		CloserFromTranscript: closerFunc(src.FromTranscript),
		Now:                  src.Now(),
	})
	tree, order, sids := BuildTree(rows, grouping)

	// The exit-record check: which managers would leave no end line. It is a side
	// check and never takes the board down — a failure degrades to all-unknown.
	managers := ManagersOf(namesOf(merged), grouping)
	// The exit-record join matches a manager's name to a pane by TITLE, so the map
	// must carry the titles — a map of ids with "" titles resolves nothing and
	// misclassifies every manager as unknown (chunked review, 2026-12-15).
	paneMap := signals.PaneTitles
	if paneMap == nil {
		paneMap = make(map[string]string, len(signals.Panes))
		for p := range signals.Panes {
			paneMap[p] = ""
		}
	}
	exitRecord := src.ExitRecord(managers, paneMap, signals.Panes != nil)
	// R3: a failed pane read cannot prove a pane is gone, so every row is kept on the
	// registry's verdict alone — but the board must say so, or a board whose pane
	// filter never ran looks identical to one that ran.
	if signals.Panes == nil {
		fmt.Fprintln(stderr, "fleet-board: ⚠️ `wezterm cli list` unreadable — pane data withheld. Every row is kept on the session registry's verdict alone: a pane that cannot be checked is UNKNOWN, not gone. The table below is not evidence that the fleet is quiet.")
	}
	// The exit-record lines are printed UNCONDITIONALLY, beside the table, exactly as
	// the Python does. They were once nested inside the panes-unreadable branch, which
	// made them a diagnostic for a different failure and hid them on every healthy
	// render — the unrecorded/unknown action lines and the keeper line all went missing.
	// Measured 2026-12-13 by the chunked review (chunk 10).
	printExitRecord(stderr, exitRecord)

	doc := BuildDoc(BuildDocInput{
		Registry:   registry,
		Rows:       rows,
		Tree:       tree,
		Order:      order,
		URLs:       sids,
		Details:    details,
		Fresh:      src.Fresh(),
		Heartbeat:  heartbeats,
		ExitRecord: exitRecord,
	})

	enc := json.NewEncoder(stdout)
	if opts.Mode == ModeJSON {
		if err := enc.Encode(doc); err != nil {
			fmt.Fprintf(stderr, "fleet-board: %v\n", err)
			return err
		}
	} else {
		if err := enc.Encode(map[string]any{
			"header": doc.Header, "rows": doc.Rows, "widths": doc.Widths,
		}); err != nil {
			fmt.Fprintf(stderr, "fleet-board: %v\n", err)
			return err
		}
	}
	if !doc.CoverageOK {
		for _, e := range doc.CoverageErrors {
			fmt.Fprintf(stderr, "fleet-board: COVERAGE FAILURE: %s\n", e)
		}
		return errors.New(ctx, "fleet-board: coverage failure")
	}
	return nil
}

// mergeHeartbeats adds a heartbeat-only session as a `busy` row. A live stamp is the
// store saying the worker is still being worked, which is what the registry's `busy`
// means, so those rows classify as running.
func mergeHeartbeats(registry Registry, beats map[string]bool) Registry {
	if len(beats) == 0 {
		return registry
	}
	merged := make(Registry, len(registry)+len(beats))
	for sid, rec := range registry {
		merged[sid] = rec
	}
	for sid := range beats {
		if _, exists := merged[sid]; !exists {
			merged[sid] = RegistryEntry{Status: "busy"}
		}
	}
	return merged
}

// closerFunc adapts the record-level transcript reader to the sid-level one
// BuildRows wants, using the record's own session id.
func closerFunc(fromTranscript func(FeedRecord) string) func(sid string) string {
	if fromTranscript == nil {
		return nil
	}
	return func(sid string) string { return fromTranscript(FeedRecord{SessionID: sid}) }
}

func taskMeta(index fleetsessions.Index) map[string]*TaskMeta {
	out := make(map[string]*TaskMeta, len(index.Meta))
	for sid, m := range index.Meta {
		out[sid] = &TaskMeta{
			Status:    m.Status,
			Phase:     m.Phase,
			OpenBoxes: m.OpenBoxes,
			DeferDate: m.DeferDate,
		}
	}
	return out
}

// cell folds tabs and newlines to spaces — the only TAB-separated output path, so a
// name carrying a tab would corrupt the row.
func cell(text string) string {
	return strings.Join(strings.Fields(text), " ")
}

// Mismatch is a session whose registry name no longer names the task its id resolves to.
type Mismatch struct {
	SessionID string
	Name      string
	Titles    []string
}

// NameTitleMismatches returns the sessions whose registry name no longer names the
// task their id resolves to. The second side is the point: a session whose name
// matches no title is not evidence it owns nothing — its id may still resolve to a
// task file, and that case is a mismatch, not an absence.
func NameTitleMismatches(registry Registry, taskTitles map[string][]string) []Mismatch {
	out := []Mismatch{}
	for sid, rec := range registry {
		name := strings.TrimSpace(rec.Name)
		titles := taskTitles[sid]
		if name == "" || len(titles) == 0 {
			continue
		}
		normalized := make(map[string]string, len(titles))
		for _, t := range titles {
			normalized[NormSessionName(t)] = t
		}
		if MatchesOneTitle(NormSessionName(name), normalized) {
			continue
		}
		out = append(out, Mismatch{SessionID: sid, Name: name, Titles: sortedUnique(titles)})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].SessionID < out[j].SessionID })
	return out
}

func sortedUnique(titles []string) []string {
	set := map[string]bool{}
	for _, t := range titles {
		set[t] = true
	}
	out := make([]string, 0, len(set))
	for t := range set {
		out = append(out, t)
	}
	sort.Strings(out)
	return out
}

// namesOf is `session id -> registry name`.
func namesOf(registry Registry) map[string]string {
	out := make(map[string]string, len(registry))
	for sid, rec := range registry {
		out[sid] = rec.Name
	}
	return out
}

// printExitRecord writes the exit-record warnings beside the table: a manager whose
// death would leave no end line, and the unknown line when panes could not be read.
func printExitRecord(stderr io.Writer, record any) {
	cov, ok := record.(exitrecord.Coverage)
	if !ok {
		return
	}
	for _, row := range cov.Unrecorded {
		fmt.Fprintln(stderr, row.Line)
	}
	if line, found := exitrecord.UnknownLine(cov); found {
		fmt.Fprintln(stderr, line)
	}
	// The keeper that re-arms dead writers has no other reader: if it dies, the cards
	// stop and every pane above stays unrecorded. This board is what renders it, which
	// is the whole reason the heartbeat is a file and not a probe. It was never emitted
	// before 2026-12-13 — the port dropped the Python's `keeper_line(keeper_health())`.
	state, age := exitrecord.KeeperHealth(exitrecord.Config{}, time.Now(), "")
	if line, found := exitrecord.KeeperLine(state, age); found {
		fmt.Fprintln(stderr, line)
	}
}
