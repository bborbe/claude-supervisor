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
	// ManagerColour is the colour that alone makes a session a manager.
	ManagerColour = "orange"
)

// LoopExts are the sweep-gate file extensions that evidence a manager loop.
var LoopExts = []string{"cadence", "stopped"}

// Task-title absence reasons. Each distinct absence carries its own value, so a
// manager and an unmanaged session are never collapsed into one unexplained null.
const (
	TaskTitleNoManager  = "manager — manages a subject page, not a task"
	TaskTitleNoTaskFile = "unmanaged — no stamped title and no task file of that name"
	TaskTitleNoBinding  = "worker — bound by neither a stamped title nor a task file"
)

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
		if i < 0 {
			continue
		}
		if containsStr(LoopExts, name[i+1:]) {
			out[name[:i]] = true
		}
	}
	return out
}

// ManagerSubject returns the subject a manager's name covers, or ok=false when
// neither source resolves.
//
// Source 1 is the manager loop's own record (its slug names the subject). Source 2
// is the registry name against a topic or goal title, exactly and
// case-insensitively, with a `<X> Manager` suffix allowed. Source 3 is a truncated
// registry name — the normal shape for a long title — accepted only when exactly
// one hit exists across both tables.
func ManagerSubject(name string, index *VaultIndex, slugs map[string]bool) (kind, title string, ok bool) {
	if slugs[SubjectSlug(name, "topic")] || slugs[SubjectSlug(name, "goal")] {
		for _, branch := range []string{"topic", "goal"} {
			for _, candidate := range index.table(branch) {
				if slugs[SubjectSlug(candidate, branch)] && Slug(candidate) == Slug(name) {
					if k, t, found := index.Subject(candidate); found {
						return k, t, true
					}
				}
			}
		}
	}
	for _, candidate := range NameCandidates(name) {
		if k, t, found := index.Subject(candidate); found {
			return k, t, true
		}
	}
	keys := map[string]bool{}
	for _, c := range NameCandidates(name) {
		keys[NormSessionName(c)] = true
	}
	type hit struct{ kind, title string }
	var hits []hit
	for _, kind := range []string{"goal", "topic"} {
		normalized := map[string]string{}
		for _, t := range index.table(kind) {
			normalized[NormSessionName(t)] = t
		}
		for key := range keys {
			h, found := PrefixTitle(key, normalized)
			if !found {
				continue
			}
			seen := false
			for _, x := range hits {
				if x.kind == kind && x.title == h {
					seen = true
				}
			}
			if !seen {
				hits = append(hits, hit{kind, h})
			}
		}
	}
	if len(hits) == 1 {
		return hits[0].kind, hits[0].title, true
	}
	return "", "", false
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
	names := make(map[string]string, len(registry))
	root := ""
	for sid, rec := range registry {
		name := strings.TrimSpace(rec.Name)
		names[sid] = name
		if name == RootName && root == "" {
			root = sid
		}
	}

	roles := map[string]Role{}
	parents := map[string]string{}
	subjects := map[string]Subject{}

	// Rule 1 — managers. Detection is by colour OR by a page the name resolves to,
	// so a manager whose subject cannot be resolved is still a manager; it simply
	// has no subject, and nothing nests under it.
	for sid, name := range names {
		if sid == root {
			roles[sid] = RoleManager
			parents[sid] = ""
			subjects[sid] = Subject{Kind: "root", Title: RootName}
			continue
		}
		kind, title, found := ManagerSubject(name, index, slugs)
		if found || strings.ToLower(strings.TrimSpace(colours[sid])) == ManagerColour {
			roles[sid] = RoleManager
			parents[sid] = root
			if found {
				subjects[sid] = Subject{Kind: kind, Title: title}
			}
		}
	}

	for sid, name := range names {
		if _, done := roles[sid]; done {
			continue
		}
		titles := taskTitles[sid]
		// Rule 4 — no task file at all.
		if len(titles) == 0 && !index.HasTaskFile(name) {
			roles[sid] = RoleUnmanaged
			parents[sid] = ParentUnmanaged
			continue
		}
		// Rule 2 — the goal chain; rule 3's fallback to the root is the default.
		roles[sid] = RoleWorker
		parents[sid] = root
		for _, title := range titles {
			managedBy, _ := index.ManagedByOf(title)
			if manager := ManagerOnChain(index.GoalsOf(title), index, roles, subjects, managedBy, title); manager != "" {
				parents[sid] = manager
				break
			}
		}
	}
	return &Grouping{Root: root, Roles: roles, Parents: parents, Subjects: subjects}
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
			if roles[sid] != RoleManager {
				continue
			}
			if strings.EqualFold(subjects[sid].Title, want) {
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
	for _, sid := range sortedSubjectIDs(g.Subjects) {
		if g.Roles[sid] != RoleManager {
			continue
		}
		if strings.EqualFold(g.Subjects[sid].Title, wanted) {
			return registry[sid].Name, "goal"
		}
	}
	for _, topic := range index.TopicsOf(wanted) {
		for _, sid := range sortedSubjectIDs(g.Subjects) {
			if g.Roles[sid] != RoleManager {
				continue
			}
			if strings.EqualFold(g.Subjects[sid].Title, topic) {
				return registry[sid].Name, "topic"
			}
		}
	}
	return "", ""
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
func TaskTitleReason(role Role, titles []string) string {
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
