// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package sessioncensus

import (
	"context"
	"sort"
	"strings"
	"time"

	"github.com/bborbe/errors"
	libtime "github.com/bborbe/time"

	"github.com/bborbe/claude-supervisor/pkg"
)

// sourceKinds are the index kinds the census reads, in probe order. A goal or
// topic row outranks a task row for the same session id.
var sourceKinds = []string{"topic", "goal", "task"}

// LiveRegistry is the narrow half of pkg.SessionRegistry the census reads. A
// narrow interface so a test can answer one live session without implementing
// five methods it never calls.
type LiveRegistry interface {
	Live(ctx context.Context) ([]pkg.RegistryEntry, error)
}

// IndexReader is the narrow half of pkg.VaultAPIClient the census reads.
//
// It is the PROJECTED list: the census reads six fields of a row and the
// unfiltered task list is 55 MB full against 12.4 MB projected (measured
// 2026-12-14). ListFields falls back to ListAll internally on a vault-api that
// predates the projection, so an older server still reads. The projection it
// asks for is pkg.VaultIndexFields(kind) — the same union field list the
// flagged-rows source reads — so the two consumers share one VaultReadCache
// entry instead of downloading the same rows twice per tick.
type IndexReader interface {
	ListFields(ctx context.Context, kind string, fields []string) ([]pkg.VaultAPIRow, error)
}

// compactIndexReader is the optional compact half of the index client: the same
// unfiltered projected read decoded into pkg.IndexRow instead of the 872-byte
// VaultAPIRow. The production HTTPVaultAPIClient implements it; a test fake
// that does not keeps working through ListFields.
type compactIndexReader interface {
	ListIndexFieldsAt(
		ctx context.Context, kind string, fields []string,
	) ([]pkg.IndexRow, time.Time, error)
}

// Stats are the source-side counts the log line's stats slot prints and the
// census value cannot derive.
type Stats struct {
	// Anchored is how many live sessions resolved to an anchor page.
	Anchored int
	// Subjects is how many goal and topic pages the manager-name rule had to
	// resolve against.
	Subjects int
}

// Snapshot is one read of every source.
type Snapshot struct {
	Sessions []Input
	Subjects map[string]bool
	Stats    Stats
	// Statuses is the registry status split over the live entries, so the
	// entry's registry line needs no second registry read. An entry with no
	// status counts as "unknown".
	Statuses map[string]int
	// Anchors maps a session id to the page the index resolved for it. It is
	// nil on a cancelled index read, exactly like the inputs' nil anchors.
	Anchors map[string]*Anchor
	// Now is the injected clock's instant, read once by Source.Snapshot.
	// CensusOf copies it into Census.Now, so the value carries the clock
	// reading instead of reaching for a clock of its own.
	Now time.Time
	// Notes name the reads that degraded. Non-empty means the run is partial.
	Notes []string
}

// Source reads the registry and the vault index.
type Source struct {
	Registry LiveRegistry
	Index    IndexReader
	// Shared, when set, is the index snapshot the flagged tick's refresh loop
	// published. A fresh snapshot answers the whole index read, so the census
	// stops downloading the same three projected lists every 60 s tick; a stale
	// or absent snapshot falls back to Index.ListFields.
	Shared *pkg.SharedIndexSnapshot
	Now    libtime.CurrentDateTimeGetter
}

// Snapshot assembles the classification inputs.
//
// A failed registry read is an error, never an empty session list. A failed
// index read for one kind degrades that kind only; a cancelled index read still
// yields a snapshot, together with the context error, so a slow vault read
// becomes a marked partial push rather than a missed one.
func (s Source) Snapshot(ctx context.Context) (Snapshot, error) {
	entries, err := s.Registry.Live(ctx)
	if err != nil {
		return Snapshot{}, errors.Wrapf(ctx, err, "read the live session registry")
	}
	snap := Snapshot{
		Now:      s.Now.Now().Time(),
		Subjects: map[string]bool{},
		Statuses: statusSplit(entries),
	}
	rows, cancelled, ctxErr := s.readIndex(ctx, &snap)
	if cancelled {
		snap.Sessions = inputsOf(entries, nil)
		snap.Stats = Stats{Subjects: len(snap.Subjects)}
		sort.Strings(snap.Notes)
		return snap, ctxErr
	}
	anchors := anchorMap(rows)
	snap.Anchors = anchors
	snap.Sessions = inputsOf(entries, anchors)
	snap.Stats = Stats{Anchored: anchoredCount(snap.Sessions), Subjects: len(snap.Subjects)}
	sort.Strings(snap.Notes)
	return snap, nil
}

// statusSplit counts the live entries by their registry status, folding an
// empty status to "unknown" so a missing status is counted rather than dropped.
func statusSplit(entries []pkg.RegistryEntry) map[string]int {
	statuses := make(map[string]int, len(entries))
	for _, entry := range entries {
		status := entry.Status
		if status == "" {
			status = "unknown"
		}
		statuses[status]++
	}
	return statuses
}

// readIndex reads the three index kinds, recording a degraded kind in Notes.
//
// It returns cancelled=true together with the context error when the context
// ends mid-read, so Snapshot can assemble a nil-anchor partial from the entries
// it already holds.
func (s Source) readIndex(
	ctx context.Context,
	snap *Snapshot,
) (map[string][]pkg.IndexRow, bool, error) {
	if shared, ok := s.sharedIndex(); ok {
		rows := make(map[string][]pkg.IndexRow, len(sourceKinds))
		for _, kind := range sourceKinds {
			rows[kind] = shared[kind]
			if kind != "task" {
				recordSubjects(snap.Subjects, shared[kind])
			}
		}
		return rows, false, nil
	}
	rows := make(map[string][]pkg.IndexRow, len(sourceKinds))
	compactReader, hasCompact := s.Index.(compactIndexReader)
	for _, kind := range sourceKinds {
		var (
			compact []pkg.IndexRow
			err     error
		)
		if hasCompact {
			compact, _, err = compactReader.ListIndexFieldsAt(ctx, kind, pkg.VaultIndexFields(kind))
		} else {
			var kindRows []pkg.VaultAPIRow
			kindRows, err = s.Index.ListFields(ctx, kind, pkg.VaultIndexFields(kind))
			if err == nil {
				compact = pkg.IndexRowsFromVaultRows(kindRows)
			}
		}
		if err != nil {
			if ctxErr := ctx.Err(); ctxErr != nil {
				snap.Notes = append(snap.Notes, "index read did not finish: "+err.Error())
				return rows, true, ctxErr
			}
			snap.Notes = append(snap.Notes, kind+" index unavailable: "+err.Error())
			continue
		}
		rows[kind] = compact
		if kind != "task" {
			recordSubjects(snap.Subjects, compact)
		}
	}
	return rows, false, nil
}

// sharedIndex returns the flagged tick's published index rows when the snapshot
// is no older than the shared bound.
func (s Source) sharedIndex() (map[string][]pkg.IndexRow, bool) {
	now := s.Now.Now().Time()
	index, _, _, ok := s.Shared.Load(pkg.DefaultSharedIndexSnapshotMaxAge, now)
	if !ok || len(index) == 0 {
		return nil, false
	}
	return index, true
}

// recordSubjects adds every row's trimmed, lower-cased title to the subject set.
func recordSubjects(subjects map[string]bool, rows []pkg.IndexRow) {
	for _, row := range rows {
		if key := subjectKey(row.Title); key != "" {
			subjects[key] = true
		}
	}
}

// subjectKey normalises a page title to the form ManagerNameResolves compares
// against.
func subjectKey(title string) string {
	return strings.ToLower(strings.TrimSpace(title))
}

// anchorMap resolves each session id to its anchor page. A goal or topic row
// outranks a task row for the same id, and within a kind the first row wins.
func anchorMap(rows map[string][]pkg.IndexRow) map[string]*Anchor {
	anchors := make(map[string]*Anchor, len(rows["task"]))
	for _, row := range rows["task"] {
		if row.SessionID == "" {
			continue
		}
		if _, ok := anchors[row.SessionID]; ok {
			continue
		}
		anchors[row.SessionID] = anchorOf("task", row)
	}
	for _, kind := range []string{"goal", "topic"} {
		seen := make(map[string]bool, len(rows[kind]))
		for _, row := range rows[kind] {
			if row.SessionID == "" || seen[row.SessionID] {
				continue
			}
			seen[row.SessionID] = true
			anchors[row.SessionID] = anchorOf(kind, row)
		}
	}
	return anchors
}

// anchorOf converts one row into the anchor the classifier reads.
func anchorOf(kind string, row pkg.IndexRow) *Anchor {
	return &Anchor{
		PageType:  kind,
		Role:      row.Role,
		Mode:      row.Mode,
		Title:     row.Title,
		Status:    row.Status,
		DeferDate: row.DeferDate,
	}
}

// inputsOf builds one Input per live entry. A nil anchor map means every input
// carries a nil anchor — the cancelled-read shape.
func inputsOf(entries []pkg.RegistryEntry, anchors map[string]*Anchor) []Input {
	inputs := make([]Input, 0, len(entries))
	for _, entry := range entries {
		var anchor *Anchor
		if anchors != nil {
			anchor = anchors[entry.SessionID]
		}
		inputs = append(inputs, Input{
			SessionID:  entry.SessionID,
			Name:       entry.Name,
			Entrypoint: entry.Entrypoint,
			Anchor:     anchor,
		})
	}
	return inputs
}

// anchoredCount counts inputs that resolved to an anchor page.
func anchoredCount(inputs []Input) int {
	count := 0
	for _, input := range inputs {
		if input.Anchor != nil {
			count++
		}
	}
	return count
}

// CensusOf classifies every input and fills the census value. tokens is the
// per-session output-token count; a nil map leaves every count at zero.
//
// Fleet, FleetUntimed, FleetErr and Kills are left zero — the caller fills them.
func CensusOf(snap Snapshot, tokens map[string]int) Census {
	sessions := make([]Session, 0, len(snap.Sessions))
	for _, input := range snap.Sessions {
		input.OutputTokens = tokens[input.SessionID]
		sessions = append(sessions, Classify(input, snap.Subjects))
	}
	census := Census{Sessions: sessions, Now: snap.Now, Partial: len(snap.Notes) > 0}
	if census.Partial {
		census.PartialReason = strings.Join(snap.Notes, "; ")
	}
	return census
}
