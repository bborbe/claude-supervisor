// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package fleetboard

import (
	"os"
	"path/filepath"
	"sort"
	"strings"
)

const (
	// RootName is the Fleet Manager session's registry name.
	RootName = "Fleet Manager"
	// ManagerColour is a goal or fleet manager's colour.
	ManagerColour = "orange"
	// TopicManagerColour is a topic manager's colour. Pink is free for the topic
	// tier because an agent never opens a tab (role-mode matrix Rule 2).
	TopicManagerColour = "pink"
)

// IsManagerColour reports whether colour is a manager accent: orange for goal
// and fleet managers, pink for topic managers.
func IsManagerColour(colour string) bool {
	switch strings.ToLower(strings.TrimSpace(colour)) {
	case ManagerColour, TopicManagerColour:
		return true
	}
	return false
}

// LoopExts are the sweep-gate file extensions that evidence a manager loop.
var LoopExts = []string{"cadence", "stopped"}

// TaskTitleAbsence is why a row has no resolved task title.
type TaskTitleAbsence string

// Each distinct absence carries its own value, so a manager and an unmanaged
// session are never collapsed into one unexplained null.
const (
	TaskTitleNoManager  TaskTitleAbsence = "manager — manages a subject page, not a task"
	TaskTitleNoTaskFile TaskTitleAbsence = "unmanaged — no stamped title and no task file of that name"
	TaskTitleNoBinding  TaskTitleAbsence = "worker — bound by neither a stamped title nor a task file"
)

// TaskTitleAbsences lists every TaskTitleAbsence the resolver can return.
type TaskTitleAbsences []TaskTitleAbsence

// AvailableTaskTitleAbsences is the closed set of TaskTitleAbsence values.
var AvailableTaskTitleAbsences = TaskTitleAbsences{
	TaskTitleNoManager,
	TaskTitleNoTaskFile,
	TaskTitleNoBinding,
}

// RegistryEntry is one session's registry record.
type RegistryEntry struct {
	Status string
	Name   string
	Cwd    string
}

// Registry is `session id -> entry`.
type Registry map[string]RegistryEntry

// SweepGateDir is the sweep-gate state directory. It honours the same
// `MANAGER_LIVENESS_STATE_DIR` override as manager-liveness, so the two readers of
// one directory cannot disagree.
func SweepGateDir() string {
	dir := os.Getenv("MANAGER_LIVENESS_STATE_DIR")
	if dir == "" {
		dir = "~/.claude/state/sweep-gate"
	}
	if strings.HasPrefix(dir, "~/") {
		if home, err := os.UserHomeDir(); err == nil {
			dir = filepath.Join(home, dir[2:])
		}
	}
	return dir
}

// LoopSlugs returns the subject slugs whose manager loop left a record. `cadence`
// is written at every re-arm and `stopped` at a stand-down, so either is evidence
// a loop owns that subject. An unreadable dir is an empty set — an absent record is
// "not recorded", never "not a manager".
func LoopSlugs(stateDir string) map[string]bool {
	entries, err := os.ReadDir(stateDir)
	if err != nil {
		return map[string]bool{}
	}
	out := map[string]bool{}
	for _, e := range entries {
		name := e.Name()
		i := strings.LastIndex(name, ".")
		if i >= 0 && containsStr(LoopExts, name[i+1:]) {
			out[name[:i]] = true
		}
	}
	return out
}

// subjectHit is one (kind, title) a truncated name resolved to.
type subjectHit struct{ kind, title string }

// ManagerSubject returns the subject a manager's name covers, or ok=false when no
// source resolves it. Three sources are tried in order: the manager loop's own
// record, the exact name, then a truncated name accepted only when exactly one page
// matches.
func ManagerSubject(name string, index *VaultIndex, slugs map[string]bool) (kind, title string, ok bool) {
	if k, t, found := managerSubjectFromLoop(name, index, slugs); found {
		return k, t, true
	}
	if k, t, found := managerSubjectFromName(name, index); found {
		return k, t, true
	}
	return managerSubjectFromPrefix(name, index)
}

// managerSubjectFromLoop matches the name against the manager loop's own record.
// The slug is lossy and not invertible, so the page is matched, never decoded.
func managerSubjectFromLoop(name string, index *VaultIndex, slugs map[string]bool) (string, string, bool) {
	if !slugs[SubjectSlug(name, "topic")] && !slugs[SubjectSlug(name, "goal")] {
		return "", "", false
	}
	for _, branch := range []string{"topic", "goal"} {
		for _, candidate := range index.table(branch) {
			if !slugs[SubjectSlug(candidate, branch)] || Slug(candidate) != Slug(name) {
				continue
			}
			if k, t, found := index.Subject(candidate); found {
				return k, t, true
			}
		}
	}
	return "", "", false
}

// managerSubjectFromName matches a candidate name against a topic or goal title,
// exactly and case-insensitively, with a `<X> Manager` suffix allowed.
func managerSubjectFromName(name string, index *VaultIndex) (string, string, bool) {
	for _, candidate := range NameCandidates(name) {
		if k, t, found := index.Subject(candidate); found {
			return k, t, true
		}
	}
	return "", "", false
}

// managerSubjectFromPrefix accepts a truncated registry name — the normal shape for
// a long title — only when exactly one hit exists across both tables.
func managerSubjectFromPrefix(name string, index *VaultIndex) (string, string, bool) {
	keys := map[string]bool{}
	for _, c := range NameCandidates(name) {
		keys[NormSessionName(c)] = true
	}
	var hits []subjectHit
	for _, kind := range []string{"goal", "topic"} {
		normalized := map[string]string{}
		for _, t := range index.table(kind) {
			normalized[NormSessionName(t)] = t
		}
		hits = appendUniqueHits(hits, kind, keys, normalized)
	}
	if len(hits) == 1 {
		return hits[0].kind, hits[0].title, true
	}
	return "", "", false
}

func appendUniqueHits(hits []subjectHit, kind string, keys map[string]bool, normalized map[string]string) []subjectHit {
	for key := range keys {
		title, found := PrefixTitle(key, normalized)
		if !found {
			continue
		}
		seen := false
		for _, h := range hits {
			if h.kind == kind && h.title == title {
				seen = true
			}
		}
		if !seen {
			hits = append(hits, subjectHit{kind, title})
		}
	}
	return hits
}

// BuildGrouping assigns roles and parents to every registry entry, per the design's
// rules 1-4. Pure: the vault index, colour census, sweep-gate slugs and work map
// are all passed in.
func BuildGrouping(
	registry Registry,
	index *VaultIndex,
	colours map[string]string,
	slugs map[string]bool,
	taskTitles map[string][]string,
) *Grouping {
	if index == nil {
		// A nil index is an unreadable vault index: the board still renders, with no
		// goal/topic links (a flat board beats no board).
		index = NewVaultIndex(VaultIndexInput{})
	}
	names, root := buildNames(registry)
	roles := map[string]Role{}
	parents := map[string]string{}
	subjects := map[string]Subject{}

	assignManagers(names, root, index, colours, slugs, roles, parents, subjects)
	assignWorkers(names, root, index, taskTitles, roles, parents, subjects)

	return &Grouping{Root: root, Roles: roles, Parents: parents, Subjects: subjects}
}

func buildNames(registry Registry) (map[string]string, string) {
	names := make(map[string]string, len(registry))
	root := ""
	for sid, rec := range registry {
		name := strings.TrimSpace(rec.Name)
		names[sid] = name
		if name == RootName && root == "" {
			root = sid
		}
	}
	return names, root
}

// assignManagers applies rule 1: a manager is detected by colour OR by a page the
// name resolves to, so a manager whose subject cannot be resolved is still a
// manager — it simply has no subject, and nothing nests under it.
func assignManagers(
	names map[string]string,
	root string,
	index *VaultIndex,
	colours map[string]string,
	slugs map[string]bool,
	roles map[string]Role,
	parents map[string]string,
	subjects map[string]Subject,
) {
	for sid, name := range names {
		if sid == root {
			roles[sid] = RoleManager
			parents[sid] = ""
			subjects[sid] = Subject{Kind: "root", Title: RootName}
			continue
		}
		kind, title, found := ManagerSubject(name, index, slugs)
		if !found && !IsManagerColour(colours[sid]) {
			continue
		}
		roles[sid] = RoleManager
		parents[sid] = root
		if found {
			subjects[sid] = Subject{Kind: kind, Title: title}
		}
	}
}

func assignWorkers(
	names map[string]string,
	root string,
	index *VaultIndex,
	taskTitles map[string][]string,
	roles map[string]Role,
	parents map[string]string,
	subjects map[string]Subject,
) {
	for sid, name := range names {
		if _, done := roles[sid]; done {
			continue
		}
		assignWorker(sid, name, root, index, taskTitles[sid], roles, parents, subjects)
	}
}

func assignWorker(
	sid, name, root string,
	index *VaultIndex,
	titles []string,
	roles map[string]Role,
	parents map[string]string,
	subjects map[string]Subject,
) {
	// Rule 4 — no task file at all.
	if len(titles) == 0 && !index.HasTaskFile(name) {
		roles[sid] = RoleUnmanaged
		parents[sid] = ParentUnmanaged
		return
	}
	// Rule 2 — the goal chain; rule 3's fallback to the root is the default.
	roles[sid] = RoleWorker
	parents[sid] = root
	for _, title := range titles {
		managedBy, _ := index.ManagedByOf(title)
		if manager := ManagerOnChain(index.GoalsOf(title), index, roles, subjects, managedBy, title); manager != "" {
			parents[sid] = manager
			return
		}
	}
}

// ManagerOnChain returns the live manager covering a task, or "".
//
// A worker is parented to a manager whose subject IS one of its declared subjects
// (`managed_by`, then each goal), then to the goal's declaring topic manager, then
// to the task's own topic. A goal in no topic resolves no declaring-topic rung.
func ManagerOnChain(
	goalTitles []string,
	index *VaultIndex,
	roles map[string]Role,
	subjects map[string]Subject,
	managedBy, taskTitle string,
) string {
	declared := make([]string, 0, len(goalTitles)+1)
	if managedBy != "" {
		declared = append(declared, managedBy)
	}
	declared = append(declared, goalTitles...)
	if sid := managerBySubject(declared, roles, subjects); sid != "" {
		return sid
	}
	for _, goal := range goalTitles {
		if sid := managerBySubject(index.TopicsOf(goal), roles, subjects); sid != "" {
			return sid
		}
	}
	return managerBySubject(index.TopicsOfTask(taskTitle), roles, subjects)
}

func managerBySubject(wanted []string, roles map[string]Role, subjects map[string]Subject) string {
	sids := make([]string, 0, len(subjects))
	for sid := range subjects {
		sids = append(sids, sid)
	}
	sort.Strings(sids)
	for _, want := range wanted {
		for _, sid := range sids {
			if roles[sid] == RoleManager && strings.EqualFold(subjects[sid].Title, want) {
				return sid
			}
		}
	}
	return ""
}

// ManagerForGoal returns `(manager name, source)` for a live manager owning a goal,
// else ("", ""). Source is "goal" when a live manager's subject IS the goal, "topic"
// when it is a topic that declares the goal.
func ManagerForGoal(
	goalTitle string,
	index *VaultIndex,
	registry Registry,
	colours map[string]string,
	slugs map[string]bool,
	taskTitles map[string][]string,
) (name, source string) {
	wanted := strings.TrimSpace(goalTitle)
	if wanted == "" {
		return "", ""
	}
	g := BuildGrouping(registry, index, colours, slugs, taskTitles)
	if name, found := managerNamed(g, registry, wanted); found {
		return name, "goal"
	}
	for _, topic := range index.TopicsOf(wanted) {
		if name, found := managerNamed(g, registry, topic); found {
			return name, "topic"
		}
	}
	return "", ""
}

func managerNamed(g *Grouping, registry Registry, wanted string) (string, bool) {
	for _, sid := range sortedSubjectIDs(g.Subjects) {
		if g.Roles[sid] == RoleManager && strings.EqualFold(g.Subjects[sid].Title, wanted) {
			return registry[sid].Name, true
		}
	}
	return "", false
}

func sortedSubjectIDs(subjects map[string]Subject) []string {
	sids := make([]string, 0, len(subjects))
	for sid := range subjects {
		sids = append(sids, sid)
	}
	sort.Strings(sids)
	return sids
}

// TaskTitleReason is why a row has no resolved task title — "" when it has one.
func TaskTitleReason(role Role, titles []string) TaskTitleAbsence {
	if len(titles) > 0 {
		return ""
	}
	switch role {
	case RoleManager:
		return TaskTitleNoManager
	case RoleUnmanaged:
		return TaskTitleNoTaskFile
	default:
		return TaskTitleNoBinding
	}
}
