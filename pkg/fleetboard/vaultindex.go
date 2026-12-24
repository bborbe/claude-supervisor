// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package fleetboard

import (
	"sort"
	"strings"
	"sync"
)

// VaultIndex is topic and goal titles, and the links between them — read once per
// run. Titles are matched case-insensitively, so a lowered lookup is what every
// method uses; a vault page's title is its filename stem.
type VaultIndex struct {
	topics        map[string]string
	goals         map[string]string
	taskTitles    map[string]string
	taskPaths     map[string]string
	taskGoals     map[string][]string
	goalTopics    map[string][]string
	taskManagedBy map[string]string
	taskTopics    map[string][]string
	normOnce      sync.Once
	normTitles    map[string]string
	loaded        map[string]bool
	// loadTask reads one task's `goals` / `managed_by` on first ask. nil means the
	// index was built eagerly and needs no lazy read.
	loadTask func(key string) (goals []string, managedBy string)
}

// VaultIndexInput is the data a VaultIndex is built from.
type VaultIndexInput struct {
	Topics     []string
	Goals      []string
	TaskTitles []string
	// TaskPaths maps a lowered task title to its path relative to the vault root
	// (the vault-api row's `path`), so a caller can tell which task directory the
	// page sits in.
	TaskPaths map[string]string
	TaskGoals map[string][]string
	// GoalTopics is keyed by lowered goal title.
	GoalTopics map[string][]string
	// TaskManagedBy and TaskTopics are keyed by lowered task title.
	TaskManagedBy map[string]string
	TaskTopics    map[string][]string
	// LoadTask, when set, is called once per lowered task title that is asked
	// about, so a caller with ~69k task files does not read them all up front.
	LoadTask func(key string) (goals []string, managedBy string)
}

// NewVaultIndex builds the index from already-read data. All maps may be nil.
func NewVaultIndex(in VaultIndexInput) *VaultIndex {
	return &VaultIndex{
		topics:        lowerMap(in.Topics),
		goals:         lowerMap(in.Goals),
		taskTitles:    lowerMap(in.TaskTitles),
		taskPaths:     in.TaskPaths,
		taskGoals:     in.TaskGoals,
		goalTopics:    in.GoalTopics,
		taskManagedBy: in.TaskManagedBy,
		taskTopics:    in.TaskTopics,
		loaded:        map[string]bool{},
		loadTask:      in.LoadTask,
	}
}

// table returns the lowered title map for a kind ("topic" or "goal").
func (v *VaultIndex) table(kind string) map[string]string {
	if kind == "topic" {
		return v.topics
	}
	return v.goals
}

func lowerMap(titles []string) map[string]string {
	out := make(map[string]string, len(titles))
	for _, t := range titles {
		out[strings.ToLower(t)] = t
	}
	return out
}

func (v *VaultIndex) loadTaskOnce(key string) {
	// An eagerly built index (no lazy loader) is read-only: returning before
	// touching `loaded` lets callers share one index across goroutines without a
	// data race on the map.
	if v.loadTask == nil {
		return
	}
	if v.loaded[key] {
		return
	}
	v.loaded[key] = true
	goals, managedBy := v.loadTask(key)
	if len(goals) > 0 {
		if v.taskGoals == nil {
			v.taskGoals = map[string][]string{}
		}
		v.taskGoals[key] = goals
	}
	if managedBy != "" {
		if v.taskManagedBy == nil {
			v.taskManagedBy = map[string]string{}
		}
		v.taskManagedBy[key] = managedBy
	}
}

// Subject returns the kind and title when `title` names a page, else ok=false.
func (v *VaultIndex) Subject(title string) (kind, name string, ok bool) {
	if title == "" {
		return "", "", false
	}
	key := strings.ToLower(strings.TrimSpace(title))
	if t, found := v.topics[key]; found {
		return "topic", t, true
	}
	if g, found := v.goals[key]; found {
		return "goal", g, true
	}
	return "", "", false
}

// GoalsOf returns the goal titles a task's `goals:` frontmatter names, in order.
func (v *VaultIndex) GoalsOf(taskTitle string) []string {
	key := strings.ToLower(taskTitle)
	v.loadTaskOnce(key)
	return v.taskGoals[key]
}

// ManagedByOf returns the subject a task's `managed_by` names — tier 1 of the
// order. Hand-authored, so absent is the common case and never an error.
func (v *VaultIndex) ManagedByOf(taskTitle string) (string, bool) {
	key := strings.ToLower(taskTitle)
	v.loadTaskOnce(key)
	m, ok := v.taskManagedBy[key]
	return m, ok
}

// TopicsOf returns the topics whose `## Goals` lists this goal, alphabetically.
// Sorted so a goal declared by two topics parents identically on every host.
func (v *VaultIndex) TopicsOf(goalTitle string) []string {
	return sortedCopy(v.goalTopics[strings.ToLower(goalTitle)])
}

// TopicsOfTask returns the topics whose `## Goals` lists this TASK directly,
// alphabetically. A topic's section admits tasks as well as goals; without this a
// task sitting directly under a topic fell through to the fleet manager.
func (v *VaultIndex) TopicsOfTask(taskTitle string) []string {
	return sortedCopy(v.taskTopics[strings.ToLower(taskTitle)])
}

func sortedCopy(in []string) []string {
	out := append([]string(nil), in...)
	sort.Strings(out)
	return out
}

// normalizedTitles is `{normalized title: title}`, built once — the index is
// read-only after construction.
//
// ⚠️ It runs on an index the VaultIndexCache shares across concurrent answer-tier
// probes, so the lazy build is guarded by sync.Once: an unsynchronized
// `if v.normTitles == nil` is a data race (and a concurrent map write) the first
// time two probes ask for a title at the same moment.
func (v *VaultIndex) normalizedTitles() map[string]string {
	v.normOnce.Do(func() {
		titles := make(map[string]string, len(v.taskTitles))
		for _, t := range v.taskTitles {
			titles[NormSessionName(t)] = t
		}
		v.normTitles = titles
	})
	return v.normTitles
}

// HasTaskFile reports whether a task file corresponds to this session's registry
// name. It is NOT an equality test: a registry name is a truncated, decorated form
// of a long task title, so the name is stripped of its decoration and then
// accepted when it is a prefix of exactly one title.
func (v *VaultIndex) HasTaskFile(name string) bool {
	key := NormSessionName(name)
	if key == "" {
		return false
	}
	return MatchesOneTitle(key, v.normalizedTitles())
}

// TaskTitleFor returns the task page title this session's registry name matches,
// its path relative to the vault root ("" when the index was built without task
// paths), and whether a page matched — the same exact-then-unique-prefix rule
// HasTaskFile applies.
func (v *VaultIndex) TaskTitleFor(name string) (title, relPath string, ok bool) {
	key := NormSessionName(name)
	if key == "" {
		return "", "", false
	}
	titles := v.normalizedTitles()
	if matched, found := titles[key]; found {
		return matched, v.taskPaths[strings.ToLower(matched)], true
	}
	matched, found := PrefixTitle(key, titles)
	if !found {
		return "", "", false
	}
	return matched, v.taskPaths[strings.ToLower(matched)], true
}
