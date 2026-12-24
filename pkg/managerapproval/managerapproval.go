// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

// Package managerapproval decides which `phase: todo` rows a manager may approve.
//
// A goal manager may approve a task, and a topic manager a goal or a task, when the row
// closes a named, still-open closing item of the manager's own subject (operator,
// 2026-12-24). Everything the vault can answer is read here and never taken from the
// caller: the row's phase and membership, the subject's phase, whether the item is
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
	"crypto/sha256"
	"encoding/hex"
	"regexp"
	"strings"
	"time"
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
// facts are read from the vault.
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

// Confirmation is the one card a subject with changed items needs. Hashes is parallel to
// Items: the token the operator's confirmation records for each item.
type Confirmation struct {
	Subject string   `json:"subject"`
	Kind    string   `json:"kind"`
	Items   []string `json:"items"`
	Hashes  []string `json:"hashes"`
	// Key names this exact list of items: the card is posted and found again under it.
	Key string `json:"key"`
	// Record is the complete criteria_confirmed_items value to write once the operator
	// confirmed: the earlier confirmations that still match an item, plus Hashes.
	Record string `json:"record"`
}

// Decision is the answer for one round.
type Decision struct {
	Approve []Approval     `json:"approve"`
	Refused []Refusal      `json:"refused"`
	Confirm []Confirmation `json:"confirm"`
}

// Page is one vault page as the decision needs it.
type Page struct {
	// Path is the page's vault-relative path, for its history.
	Path   string
	Status string
	Phase  string
	// OperatorFlagged is true for a flag the operator set, which is itself an approval.
	OperatorFlagged bool
	Goals           []string
	Topics          []string
	// Members is a topic's declared goals, from its `## Goals` section.
	Members         []string
	ApprovedAt      string
	ApprovedBy      string
	ApprovedFor     string
	ApprovedForItem string
	// ConfirmedItems are the item hashes the operator confirmed for this subject. A
	// confirmed item stays approved until its text changes, which changes its hash.
	ConfirmedItems []string
	Body           string
}

// Pages reads a page by kind and title. found is false when there is no such page.
type Pages interface {
	Page(ctx context.Context, kind, title string) (page Page, found bool, err error)
}

// History returns a page's text on both sides of a time: at the last revision committed
// before it, and at the first one committed at or after it.
type History interface {
	TextsAround(ctx context.Context, path string, at time.Time) (before, after string, err error)
}

// Decider answers approval requests for one vault.
type Decider struct {
	Pages   Pages
	History History
}

// owner is a subject whose closing items can carry an approval.
type owner struct {
	name    string
	kind    string
	page    Page
	changed map[string]bool
}

// Decide answers one request. Candidates are judged in the given order, and an item
// approved for one row counts as covered for the next.
func (d Decider) Decide(ctx context.Context, request Request) Decision {
	decision := Decision{Approve: []Approval{}, Refused: []Refusal{}, Confirm: []Confirmation{}}
	owners := map[string]*owner{}
	taken := map[string]bool{}
	approved := map[string]bool{}
	room := 0
	if request.Capacity.Live != nil && request.Capacity.Soft != nil {
		room = *request.Capacity.Soft - *request.Capacity.Live
	}
	confirm := map[string]int{}
	for _, candidate := range request.Candidates {
		subject, item, reason := d.judge(ctx, request, candidate, owners)
		if reason == "" && approved[candidate.Kind+"/"+candidate.Name] {
			reason = ReasonNotTodo // approved above, so it has left the inbox
		}
		if reason == "" && taken[subject.name+"\x00"+item.key] {
			reason = ReasonCovered
		}
		if reason == "" && room <= 0 {
			reason = ReasonNoCapacity
		}
		if reason == ReasonUnconfirmed {
			if _, seen := confirm[subject.name]; !seen {
				confirm[subject.name] = len(decision.Confirm)
				hashes := subject.changedHashes()
				decision.Confirm = append(decision.Confirm, Confirmation{
					Subject: subject.name, Kind: subject.kind,
					Items: subject.changedItems(), Hashes: hashes,
					Key: itemHash(strings.Join(hashes, ",")), Record: subject.confirmationRecord(),
				})
			}
		}
		if reason != "" {
			decision.Refused = append(decision.Refused, Refusal{Name: candidate.Name, Reason: reason})
			continue
		}
		room--
		approved[candidate.Kind+"/"+candidate.Name] = true
		taken[subject.name+"\x00"+item.key] = true
		decision.Approve = append(decision.Approve, Approval{
			Name: candidate.Name, Kind: candidate.Kind,
			ApprovedFor: subject.name, ApprovedForItem: item.label(),
		})
	}
	return decision
}

// inboxStatus are the statuses a row can wait for approval in. A held, aborted, completed
// or backlog row keeps its phase, so the phase alone does not put it in the inbox.
var inboxStatus = map[string]bool{"next": true, "todo": true, "in_progress": true}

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
	row, ok := d.readPage(ctx, candidate.Kind, candidate.Name)
	if !ok {
		return nil, box{}, ReasonUnreadable
	}
	if row.Phase != "todo" || !inboxStatus[row.Status] {
		return nil, box{}, ReasonNotTodo
	}
	if row.OperatorFlagged {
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
	row Page,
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
	if kind == "topic" && candidate.Kind == "goal" {
		if !d.goalInTopic(ctx, row, candidate.Name, request.Subject, owners) {
			return nil, ReasonOtherSubject
		}
	} else if !row.belongsTo(kind, name) {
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
	if nested && !d.goalInTopic(ctx, subject.page, name, request.Subject, owners) {
		return nil, ReasonOtherSubject
	}
	if nested && !d.active(ctx, "topic", request.Subject) {
		return nil, ReasonSubjectNotActive
	}
	if !subject.page.inExecution() {
		return nil, ReasonSubjectNotActive
	}
	return subject, ""
}

// goalInTopic reports whether a topic declares a goal: in the goal's own `topics:`
// frontmatter, or in the topic's `## Goals` section, which is where most topics declare
// their members.
func (d Decider) goalInTopic(
	ctx context.Context, goal Page, goalName, topicName string, owners map[string]*owner,
) bool {
	if goal.belongsTo("topic", topicName) {
		return true
	}
	// Loaded like any other owner: a topic cached here is later reused as the subject
	// whose items carry approvals, so it needs its baseline and changed set.
	subject, seen := owners["topic/"+topicName]
	if !seen {
		subject = d.loadOwner(ctx, "topic", topicName)
		owners["topic/"+topicName] = subject
	}
	if subject == nil {
		return false
	}
	for _, member := range subject.page.Members {
		if member == goalName {
			return true
		}
	}
	return false
}

// active reports whether a page exists and is in execution.
func (d Decider) active(ctx context.Context, kind, name string) bool {
	subject, ok := d.readPage(ctx, kind, name)
	return ok && subject.inExecution()
}

// loadOwner reads a subject and marks which of its open items changed since the baseline.
// Without a readable baseline every item counts as changed.
func (d Decider) loadOwner(ctx context.Context, kind, name string) *owner {
	subject, ok := d.readPage(ctx, kind, name)
	if !ok {
		return nil
	}
	result := &owner{name: name, kind: kind, page: subject, changed: map[string]bool{}}
	confirmed := map[string]bool{}
	for _, token := range subject.ConfirmedItems {
		confirmed[token] = true
	}
	approved := map[string]bool{}
	if since, found := subject.baseline(); found {
		// Approved is what both revisions hold. The later one alone would also hold an edit
		// made after the approval and before the next sync commit.
		if before, after, err := d.History.TextsAround(ctx, subject.Path, since); err == nil {
			earlier := map[string]bool{}
			for _, item := range boxes(kind, before) {
				earlier[item.key] = true
			}
			for _, item := range boxes(kind, after) {
				approved[item.key] = earlier[item.key]
			}
		}
	}
	for _, item := range result.openItems() {
		if !approved[item.key] && !confirmed[item.hash] {
			result.changed[item.key] = true
		}
	}
	return result
}

func (o *owner) openItems() []box {
	var open []box
	for _, item := range boxes(o.kind, o.page.Body) {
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

func (o *owner) changedHashes() []string {
	hashes := []string{}
	for _, item := range o.openItems() {
		if o.changed[item.key] {
			hashes = append(hashes, item.hash)
		}
	}
	return hashes
}

// confirmationRecord keeps the earlier confirmations of items still on the page, so
// confirming one change never revokes another.
func (o *owner) confirmationRecord() string {
	present := map[string]bool{}
	for _, item := range boxes(o.kind, o.page.Body) {
		present[item.hash] = true
	}
	tokens, seen := []string{}, map[string]bool{}
	for _, token := range append(append([]string{}, o.page.ConfirmedItems...), o.changedHashes()...) {
		if present[token] && !seen[token] {
			seen[token] = true
			tokens = append(tokens, token)
		}
	}
	return strings.Join(tokens, ",")
}

// readPage reads one page. An unreadable page and a missing one are the same answer here:
// nothing can be proven about it, so nothing is approved.
func (d Decider) readPage(ctx context.Context, kind, name string) (Page, bool) {
	if name == "" {
		return Page{}, false
	}
	page, found, err := d.Pages.Page(ctx, kind, name)
	return page, found && err == nil
}

// box is one checkbox of a closing section.
type box struct {
	open bool
	text string
	key  string
	hash string
}

var (
	boxLine  = regexp.MustCompile(`^[-*+] \[(.)\]\s+(.*)$`)
	boxLabel = regexp.MustCompile(`^\W*((?:SC|DoD|G)\s*\d+[a-z]?)\b`)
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

// boxes returns the checkboxes of a page's closing sections, from its body or its full
// text: Success Criteria plus
// Definition of Done on a goal, plus Completion Gate on a topic. The lines below a box
// belong to it (indented, or directly following), so a change there counts as a change of
// the item.
func boxes(kind, body string) []box {
	sections := map[string]bool{"# Success Criteria": true}
	if kind == "topic" {
		sections["# Completion Gate"] = true
	} else {
		sections["# Definition of Done"] = true
	}
	var result []box
	var code fence
	comment := ""
	inside, current, blank := false, false, false
	for _, line := range strings.Split(body, "\n") {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" {
			blank = true
			continue
		}
		indented := line[0] == ' ' || line[0] == '\t'
		if comment != "" {
			// Hidden text holds no item. A heading in it, or one an unclosed comment
			// swallowed, ends the section as in a fence.
			comment = openComment(line, comment)
			inside = inside && !strings.HasPrefix(line, "# ")
			current = current && indented
			if current {
				result[len(result)-1].text += " " + trimmed
			}
			blank = false
			continue
		}
		if code.inItem && !indented {
			code = fence{} // the list item ended, and an unclosed fence ends with it
		}
		wasFenced := code.marker != ""
		code = code.next(line, current && indented)
		fenced := wasFenced || code.marker != ""
		if !fenced {
			comment = openComment(line, "")
		}
		if strings.HasPrefix(line, "# ") {
			if !fenced {
				inside, current, blank = sections[strings.TrimRight(line, " \t")], false, false
				continue
			}
			// A code comment, or a heading an unclosed fence swallowed. The two cannot be
			// told apart, so no later box counts until the next heading outside a fence.
			inside = false
		}
		if match := boxLine.FindStringSubmatch(line); inside && match != nil && !fenced {
			result = append(result, box{open: match[1] == " " || match[1] == "/", text: match[2]})
			current, blank = true, false
			continue
		}
		lazy := !blank && !blockStart.MatchString(line)
		current = current && (indented || fenced || lazy)
		if current {
			result[len(result)-1].text += " " + trimmed
		}
		blank = false
	}
	for index := range result {
		result[index].key = normalise(result[index].text)
		result[index].hash = itemHash(result[index].key)
	}
	return result
}

// blockStart is a line that starts a block of its own, never the rest of a paragraph.
var blockStart = regexp.MustCompile(`^(?:(?:[-*+]|\d+[.)]|#{1,6})\s|<!--|%%)`)

// openComment returns the closing marker of the comment still open at the end of the
// line, or "" when none is. closing is the one open at its start.
func openComment(line, closing string) string {
	for {
		if closing != "" {
			_, rest, found := strings.Cut(line, closing)
			if !found {
				return closing
			}
			line, closing = rest, ""
		}
		html, note := strings.Index(line, "<!--"), strings.Index(line, "%%")
		switch {
		case html < 0 && note < 0:
			return ""
		case note < 0 || (html >= 0 && html < note):
			line, closing = line[html+len("<!--"):], "-->"
		default:
			line, closing = line[note+len("%%"):], "%%"
		}
	}
}

// fenceLine is a code fence: its marker run, and what follows it.
var fenceLine = regexp.MustCompile("^\\s*(`{3,}|~{3,})(.*)$")

// fence is the open code fence at a line; the zero value is none.
type fence struct {
	marker string
	inItem bool
}

// next returns the state after the line. Only a run of the same character, at least as
// long and with nothing after it, closes a fence.
func (f fence) next(line string, inItem bool) fence {
	match := fenceLine.FindStringSubmatch(line)
	if match == nil {
		return f
	}
	marker, rest := match[1], match[2]
	if f.marker != "" {
		if strings.HasPrefix(marker, f.marker) && strings.TrimSpace(rest) == "" {
			return fence{}
		}
		return f
	}
	if marker[0] == '`' && strings.Contains(rest, "`") {
		return f // inline code, not a fence
	}
	return fence{marker: marker, inItem: inItem}
}

// itemHash is the token an operator confirmation records for one item: the first 12 hex
// characters of the SHA-256 of its normalised text. Content, not a timestamp: a commit
// that batches other edits cannot bless an item the operator never saw, and any wording
// change produces a new hash that needs a new confirmation.
func itemHash(key string) string {
	sum := sha256.Sum256([]byte(key))
	return hex.EncodeToString(sum[:])[:12]
}

// normalise folds whitespace only: any wording change is a change.
func normalise(value string) string {
	return strings.Join(strings.Fields(value), " ")
}

// baseline is the time the subject was approved. An approval counts when the operator gave
// it, or when a topic manager approved the goal under this package's rule and recorded
// what for. Changed items the operator later confirmed are matched by content instead
// (ConfirmedItems), never by a timestamp.
func (p Page) baseline() (time.Time, bool) {
	byManager := p.ApprovedBy == "manager" && p.ApprovedFor != "" && p.ApprovedForItem != ""
	if p.ApprovedBy != "operator" && !byManager {
		return time.Time{}, false
	}
	latest := later(time.Time{}, p.ApprovedAt)
	return latest, !latest.IsZero()
}

// timeLayouts are the spellings a vault page's timestamp arrives in: RFC 3339 as the
// record endpoint serves it, and the offsets without a colon that a shell `date` writes.
var timeLayouts = []string{
	time.RFC3339Nano,
	"2006-01-02T15:04:05-0700",
	"2006-01-02 15:04:05.999999999 -0700 MST",
	"2006-01-02 15:04:05 -0700 MST",
	"2006-01-02 15:04:05-0700",
	"2006-01-02T15:04:05Z0700",
}

// later returns the parsed time when it is after latest, else latest. An unparseable value
// moves nothing, so a timestamp this cannot read never becomes a baseline.
func later(latest time.Time, value string) time.Time {
	for _, layout := range timeLayouts {
		at, err := time.Parse(layout, strings.TrimSpace(value))
		if err == nil {
			if at.After(latest) {
				return at
			}
			return latest
		}
	}
	return latest
}

func (p Page) inExecution() bool {
	return p.Status == "in_progress" && p.Phase == "execution"
}

// belongsTo reports whether the page names a goal or topic as its parent.
func (p Page) belongsTo(kind, name string) bool {
	parents := p.Goals
	if kind == "topic" {
		parents = p.Topics
	}
	for _, parent := range parents {
		if parent == name {
			return true
		}
	}
	return false
}
