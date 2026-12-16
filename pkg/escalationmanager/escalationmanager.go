// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

// Package escalationmanager resolves which manager owns a task, for a blocked
// ESCALATION row.
//
// Ported from `scripts/escalation-manager.py`. The rule it answers is
// `docs/fleet-surface.md` § *Which manager owns a subject*: a worker is parented to
// a manager whose subject is one of its declared subjects (`managed_by`, then each
// goal), then to the goal's declaring topic manager, then to the task's own topic.
//
// ⚠️ **It reuses fleetboard's grouping; it does not re-derive the tiers.** Tier 3 —
// "the goal itself before the topic whose `## Goals` lists it" — is
// `fleetboard.ManagerOnChain`'s job, and a second implementation here is the drift
// `agents/fleet-drive.md` forbids elsewhere.
//
// ⚠️ **A failed read exits non-zero. It never renders `fleet`.** That fallback is
// tier 4's answer for a subject with no live ancestor, and it is the WRONG answer
// for a board that could not be read: `fleet` on an unreadable board silently
// claims the Fleet Manager owns a row it may not own. `cannot-tell` and `nobody`
// must never render the same.
package escalationmanager

import (
	"context"
	"fmt"
	"strings"

	"github.com/bborbe/errors"

	"github.com/bborbe/claude-supervisor/pkg/fleetboard"
	"github.com/bborbe/claude-supervisor/pkg/fleetsessions"
)

// FleetManager is tier 4's answer for a subject with no live ancestor.
const FleetManager = "fleet"

// SourceChain is the source when a live manager resolved through the tiers.
const SourceChain = "chain"

// SourceFleet is the source when no live ancestor resolved and tier 4's fallback
// answered.
const SourceFleet = "fleet"

// buildGrouping and managerOnChain are the two fleetboard calls this package makes,
// behind seams so a test can count the build and fake the chain — the Python's
// `FakeBoard` did the same.
var (
	buildGrouping  = fleetboard.BuildGrouping
	managerOnChain = fleetboard.ManagerOnChain
)

// Result is one task title's resolution: the manager's session name and how it
// resolved.
type Result struct {
	// Manager is the manager session's registry name, or `fleet`.
	Manager string
	// Source is `chain` when a live manager resolved through the tiers, or `fleet`
	// for tier 4's fallback.
	Source string
}

// Inputs are the five reads the resolution needs. Each is a function so a test can
// supply a fixture instead of the live machine; DefaultInputs wires the live ones.
type Inputs struct {
	// Registry is the session registry records, false when unreadable.
	Registry func() (fleetboard.Registry, bool)
	// VaultIndex is the topic/goal/task index.
	VaultIndex func() *fleetboard.VaultIndex
	// Colours is the session colour census.
	Colours func() map[string]string
	// LoopSlugs is the subject slugs whose manager loop left a record.
	LoopSlugs func() map[string]bool
	// TaskIndex is the session id → task titles index.
	TaskIndex func() fleetsessions.Index
}

// DefaultInputs wires the resolution to the live machine through the same
// `fleetboard.DefaultSources` closures the board itself reads.
func DefaultInputs(ctx context.Context) Inputs {
	src := fleetboard.DefaultSources(ctx, 0)
	return Inputs{
		Registry:   src.Registry,
		VaultIndex: src.VaultIndex,
		Colours:    src.Colours,
		LoopSlugs:  src.LoopSlugs,
		TaskIndex:  src.TaskIndex,
	}
}

// ResolveMany returns `{title: Result}` for every title, building the grouping
// ONCE.
//
// ⚠️ **This exists because the grouping costs minutes, not milliseconds.** Measured
// 2026-11-12: one resolution took 387 s (`vault_index` 64 s, `colour_census` 37 s,
// `build_task_index` 87 s, under load). A caller resolving per row pays that per
// row, which is the defect `round-detectors.py` batches away. One build, N lookups
// — `ManagerOnChain` itself measured 0.0 s.
//
// A repeated title is looked up once. An unreadable registry returns an error
// rather than rendering `fleet`.
func ResolveMany(ctx context.Context, inputs Inputs, taskTitles []string) (map[string]Result, error) {
	registry, ok := inputs.Registry()
	if !ok {
		return nil, errors.New(ctx, "session registry unreadable")
	}
	index := inputs.VaultIndex()
	taskIndex := inputs.TaskIndex()
	grouping := buildGrouping(
		registry, index, inputs.Colours(), inputs.LoopSlugs(), taskIndex.Titles)

	out := make(map[string]Result, len(taskTitles))
	for _, title := range uniqueTitles(taskTitles) {
		managedBy, _ := index.ManagedByOf(title)
		manager := managerOnChain(
			index.GoalsOf(title), index, grouping.Roles, grouping.Subjects, managedBy, title)
		if manager == "" {
			out[title] = Result{Manager: FleetManager, Source: SourceFleet}
			continue
		}
		name := strings.TrimSpace(registry[manager].Name)
		if name == "" {
			return nil, errors.New(ctx, fmt.Sprintf(
				"manager session %s carries no registry name", manager))
		}
		out[title] = Result{Manager: name, Source: SourceChain}
	}
	return out, nil
}

// Resolve resolves one title — the same resolution, one title.
func Resolve(ctx context.Context, inputs Inputs, taskTitle string) (Result, error) {
	results, err := ResolveMany(ctx, inputs, []string{taskTitle})
	if err != nil {
		return Result{}, err
	}
	return results[taskTitle], nil
}

// uniqueTitles drops repeated titles, preserving first-seen order — the Python's
// `dict.fromkeys(task_titles)`.
func uniqueTitles(titles []string) []string {
	seen := make(map[string]bool, len(titles))
	out := make([]string, 0, len(titles))
	for _, title := range titles {
		if seen[title] {
			continue
		}
		seen[title] = true
		out = append(out, title)
	}
	return out
}
