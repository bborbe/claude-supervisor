// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"os"
	"path/filepath"
	"strings"
)

// Which KIND of manager a spawn is — fleet, topic, goal, or unresolved.
//
// The seven-axis cap (2026-11-10) splits managers into a topic pair and a goal
// pair, and a manager's kind is not on the wire: `spawn_agent` carries
// `role: manager` and a `label`, and nothing else says whether the session runs
// a topic or a goal. So the kind is DERIVED from the label, by the rule the node
// supervisor's fleet board already applies to a live manager: the label is the
// subject's title, and the subject is a page under `23 Topics/` (a topic
// manager) or `24 Goals/` / `23 Goals/` (a goal manager).
//
// ⚠️ ONE RULE, TWO CALLERS, and that is the point. The spawn site classifies the
// session it is about to create and the count classifies the sessions already
// live; both call this, so a manager cannot be counted under one cap and opened
// under another.
//
// ⚠️ Exact, case-insensitive matching only — no slugging and no prefix matching.
// The board's truncation rule exists because a REGISTRY name may be clipped by
// the terminal; a label handed to a spawn is not clipped. A prefix match here
// would file a manager under a cap it does not belong to, and the failure is
// invisible: the cap simply never binds for that session.
//
// A label that resolves to no page is `unresolved` rather than a guess. It still
// answers to the manager cap and the session cap; only the topic/goal pair is
// skipped, because which of the two it belongs to is exactly what could not be
// resolved.
const (
	// ManagerKindFleet is the board's root, outside every manager cap.
	ManagerKindFleet = "fleet"
	// ManagerKindTopic is a manager whose subject is a `23 Topics/` page.
	ManagerKindTopic = "topic"
	// ManagerKindGoal is a manager whose subject is a `24 Goals/` or `23 Goals/` page.
	ManagerKindGoal = "goal"
	// ManagerKindUnresolved is a manager whose subject page could not be found.
	ManagerKindUnresolved = "unresolved"
)

// ManagerKinds is every kind the classifier can answer.
var ManagerKinds = []string{
	ManagerKindFleet, ManagerKindTopic, ManagerKindGoal, ManagerKindUnresolved,
}

// ManagerChip is the `/color` a manager of kind opens with.
//
// A topic manager is pink; every other manager — goal, fleet, unresolved — stays
// orange. Pink is free for the topic tier because an agent never opens a tab
// (role-mode matrix Rule 2), so no other tab session carries it.
func ManagerChip(kind string) string {
	if kind == ManagerKindTopic {
		return "pink"
	}
	return "orange"
}

// FleetManagerLabel is the root's registry name, excluded from the manager caps.
const FleetManagerLabel = "Fleet Manager"

// The subject directories, in the order the classifier reads them. They mirror
// `TOPIC_SUBDIRS` / `GOAL_SUBDIRS` in the node's Python board script; the
// two are a hand-kept pair.
var (
	topicDirs = []string{"23 Topics"}
	goalDirs  = []string{"24 Goals", "23 Goals"}
)

// FileExists is the default existence probe the classifier uses.
func FileExists(path string) bool {
	// #nosec G703 -- the path is a vault subject page composed by this package's
	// own classifier from its topic/goal directory constants and a subject title;
	// it is not an HTTP request parameter. A traversal here could only name
	// another file inside the operator's own vault.
	_, err := os.Stat(path)
	return err == nil
}

// managerKindCandidateNames returns the spellings a launcher produces for one
// subject: the title itself, `<Title> Manager`, and the tier-qualified
// `<Title> Goal Manager` / `<Title> Topic Manager` the open path now mints.
//
// A trailing suffix is stripped only when something precedes it, so a subject
// literally named `Manager` is not reduced to the empty string.
func managerKindCandidateNames(label string) []string {
	name := strings.TrimSpace(label)
	if name == "" {
		return nil
	}
	names := []string{name}
	for _, stripped := range managerSuffixStrippedNames(name) {
		if stripped != name {
			names = append(names, stripped)
		}
	}
	return names
}

// managerSuffixStrippedNames returns every name a manager name reduces to: the
// bare ` Manager` removal first, then the tier-qualified removal when one
// applies.
//
// BOTH are returned, because a subject's own title may end in `Goal` or
// `Topic` — `Some Topic Manager` reduces to `Some Topic` (the subject) and to
// `Some` (the tier rule's lossy reading). Dropping the intermediate form
// resolved that subject to nothing.
func managerSuffixStrippedNames(name string) []string {
	stripped := trimFoldSuffix(name, " manager")
	if stripped == "" {
		return nil
	}
	names := []string{stripped}
	for _, tier := range []string{" goal", " topic"} {
		if inner := trimFoldSuffix(stripped, tier); inner != "" {
			names = append(names, inner)
		}
	}
	return names
}

// trimFoldSuffix drops a trailing suffix, case-insensitively, and only when
// something precedes it — so a name that is the suffix alone is not reduced to
// the empty string.
func trimFoldSuffix(name, suffix string) string {
	if len(name) <= len(suffix) || !strings.EqualFold(name[len(name)-len(suffix):], suffix) {
		return ""
	}
	return strings.TrimSpace(name[:len(name)-len(suffix)])
}

// ManagerKindForLabel answers the kind of manager `label` names, given the vault
// roots to search and an injectable existence probe.
//
// Topics are tried before goals across every root and both spellings: the two
// tables are disjoint, so the order only decides which answer a title that
// somehow sits in both would give — and a topic page is the narrower claim.
func ManagerKindForLabel(label string, roots []string, exists func(string) bool) string {
	names := managerKindCandidateNames(label)
	if len(names) == 0 {
		return ManagerKindUnresolved
	}
	for _, name := range names {
		if strings.EqualFold(name, FleetManagerLabel) {
			return ManagerKindFleet
		}
	}
	if exists == nil {
		exists = FileExists
	}
	for _, dir := range topicDirs {
		if managerPageExists(roots, dir, names, exists) {
			return ManagerKindTopic
		}
	}
	for _, dir := range goalDirs {
		if managerPageExists(roots, dir, names, exists) {
			return ManagerKindGoal
		}
	}
	return ManagerKindUnresolved
}

// managerPageExists reports whether any root holds `<dir>/<name>.md` for any of
// the candidate names.
//
// The direct lookup is case-sensitive, and on macOS that is invisible: APFS
// folds case by default, so `some goal.md` opens `Some Goal.md` and the spec
// asserting a case-insensitive match passed for the filesystem's reason rather
// than the code's. On a case-sensitive filesystem — Linux, which is where the
// agent runs — the same lookup misses and the label resolves to unresolved.
// listedPageMatches is what actually makes the match case-insensitive.
func managerPageExists(roots []string, dir string, names []string, exists func(string) bool) bool {
	for _, root := range roots {
		if strings.TrimSpace(root) == "" {
			continue
		}
		if managerPageInRoot(root, dir, names, exists) {
			return true
		}
	}
	return false
}

// managerPageInRoot answers for one root: the direct lookup first, then the
// case-insensitive listing that makes the match independent of the filesystem.
func managerPageInRoot(root, dir string, names []string, exists func(string) bool) bool {
	for _, name := range names {
		if exists(filepath.Join(root, dir, name+".md")) {
			return true
		}
	}
	return listedPageMatches(filepath.Join(root, dir), names)
}

// listedPageMatches reports whether dir holds a file whose name matches one of
// names, ignoring case.
func listedPageMatches(dir string, names []string) bool {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return false
	}
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		for _, name := range names {
			if strings.EqualFold(entry.Name(), name+".md") {
				return true
			}
		}
	}
	return false
}
