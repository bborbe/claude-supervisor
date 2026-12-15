// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package fleetboard

import (
	"sort"
	"strings"

	"github.com/bborbe/claude-supervisor/pkg/sessionidentity"
)

// Doc is the JSON document the board emits.
type Doc struct {
	Header         []string          `json:"header"`
	Rows           [][]string        `json:"rows"`
	Widths         []int             `json:"widths"`
	URLs           []*string         `json:"urls"`
	Counts         map[Bucket]int    `json:"counts"`
	UnblocksCounts map[Unblocks]int  `json:"unblocks_counts"`
	Saturation     Saturation        `json:"saturation"`
	RegistryCount  int               `json:"registry_count"`
	RowCount       int               `json:"row_count"`
	TreeRows       int               `json:"tree_rows"`
	Residual       []string          `json:"residual"`
	Details        map[string]string `json:"details"`
	Sessions       []Session         `json:"sessions"`
	CoverageOK     bool              `json:"coverage_ok"`
	CoverageErrors []string          `json:"coverage_errors"`
	Order          []string          `json:"order"`
	ExitRecord     any               `json:"exit_record"`
}

// RegistryRecords reads the session registry through the plugin's single reader —
// `session-identity`, never a second glob over the directory.
//
// ok=false is distinct from an empty registry: an unreadable registry cannot prove
// a fleet is empty, and reporting an empty map would render a clean table for a
// probe that simply failed. Every entry is returned, not only the alive ones — the
// row set is "one row per registry entry", and filtering on the pid check here would
// silently shrink it and turn the coverage assertion into a tautology.
func RegistryRecords(reg *sessionidentity.Registry) (Registry, bool) {
	entries, ok := reg.Read()
	if !ok {
		return nil, false
	}
	out := make(Registry, len(entries))
	for sid, e := range entries {
		out[sid] = RegistryEntry{
			Status: strings.TrimSpace(e.Status),
			Name:   e.Name,
			Cwd:    e.CWD,
		}
	}
	return out, true
}

// BuildDocInput is the assembled state the document is rendered from.
type BuildDocInput struct {
	Registry   Registry
	Rows       []Row
	Tree       [][]string
	Order      []string
	URLs       []*string
	Details    map[string]string
	Fresh      map[string]bool
	Heartbeat  map[string]bool
	ExitRecord any
}

// BuildDoc assembles the document and runs both coverage controls. Pure.
func BuildDoc(in BuildDocInput) Doc {
	registryIDs := make(map[string]bool, len(in.Registry))
	statuses := make([]string, 0, len(in.Registry))
	for sid, rec := range in.Registry {
		registryIDs[sid] = true
		statuses = append(statuses, rec.Status)
	}
	rowIDs := make([]string, len(in.Rows))
	for i, r := range in.Rows {
		rowIDs[i] = r.SessionID
	}

	// Every value in the fixed set is always present — a class with no rows reads
	// 0, never an absent key, so a consumer cannot mistake "none this round" for
	// "this build does not know that class".
	counts := make(map[Bucket]int, len(BucketOrder))
	for _, b := range BucketOrder {
		counts[b] = 0
	}
	for _, r := range in.Rows {
		counts[r.Bucket]++
	}
	unblocksCounts := make(map[Unblocks]int, len(UnblocksValues))
	for _, u := range UnblocksValues {
		unblocksCounts[u] = 0
	}
	for _, r := range in.Rows {
		unblocksCounts[Unblocks(r.Unblocks)]++
	}

	// A clean board emits `[]`, never `null`: the Python's `errors` is a list and the
	// frozen expected-json.json carries `[]`, so a nil slice here is a visible parity
	// break to any JSON consumer (chunked review, 2026-12-14, chunk 4).
	errors := append([]string{}, CoverageErrors(rowIDs, registryIDs, in.Fresh, in.Heartbeat)...)
	errors = append(errors, TreeErrors(in.Order, rowIDs)...)

	// An empty fleet is `[]`, never `null` — the Python serializes empty lists and
	// dicts as `[]` / `{}`, so a nil slice or map here is a parity break a JSON
	// consumer can see (chunked review, 2026-12-15, chunk 5).
	rows := in.Tree
	if rows == nil {
		rows = [][]string{}
	}
	urls := in.URLs
	if urls == nil {
		urls = []*string{}
	}
	order := in.Order
	if order == nil {
		order = []string{}
	}
	details := in.Details
	if details == nil {
		details = map[string]string{}
	}

	return Doc{
		Header:         Header,
		Rows:           rows,
		Widths:         Widths,
		URLs:           urls,
		Counts:         counts,
		UnblocksCounts: unblocksCounts,
		Saturation:     FleetSaturation(statuses),
		RegistryCount:  len(in.Registry),
		RowCount:       len(in.Rows),
		TreeRows:       len(in.Tree),
		Residual:       sortedKeys(difference(in.Fresh, registryIDs)),
		Details:        details,
		Sessions:       BuildSessions(in.Rows),
		CoverageOK:     len(errors) == 0,
		CoverageErrors: errors,
		Order:          order,
		ExitRecord:     in.ExitRecord,
	}
}

func sortedKeys(m map[string]bool) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}
