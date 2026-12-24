// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

// Package managerapproval decides which `phase: todo` rows a manager may approve.
//
// A goal manager may approve a task, and a topic manager a goal or a task, when the row
// closes a named, still-open closing item of the manager's own subject (operator,
// 2026-12-24). Everything that can be read from disk is read here and never taken from
// the caller: the row's phase and membership, the subject's phase, whether the item is
// open, and whether its text is still the text the operator approved.
//
// The last one is the guard against a manager widening its own mandate. Vault commits are
// written by a sync daemon, so git cannot say WHO changed a criterion; it can say WHETHER
// it changed. An item whose text differs from the baseline revision needs one operator
// confirmation per subject before it can carry an approval.
//
// Every unreadable or missing fact refuses the row. A refused row stays at `phase: todo`.
package managerapproval

import (
	"context"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"go.yaml.in/yaml/v3"
)

// Tier is the tier of the manager asking.
type Tier string

const (
	// TierGoal is a goal manager: tasks of its own goal.
	TierGoal Tier = "goal"
	// TierTopic is a topic manager: goals, and tasks, of its own topic.
	TierTopic Tier = "topic"
)

// Refusal reasons, printed verbatim in the round's table.
const (
	ReasonOneWay           = "one-way-step"
	ReasonDoorReason       = "door-reason-missing"
	ReasonNoItem           = "no-item-named"
	ReasonItemNotOpen      = "item-not-open-on-subject"
	ReasonOtherSubject     = "belongs-to-another-subject"
	ReasonSubjectNotActive = "subject-not-in-execution"
	ReasonCovered          = "item-already-covered"
	ReasonCoverageUnknown  = "coverage-not-stated"
	ReasonUnconfirmed      = "item-changed-since-approval"
	ReasonNoCapacity       = "no-free-capacity"
	ReasonNotTodo          = "not-in-approval-inbox"
	ReasonFlagged          = "already-approved-by-flag"
	ReasonUnreadable       = "page-unreadable"
	ReasonTier             = "goal-approval-needs-topic-tier"
	ReasonKind             = "unknown-kind"
)

// Candidate is one row the manager proposes. Only the manager's judgment is carried here;
// facts are read from disk.
type Candidate struct {
	Name string `json:"name"`
	// Kind is `task` or `goal`.
	Kind string `json:"kind"`
	// Owner is the goal whose item the task closes, for a topic manager's task under one
	// of its goals. Empty means the manager's own subject.
	Owner string `json:"owner"`
	// Item is the closing item's text, verbatim from the owner's page.
	Item       string `json:"item"`
	Door       string `json:"door"`
	DoorReason string `json:"door_reason"`
	// CoveredBy names the running task that already covers the item, or is empty for
	// none. Absent is not "none": it refuses the row.
	CoveredBy *string `json:"covered_by"`
}

// Capacity is the fleet's live and soft-limit worker count.
type Capacity struct {
	Live *int `json:"live"`
	Soft *int `json:"soft"`
}

// Request is one round's question.
type Request struct {
	Tier       Tier        `json:"-"`
	Subject    string      `json:"-"`
	Capacity   Capacity    `json:"cap"`
	Candidates []Candidate `json:"candidates"`
}

// Approval is one row the manager approves, with the record it writes.
type Approval struct {
	Name            string `json:"name"`
	Kind            string `json:"kind"`
	ApprovedFor     string `json:"approved_for"`
	ApprovedForItem string `json:"approved_for_item"`
}

// Refusal is one row that stays in the operator's inbox.
type Refusal struct {
	Name   string `json:"name"`
	Reason string `json:"reason"`
}

// Confirmation is the one card a subject with changed items needs.
type Confirmation struct {
	Subject string   `json:"subject"`
	Kind    string   `json:"kind"`
	Items   []string `json:"items"`
}

// Decision is the answer for one round.
type Decision struct {
	Approve []Approval     `json:"approve"`
	Refused []Refusal      `json:"refused"`
	Confirm []Confirmation `json:"confirm"`
}

// Dirs are the vault-relative page directories.
type Dirs struct {
	Tasks  string
	Goals  string
	Topics string
}

// History returns a page's text at the first revision committed at or after a time.
type History interface {
	TextSince(ctx context.Context, path string, since time.Time) (string, error)
}

// Decider answers approval requests for one vault.
type Decider struct {
	Root    string
	Dirs    Dirs
	History History
}

// page is one parsed vault page.
type page struct {
	path  string
	front map[string]any
	body  string
}

// owner is a subject whose closing items can carry an approval.
type owner struct {
	name    string
	kind    string
	page    page
	changed map[string]bool
}

// Decide answers one request. Candidates are judged in the given order, and an item
// approved for one row counts as covered for the next.
func (d Decider) Decide(ctx context.Context, request Request) Decision {
	decision := Decision{Approve: []Approval{}, Refused: []Refusal{}, Confirm: []Confirmation{}}
	owners := map[string]*owner{}
	taken := map[string]bool{}
	room := 0
	if request.Capacity.Live != nil && request.Capacity.Soft != nil {
		room = *request.Capacity.Soft - *request.Capacity.Live
	}
	confirm := map[string]int{}
	for _, candidate := range request.Candidates {
		subject, item, reason := d.judge(ctx, request, candidate, owners)
		if reason == "" && taken[subject.name+"\x00"+item.key] {
			reason = ReasonCovered
		}
		if reason == "" && room <= 0 {
			reason = ReasonNoCapacity
		}
		if reason == ReasonUnconfirmed {
			if _, seen := confirm[subject.name]; !seen {
				confirm[subject.name] = len(decision.Confirm)
				decision.Confirm = append(decision.Confirm, Confirmation{
					Subject: subject.name, Kind: subject.kind, Items: subject.changedItems(),
				})
			}
		}
		if reason != "" {
			decision.Refused = append(decision.Refused, Refusal{Name: candidate.Name, Reason: reason})
			continue
		}
		room--
		taken[subject.name+"\x00"+item.key] = true
		decision.Approve = append(decision.Approve, Approval{
			Name: candidate.Name, Kind: candidate.Kind,
			ApprovedFor: subject.name, ApprovedForItem: item.label(),
		})
	}
	return decision
}

// judge applies every rule that does not depend on the other candidates.
func (d Decider) judge(
	ctx context.Context,
	request Request,
	candidate Candidate,
	owners map[string]*owner,
) (*owner, box, string) {
	if candidate.Kind != "task" && candidate.Kind != "goal" {
		return nil, box{}, ReasonKind
	}
	if candidate.Kind == "goal" && request.Tier != TierTopic {
		return nil, box{}, ReasonTier
	}
	row, ok := d.readPage(candidate.Kind, candidate.Name)
	if !ok {
		return nil, box{}, ReasonUnreadable
	}
	if text(row.front["phase"]) != "todo" {
		return nil, box{}, ReasonNotTodo
	}
	if operatorFlagged(row.front) {
		return nil, box{}, ReasonFlagged
	}
	if candidate.Door != "two-way" {
		return nil, box{}, ReasonOneWay
	}
	if strings.TrimSpace(candidate.DoorReason) == "" {
		return nil, box{}, ReasonDoorReason
	}
	subject, reason := d.resolveOwner(ctx, request, candidate, row, owners)
	if reason != "" {
		return nil, box{}, reason
	}
	key := normalise(candidate.Item)
	if key == "" {
		return subject, box{}, ReasonNoItem
	}
	var item box
	for _, open := range subject.openItems() {
		if open.key == key {
			item = open
		}
	}
	if item.key == "" {
		return subject, box{}, ReasonItemNotOpen
	}
	if candidate.CoveredBy == nil {
		return subject, item, ReasonCoverageUnknown
	}
	if strings.TrimSpace(*candidate.CoveredBy) != "" {
		return subject, item, ReasonCovered
	}
	if subject.changed[item.key] {
		return subject, item, ReasonUnconfirmed
	}
	return subject, item, ""
}

// resolveOwner finds the page whose item the row claims to close, and proves the row and
// that page belong to the manager's subject.
func (d Decider) resolveOwner(
	ctx context.Context,
	request Request,
	candidate Candidate,
	row page,
	owners map[string]*owner,
) (*owner, string) {
	name, kind := request.Subject, string(request.Tier)
	nested := candidate.Owner != "" && candidate.Owner != request.Subject
	if nested {
		if request.Tier != TierTopic || candidate.Kind != "task" {
			return nil, ReasonOtherSubject
		}
		name, kind = candidate.Owner, "goal"
	}
	if !links(row.front, kind+"s", name) {
		return nil, ReasonOtherSubject
	}
	subject, seen := owners[kind+"/"+name]
	if !seen {
		subject = d.loadOwner(ctx, kind, name)
		owners[kind+"/"+name] = subject
	}
	if subject == nil {
		return nil, ReasonUnreadable
	}
	if nested && !links(subject.page.front, "topics", request.Subject) {
		return nil, ReasonOtherSubject
	}
	if nested && !d.active("topic", request.Subject) {
		return nil, ReasonSubjectNotActive
	}
	if !inExecution(subject.page.front) {
		return nil, ReasonSubjectNotActive
	}
	return subject, ""
}

// active reports whether a page exists and is in execution.
func (d Decider) active(kind, name string) bool {
	subject, ok := d.readPage(kind, name)
	return ok && inExecution(subject.front)
}

// loadOwner reads a subject and marks which of its open items changed since the baseline.
// Without a readable baseline every item counts as changed.
func (d Decider) loadOwner(ctx context.Context, kind, name string) *owner {
	subject, ok := d.readPage(kind, name)
	if !ok {
		return nil
	}
	result := &owner{name: name, kind: kind, page: subject, changed: map[string]bool{}}
	approved := map[string]bool{}
	if since, found := baseline(subject.front); found {
		if old, err := d.History.TextSince(ctx, subject.path, since); err == nil {
			if _, body, ok := split(old); ok {
				for _, item := range boxes(kind, body) {
					approved[item.key] = true
				}
			}
		}
	}
	for _, item := range result.openItems() {
		if !approved[item.key] {
			result.changed[item.key] = true
		}
	}
	return result
}

func (o *owner) openItems() []box {
	var open []box
	for _, item := range boxes(o.kind, o.page.body) {
		if item.open {
			open = append(open, item)
		}
	}
	return open
}

func (o *owner) changedItems() []string {
	items := []string{}
	for _, item := range o.openItems() {
		if o.changed[item.key] {
			items = append(items, item.text)
		}
	}
	return items
}

// readPage reads one page by kind and name. A name that is not a plain file name is
// refused, so a candidate cannot point outside its directory.
func (d Decider) readPage(kind, name string) (page, bool) {
	dir := map[string]string{"task": d.Dirs.Tasks, "goal": d.Dirs.Goals, "topic": d.Dirs.Topics}[kind]
	if dir == "" || name == "" || name != filepath.Base(name) || strings.HasPrefix(name, ".") {
		return page{}, false
	}
	path := filepath.Join(dir, name+".md")
	content, err := os.ReadFile(filepath.Join(d.Root, path)) // #nosec G304 -- name is a plain base name
	if err != nil {
		return page{}, false
	}
	front, body, ok := split(string(content))
	if !ok {
		return page{}, false
	}
	return page{path: path, front: front, body: body}, true
}

// split separates a page into parsed frontmatter and body.
func split(content string) (map[string]any, string, bool) {
	content = strings.ReplaceAll(content, "\r\n", "\n")
	if !strings.HasPrefix(content, "---\n") {
		return nil, "", false
	}
	head, body, found := strings.Cut(content[len("---\n"):], "\n---\n")
	if !found {
		return nil, "", false
	}
	front := map[string]any{}
	if err := yaml.Unmarshal([]byte(head), &front); err != nil {
		return nil, "", false
	}
	return front, body, true
}

// box is one checkbox of a closing section.
type box struct {
	open bool
	text string
	key  string
}

var (
	boxLine  = regexp.MustCompile(`^[-*+] \[(.)\]\s+(.*)$`)
	boxLabel = regexp.MustCompile(`^\W*((?:SC|DoD|G)\s*\d+[a-z]?)\b`)
	wikilink = regexp.MustCompile(`\[\[([^\]|#]+)`)
)

// maxItemLabel bounds the item text written to frontmatter when the item has no label.
const maxItemLabel = 120

// label is the short name recorded with an approval: `SC3`, else the item's first words.
func (b box) label() string {
	if match := boxLabel.FindStringSubmatch(b.text); match != nil {
		return match[1]
	}
	runes := []rune(b.text)
	if len(runes) > maxItemLabel {
		return string(runes[:maxItemLabel])
	}
	return b.text
}

// boxes returns the checkboxes of a page's closing sections: Success Criteria plus
// Definition of Done on a goal, plus Completion Gate on a topic. Indented lines below a
// box belong to it, so a change there counts as a change of the item.
func boxes(kind, body string) []box {
	sections := map[string]bool{"# Success Criteria": true}
	if kind == "topic" {
		sections["# Completion Gate"] = true
	} else {
		sections["# Definition of Done"] = true
	}
	var result []box
	inside, fenced, current := false, false, false
	for _, line := range strings.Split(body, "\n") {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "```") || strings.HasPrefix(trimmed, "~~~") {
			fenced = !fenced
		}
		if !fenced && strings.HasPrefix(line, "# ") {
			inside, current = sections[strings.TrimRight(line, " \t")], false
			continue
		}
		if !inside {
			continue
		}
		if match := boxLine.FindStringSubmatch(line); match != nil && !fenced {
			result = append(result, box{open: match[1] != "x" && match[1] != "X", text: match[2]})
			current = true
			continue
		}
		if current && trimmed != "" && (line[0] == ' ' || line[0] == '\t' || fenced) {
			result[len(result)-1].text += " " + trimmed
			continue
		}
		if trimmed != "" {
			current = false
		}
	}
	for index := range result {
		result[index].key = normalise(result[index].text)
	}
	return result
}

// normalise folds whitespace only: any wording change is a change.
func normalise(value string) string {
	return strings.Join(strings.Fields(value), " ")
}

// baseline is the later of the operator's approval and the operator's confirmation of
// changed criteria. An approval or confirmation by anyone else is not a baseline.
func baseline(front map[string]any) (time.Time, bool) {
	var latest time.Time
	for _, pair := range [][2]string{
		{"approved_at", "approved_by"}, {"criteria_confirmed_at", "criteria_confirmed_by"},
	} {
		if text(front[pair[1]]) != "operator" && !(pair[0] == "approved_at" && managerApproved(front)) {
			continue
		}
		if at, ok := moment(front[pair[0]]); ok && at.After(latest) {
			latest = at
		}
	}
	return latest, !latest.IsZero()
}

// managerApproved reports a goal its topic manager approved under this package's rule:
// it carries the subject and the item it was approved for.
func managerApproved(front map[string]any) bool {
	return text(front["approved_by"]) == "manager" &&
		text(front["approved_for"]) != "" && text(front["approved_for_item"]) != ""
}

func inExecution(front map[string]any) bool {
	return text(front["status"]) == "in_progress" && text(front["phase"]) == "execution"
}

func operatorFlagged(front map[string]any) bool {
	by := text(front["flag_set_by"])
	return text(front["flag"]) == "true" && (by == "operator" || by == "legacy")
}

// links reports whether a frontmatter list names a page.
func links(front map[string]any, key, name string) bool {
	entries, ok := front[key].([]any)
	if !ok {
		return false
	}
	for _, entry := range entries {
		match := wikilink.FindStringSubmatch(text(entry))
		if match != nil && strings.TrimSpace(match[1]) == name {
			return true
		}
	}
	return false
}

func text(value any) string {
	switch typed := value.(type) {
	case string:
		return strings.TrimSpace(typed)
	case bool:
		if typed {
			return "true"
		}
		return "false"
	default:
		return ""
	}
}

func moment(value any) (time.Time, bool) {
	switch typed := value.(type) {
	case time.Time:
		return typed, true
	case string:
		at, err := time.Parse(time.RFC3339Nano, strings.TrimSpace(typed))
		return at, err == nil
	default:
		return time.Time{}, false
	}
}
