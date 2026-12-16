// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package proposemanagers

import (
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"github.com/bborbe/claude-supervisor/pkg/fleetboard"
)

// Threshold is the approved-task count a goal must reach by default. `1` would make
// every approved row its own candidate and turn the card into a second
// approved-not-started reading.
const Threshold = 2

// RootName is the board's root, excluded from the live-manager count: the operator's
// design puts the Fleet Manager outside the cap.
const RootName = "Fleet Manager"

// The three startability tokens, mirroring `pkg/undertargetstate`. `unknown` is its
// own value because a blank phase is neither startable nor unstartable.
const (
	Startable   = "startable"
	Unstartable = "unstartable"
	Unknown     = "unknown"
)

// The topic dirs a vault may keep its topic pages in. Probed, never assumed.
var topicDirs = []string{"23 Topics", "22 Topics"}

// goalDirs are the goal-page directories tried for a `--tasks-dir` root.
var goalDirs = []string{"24 Goals", "23 Goals"}

// livePhases are the phases that count toward the threshold.
var livePhases = map[string]bool{"planning": true, "execution": true}

// liveStatuses are the non-terminal scheduling states. A row that is completed,
// aborted, on hold or parked in backlog is not waiting work.
var liveStatuses = map[string]bool{"next": true, "todo": true, "in_progress": true, "": true}

// wikilink captures the target of `[[Target]]`.
var wikilink = regexp.MustCompile(`\[\[([^\]]+)\]\]`)

// root is one vault's scan roots.
type root struct {
	Name      string
	TasksDir  string
	GoalsDir  string
	TopicsDir string
}

// row is one approved, non-terminal task row under one goal.
type row struct {
	Goal         string
	Vault        root
	Title        string
	Phase        *string
	Startability string
}

// candidate is one qualifying goal.
type candidate struct {
	Goal         string
	Vault        string
	Approved     int
	Tasks        []string
	Rows         []string
	Startability map[string]string
	// StartabilityKeys preserves the insertion order of the group's rows for the
	// --json output, the way a Python dict does.
	StartabilityKeys []string
	Priority         *int
	Phase            *string
}

// registration is `(subject, branch, vault)` from a manager session's registration.
type registration struct {
	Subject string
	Branch  string
	Vault   string
}

// splitLines mirrors Python's str.splitlines for the common line endings.
func splitLines(text string) []string {
	text = strings.ReplaceAll(text, "\r\n", "\n")
	text = strings.ReplaceAll(text, "\r", "\n")
	return strings.Split(text, "\n")
}

// field returns the first value of a scalar frontmatter key, or nil.
func field(block, key string) *string {
	pattern := regexp.MustCompile(`(?m)^` + regexp.QuoteMeta(key) + `:\s*(.+)$`)
	match := pattern.FindStringSubmatch(block)
	if match == nil {
		return nil
	}
	value := strings.TrimSpace(match[1])
	value = strings.Trim(value, `"`)
	value = strings.Trim(value, "'")
	return &value
}

// fieldString returns the field value or "" when the key is absent.
func fieldString(block, key string) string {
	if value := field(block, key); value != nil {
		return *value
	}
	return ""
}

// listField returns the items of a YAML block list under key.
func listField(block, key string) []string {
	header := regexp.MustCompile(`^` + regexp.QuoteMeta(key) + `:\s*$`)
	item := regexp.MustCompile(`^\s+-\s+(.*)$`)
	out := []string{}
	collecting := false
	for _, line := range splitLines(block) {
		if header.MatchString(line) {
			collecting = true
			continue
		}
		if !collecting {
			continue
		}
		if match := item.FindStringSubmatch(line); match != nil {
			value := strings.TrimSpace(match[1])
			value = strings.Trim(value, `"`)
			value = strings.Trim(value, "'")
			out = append(out, value)
			continue
		}
		if strings.TrimSpace(line) != "" && !strings.HasPrefix(line, " ") {
			break
		}
	}
	return out
}

// goalName unwraps `[[Some Goal]]` / `'[[Some Goal]]'` to `Some Goal`.
func goalName(link string) string {
	value := strings.TrimSpace(link)
	value = strings.Trim(value, `"`)
	value = strings.Trim(value, "'")
	value = strings.Trim(value, "[]")
	return strings.TrimSpace(value)
}

// classify returns the startability bit for one row's phase value. An absent phase
// is unstartable; an explicitly blank phase is unknown.
func classify(phase *string) string {
	if phase == nil {
		return Unstartable
	}
	trimmed := strings.TrimSpace(*phase)
	if trimmed == "" {
		return Unknown
	}
	if livePhases[strings.ToLower(trimmed)] {
		return Startable
	}
	return Unstartable
}

// goalPriority returns the goal page's priority, or nil when it has none.
func goalPriority(goalsDir, name string) *int {
	if goalsDir == "" {
		return nil
	}
	body, err := os.ReadFile(filepath.Join(goalsDir, name+".md"))
	if err != nil {
		return nil
	}
	block := fleetboard.Frontmatter(string(body))
	raw := field(block, "priority")
	if raw == nil {
		return nil
	}
	value, err := strconv.Atoi(*raw)
	if err != nil {
		return nil
	}
	return &value
}

// goalPhase returns the goal page's phase, or nil when it has none.
func goalPhase(goalsDir, name string) *string {
	if goalsDir == "" {
		return nil
	}
	body, err := os.ReadFile(filepath.Join(goalsDir, name+".md"))
	if err != nil {
		return nil
	}
	block := fleetboard.Frontmatter(string(body))
	return field(block, "phase")
}

// topicsByGoal maps each goal title to the topic titles whose `## Goals` list it.
func topicsByGoal(vault root) map[string]map[string]bool {
	out := map[string]map[string]bool{}
	if vault.TopicsDir == "" {
		return out
	}
	entries, err := os.ReadDir(vault.TopicsDir)
	if err != nil {
		return out
	}
	for _, entry := range entries {
		filename := entry.Name()
		if !strings.HasSuffix(filename, ".md") {
			continue
		}
		body, err := os.ReadFile(filepath.Join(vault.TopicsDir, filename))
		if err != nil {
			continue
		}
		collecting := false
		for _, line := range splitLines(string(body)) {
			if strings.HasPrefix(line, "#") {
				heading := strings.ToLower(strings.TrimSpace(line))
				heading = strings.TrimLeft(heading, "#")
				collecting = strings.TrimSpace(heading) == "goals"
				continue
			}
			if !collecting {
				continue
			}
			for _, match := range wikilink.FindAllStringSubmatch(line, -1) {
				goal := goalName(match[1])
				if out[goal] == nil {
					out[goal] = map[string]bool{}
				}
				out[goal][filename[:len(filename)-3]] = true
			}
		}
	}
	return out
}

// scan returns every approved, non-terminal task row across the roots.
func scan(roots []root) []row {
	rows := []row{}
	for _, vault := range roots {
		entries, err := os.ReadDir(vault.TasksDir)
		if err != nil {
			continue
		}
		for _, entry := range entries {
			filename := entry.Name()
			if !strings.HasSuffix(filename, ".md") {
				continue
			}
			body, err := os.ReadFile(filepath.Join(vault.TasksDir, filename))
			if err != nil {
				continue
			}
			block := fleetboard.Frontmatter(string(body))
			if block == "" || fieldString(block, "approved_at") == "" {
				continue
			}
			if !liveStatuses[strings.ToLower(strings.TrimSpace(fieldString(block, "status")))] {
				continue
			}
			title := filename[:len(filename)-3]
			phase := field(block, "phase")
			for _, link := range listField(block, "goals") {
				rows = append(rows, row{
					Goal:         goalName(link),
					Vault:        vault,
					Title:        title,
					Phase:        phase,
					Startability: classify(phase),
				})
			}
		}
	}
	return rows
}

// managed reports whether a live manager names any of the titles.
func managed(
	titles []string,
	labels []string,
	registrations []registration,
	vault string,
	liveOK func(subject, branch string) bool,
) bool {
	normalized := map[string]string{}
	for _, title := range titles {
		if title != "" {
			normalized[fleetboard.NormSessionName(title)] = title
		}
	}
	for _, label := range labels {
		for _, base := range fleetboard.NameCandidates(label) {
			if fleetboard.MatchesOneTitle(fleetboard.NormSessionName(base), normalized) {
				return true
			}
		}
	}
	wanted := strings.ToLower(strings.TrimSpace(vault))
	for _, reg := range registrations {
		if wanted == "" || strings.ToLower(strings.TrimSpace(reg.Vault)) != wanted {
			continue
		}
		if !fleetboard.MatchesOneTitle(fleetboard.NormSessionName(reg.Subject), normalized) {
			continue
		}
		if liveOK(reg.Subject, reg.Branch) {
			return true
		}
	}
	return false
}

// qualify returns the qualifying goals, ranked.
// goalGroup is one (vault, goal) bucket of scanned rows.
type goalGroup struct {
	goal     string
	vault    root
	rows     map[string]string
	rowOrder []string
}

// groupRows buckets scanned rows by (vault name, goal name), preserving first-seen
// order — the Python dict's insertion order.
func groupRows(rows []row) []*goalGroup {
	groups := map[string]*goalGroup{}
	order := []string{}
	for _, item := range rows {
		key := item.Vault.Name + "\x00" + item.Goal
		existing, found := groups[key]
		if !found {
			existing = &goalGroup{goal: item.Goal, vault: item.Vault, rows: map[string]string{}}
			groups[key] = existing
			order = append(order, key)
		}
		if _, present := existing.rows[item.Title]; !present {
			existing.rowOrder = append(existing.rowOrder, item.Title)
		}
		existing.rows[item.Title] = item.Startability
	}
	out := make([]*goalGroup, 0, len(order))
	for _, key := range order {
		out = append(out, groups[key])
	}
	return out
}

// qualify returns the qualifying goals, ranked.
func qualify(
	rows []row,
	labels []string,
	topics map[string]map[string]bool,
	threshold int,
	registrations []registration,
	liveOK func(subject, branch string) bool,
) []candidate {
	candidates := []candidate{}
	for _, item := range groupRows(rows) {
		if built, ok := qualifyGroup(item, labels, topics, threshold, registrations, liveOK); ok {
			candidates = append(candidates, built)
		}
	}
	sort.SliceStable(candidates, func(i, j int) bool {
		a, b := candidates[i], candidates[j]
		ap, bp := 99, 99
		if a.Priority != nil {
			ap = *a.Priority
		}
		if b.Priority != nil {
			bp = *b.Priority
		}
		if ap != bp {
			return ap < bp
		}
		if a.Approved != b.Approved {
			return a.Approved > b.Approved
		}
		return strings.ToLower(a.Goal) < strings.ToLower(b.Goal)
	})
	return candidates
}

// qualifyGroup answers whether one group qualifies and builds its candidate.
func qualifyGroup(
	item *goalGroup,
	labels []string,
	topics map[string]map[string]bool,
	threshold int,
	registrations []registration,
	liveOK func(subject, branch string) bool,
) (candidate, bool) {
	live := []string{}
	for _, title := range item.rowOrder {
		if item.rows[title] == Startable {
			live = append(live, title)
		}
	}
	sort.Strings(live)
	if len(live) < threshold {
		return candidate{}, false
	}
	titles := []string{item.goal}
	topicTitles := []string{}
	for topic := range topics[item.goal] {
		topicTitles = append(topicTitles, topic)
	}
	sort.Strings(topicTitles)
	titles = append(titles, topicTitles...)
	if managed(titles, labels, registrations, item.vault.Name, liveOK) {
		return candidate{}, false
	}
	allRows := make([]string, 0, len(item.rows))
	for title := range item.rows {
		allRows = append(allRows, title)
	}
	sort.Strings(allRows)
	startability := map[string]string{}
	for title, bit := range item.rows {
		startability[title] = bit
	}
	return candidate{
		Goal:             item.goal,
		Vault:            item.vault.Name,
		Approved:         len(live),
		Tasks:            live,
		Rows:             allRows,
		Startability:     startability,
		StartabilityKeys: append([]string{}, item.rowOrder...),
		Priority:         goalPriority(item.vault.GoalsDir, item.goal),
		Phase:            goalPhase(item.vault.GoalsDir, item.goal),
	}, true
}

// capCards returns the top free candidates, in rank order.
func capCards(candidates []candidate, free *int) []candidate {
	if free == nil {
		return append([]candidate{}, candidates...)
	}
	if *free <= 0 {
		return []candidate{}
	}
	if *free >= len(candidates) {
		return append([]candidate{}, candidates...)
	}
	return append([]candidate{}, candidates[:*free]...)
}

// dedupKey is `fleet-propose-manager:<goal name>` — membership only.
func dedupKey(goal string) string { return "fleet-propose-manager:" + goal }

// approveDedupKey is `fleet-approve-manager:<goal name>`, the todo goal's key.
func approveDedupKey(goal string) string { return "fleet-approve-manager:" + goal }

// cardKey is the dedup key for this candidate.
func cardKey(item candidate) string {
	if item.Phase != nil && *item.Phase == "todo" {
		return approveDedupKey(item.Goal)
	}
	return dedupKey(item.Goal)
}

// keyCollisions returns the keys two or more candidates share.
func keyCollisions(candidates []candidate) map[string][]string {
	seen := map[string][]string{}
	for _, item := range candidates {
		key := cardKey(item)
		seen[key] = append(seen[key], item.Goal)
	}
	out := map[string][]string{}
	for key, goals := range seen {
		if len(goals) > 1 {
			out[key] = goals
		}
	}
	return out
}
