// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package proposemanagers

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/bborbe/errors"

	"github.com/bborbe/claude-supervisor/pkg/fleetboard"
)

// GoalThreshold is the operator's approved-task threshold for this card.
const GoalThreshold = 2

// RootName is the Fleet Manager label, excluded from the manager count.
const RootName = "Fleet Manager"

// Candidate is one qualifying goal.
type Candidate struct {
	Goal         string            `json:"goal"`
	Vault        string            `json:"vault"`
	Approved     int               `json:"approved"`
	Tasks        []string          `json:"tasks"`
	Rows         []string          `json:"rows"`
	Startability map[string]string `json:"startability"`
	Priority     *int              `json:"priority"`
	Phase        *string           `json:"phase"`
}

// Card is one attention-board ask.
type Card struct {
	DedupKey  string   `json:"dedup_key"`
	Payload   string   `json:"payload"`
	Context   string   `json:"context"`
	Options   []string `json:"options"`
	Recommend string   `json:"recommend"`
}

// Registration is one live manager's recorded `(subject, branch, vault)`.
type Registration struct {
	Subject string
	Branch  string
	Vault   string
}

// LiveManagers is one board read's manager labels and registrations.
type LiveManagers struct {
	Labels        []string
	Registrations []Registration
}

// LiveManagerLabels returns the live managers' labels, Fleet Manager excluded.
// ok is false when the board could not be read — `None` in the Python, never `[]`.
func LiveManagerLabels(boardJSON string) ([]string, bool) {
	var parsed any
	if err := json.Unmarshal([]byte(boardJSON), &parsed); err != nil {
		return nil, false
	}
	object, ok := parsed.(map[string]any)
	if !ok {
		return nil, false
	}
	sessions, ok := object["sessions"].([]any)
	if !ok {
		return nil, false
	}
	labels := []string{}
	for _, item := range sessions {
		session, ok := item.(map[string]any)
		if !ok {
			continue
		}
		if role, _ := session["role"].(string); role != "manager" {
			continue
		}
		label := strings.TrimSpace(stringValue(session["label"]))
		if label == RootName {
			continue
		}
		labels = append(labels, label)
	}
	return labels, true
}

// LiveRegistrations returns one registration per live manager session that has
// one, read from the worker-manager registration directory.
func LiveRegistrations(boardJSON, workerManagerDir string) []Registration {
	found := []Registration{}
	var parsed any
	if err := json.Unmarshal([]byte(boardJSON), &parsed); err != nil {
		return found
	}
	object, ok := parsed.(map[string]any)
	if !ok {
		return found
	}
	sessions, ok := object["sessions"].([]any)
	if !ok {
		return found
	}
	for _, item := range sessions {
		session, ok := item.(map[string]any)
		if !ok {
			continue
		}
		if role, _ := session["role"].(string); role != "manager" {
			continue
		}
		if strings.TrimSpace(stringValue(session["label"])) == RootName {
			continue
		}
		sessionID, ok := session["session_id"].(string)
		if !ok {
			continue
		}
		if registration, ok := RegistrationFromID(workerManagerDir, sessionID); ok {
			found = append(found, registration)
		}
	}
	return found
}

// RegistrationFromID reads one session's registration file.
func RegistrationFromID(workerManagerDir, sessionID string) (Registration, bool) {
	if sessionID == "" {
		return Registration{}, false
	}
	if sessionID == "." || sessionID == ".." ||
		strings.Contains(sessionID, "/") ||
		strings.Contains(sessionID, "\\") ||
		strings.Contains(sessionID, "\x00") {
		return Registration{}, false
	}
	data, err := os.ReadFile(filepath.Join(workerManagerDir, sessionID+".json"))
	if err != nil {
		return Registration{}, false
	}
	var parsed any
	if err := json.Unmarshal(data, &parsed); err != nil {
		return Registration{}, false
	}
	object, ok := parsed.(map[string]any)
	if !ok {
		return Registration{}, false
	}
	subject, subjectOK := object["subject"].(string)
	branch, branchOK := object["branch"].(string)
	if !subjectOK || !branchOK || subject == "" || branch == "" {
		return Registration{}, false
	}
	vault, _ := object["vault"].(string)
	return Registration{Subject: subject, Branch: branch, Vault: vault}, true
}

// WorkerManagerDirFromEnv resolves the registration directory from the
// environment, honouring the same two overrides the Python reads.
func WorkerManagerDirFromEnv(getenv func(string) string) string {
	if getenv == nil {
		getenv = os.Getenv
	}
	raw := getenv("SUPERVISOR_WORKER_MANAGER_DIR")
	if raw == "" {
		raw = getenv("WORKER_MANAGER_STATE_DIR")
	}
	if raw == "" {
		raw = "~/.claude/state/worker-manager"
	}
	return expandHome(raw)
}

// stringValue returns the string at value, or "" for any non-string.
func stringValue(value any) string {
	text, _ := value.(string)
	return text
}

// Managed reports whether a live manager names any of titles.
func Managed(
	titles []string,
	labels []string,
	registrations []Registration,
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
	if liveOK == nil {
		liveOK = func(string, string) bool { return false }
	}
	wanted := strings.ToLower(strings.TrimSpace(vault))
	for _, registration := range registrations {
		if wanted == "" || strings.ToLower(strings.TrimSpace(registration.Vault)) != wanted {
			continue
		}
		if !fleetboard.MatchesOneTitle(fleetboard.NormSessionName(registration.Subject), normalized) {
			continue
		}
		if liveOK(registration.Subject, registration.Branch) {
			return true
		}
	}
	return false
}

// group is the rows of one (vault, goal) pair.
type group struct {
	goal  string
	vault Vault
	rows  map[string]string
}

// groupKey is the (vault name, goal name) grouping key.
type groupKey struct {
	vault string
	goal  string
}

// Qualify returns the qualifying goals, ranked — a pure function over already-read
// inputs.
func Qualify(
	rows []Row,
	labels []string,
	topics map[string]map[string]bool,
	threshold int,
	registrations []Registration,
	liveOK func(subject, branch string) bool,
) []Candidate {
	groups := []*group{}
	index := map[groupKey]*group{}
	for _, row := range rows {
		key := groupKey{vault: row.Vault.Name, goal: row.Goal}
		current, ok := index[key]
		if !ok {
			current = &group{goal: row.Goal, vault: row.Vault, rows: map[string]string{}}
			index[key] = current
			groups = append(groups, current)
		}
		current.rows[row.Title] = row.Startability
	}

	candidates := []Candidate{}
	for _, current := range groups {
		live := []string{}
		for title, bit := range current.rows {
			if bit == Startable {
				live = append(live, title)
			}
		}
		sort.Strings(live)
		if len(live) < threshold {
			continue
		}
		topicNames := []string{}
		for name := range topics[current.goal] {
			topicNames = append(topicNames, name)
		}
		sort.Strings(topicNames)
		titles := append([]string{current.goal}, topicNames...)
		if Managed(titles, labels, registrations, current.vault.Name, liveOK) {
			continue
		}
		rowList := make([]string, 0, len(current.rows))
		for title := range current.rows {
			rowList = append(rowList, title)
		}
		sort.Strings(rowList)
		startability := make(map[string]string, len(current.rows))
		for title, bit := range current.rows {
			startability[title] = bit
		}
		candidates = append(candidates, Candidate{
			Goal:         current.goal,
			Vault:        current.vault.Name,
			Approved:     len(live),
			Tasks:        live,
			Rows:         rowList,
			Startability: startability,
			Priority:     GoalPriority(current.vault.GoalsDir, current.goal),
			Phase:        GoalPhase(current.vault.GoalsDir, current.goal),
		})
	}

	sort.SliceStable(candidates, func(i, j int) bool {
		left, right := candidates[i], candidates[j]
		leftPriority, rightPriority := 99, 99
		if left.Priority != nil {
			leftPriority = *left.Priority
		}
		if right.Priority != nil {
			rightPriority = *right.Priority
		}
		if leftPriority != rightPriority {
			return leftPriority < rightPriority
		}
		if left.Approved != right.Approved {
			return left.Approved > right.Approved
		}
		return strings.ToLower(left.Goal) < strings.ToLower(right.Goal)
	})
	return candidates
}

// CapCards returns the top `free` candidates, in rank order.
// A nil free is UNLIMITED (the operator's 0 off switch); <= 0 posts none.
func CapCards(candidates []Candidate, free *int) []Candidate {
	if free == nil {
		return append([]Candidate{}, candidates...)
	}
	if *free <= 0 {
		return []Candidate{}
	}
	if *free >= len(candidates) {
		return append([]Candidate{}, candidates...)
	}
	return append([]Candidate{}, candidates[:*free]...)
}

// DedupKey is `fleet-propose-manager:<goal name>`.
func DedupKey(goal string) string {
	return "fleet-propose-manager:" + goal
}

// ApproveDedupKey is `fleet-approve-manager:<goal name>`.
func ApproveDedupKey(goal string) string {
	return "fleet-approve-manager:" + goal
}

// CardKey is the dedup key for this candidate — the approve key at phase: todo.
func CardKey(candidate Candidate) string {
	if candidate.Phase != nil && *candidate.Phase == "todo" {
		return ApproveDedupKey(candidate.Goal)
	}
	return DedupKey(candidate.Goal)
}

// KeyCollisions returns `{key: [goal, …]}` for keys two or more candidates share.
func KeyCollisions(candidates []Candidate) map[string][]string {
	seen := map[string][]string{}
	for _, candidate := range candidates {
		key := CardKey(candidate)
		seen[key] = append(seen[key], candidate.Goal)
	}
	collisions := map[string][]string{}
	for key, goals := range seen {
		if len(goals) > 1 {
			collisions[key] = goals
		}
	}
	return collisions
}

// CardFor builds the card's fields — one shape, chosen by the goal's phase.
func CardFor(candidate Candidate, free, cap *int) Card {
	tasksSummary := strings.Join(firstTasks(candidate.Tasks, 3), "; ")
	if len(candidate.Tasks) > 3 {
		tasksSummary += "; …"
	}
	priorityText := "unset"
	if candidate.Priority != nil {
		priorityText = fmt.Sprintf("%d", *candidate.Priority)
	}
	if candidate.Phase != nil && *candidate.Phase == "todo" {
		return Card{
			DedupKey: ApproveDedupKey(candidate.Goal),
			Payload: fmt.Sprintf(
				"Goal \"%s\" (%s) holds %d approved tasks in planning/execution, sits at phase: todo, and has no live manager. Approve it for management?",
				candidate.Goal, candidate.Vault, candidate.Approved,
			),
			Context: fmt.Sprintf(
				"approved: %d · phase: todo (approval inbox) · priority: %s · tasks: %s · approving records approved_by/approved_at and flips it to planning: vault-cli goal approve \"%s\"",
				candidate.Approved, priorityText, tasksSummary, candidate.Goal,
			),
			Options:   []string{"approve", "not now"},
			Recommend: "approve",
		}
	}
	return Card{
		DedupKey: DedupKey(candidate.Goal),
		Payload: fmt.Sprintf(
			"Goal \"%s\" (%s) holds %d approved tasks in planning/execution and has no live manager. Start a manager for it?",
			candidate.Goal, candidate.Vault, candidate.Approved,
		),
		Context: fmt.Sprintf(
			"approved: %d · priority: %s · manager slots free: %s of %s · tasks: %s",
			candidate.Approved, priorityText, limitText(free), limitText(cap), tasksSummary,
		),
		Options:   []string{"start manager", "not now"},
		Recommend: "start manager",
	}
}

// firstTasks returns up to n tasks.
func firstTasks(tasks []string, n int) []string {
	if len(tasks) <= n {
		return tasks
	}
	return tasks[:n]
}

// limitText renders a limit pointer: nil is unlimited.
func limitText(value *int) string {
	if value == nil {
		return "unlimited"
	}
	return fmt.Sprintf("%d", *value)
}

// expandHome replaces a leading ~ with the user's home directory.
func expandHome(path string) string {
	if strings.HasPrefix(path, "~/") {
		if home, err := os.UserHomeDir(); err == nil {
			return filepath.Join(home, path[2:])
		}
	}
	return path
}

// slugForLiveness validates the branch and builds the state slug.
func slugForLiveness(subject, branch string) (string, error) {
	if branch != "goal" && branch != "topic" && branch != "fleet" && branch != "task" {
		return "", errors.Errorf(context.Background(),
			"branch must be one of (goal, topic, fleet, task), got %q", branch)
	}
	return branch + "--" + BaseSlug(subject), nil
}

// Slug is the exported branch-prefixed slug, raising on an unknown branch.
func Slug(subject, branch string) (string, error) {
	return slugForLiveness(subject, branch)
}
