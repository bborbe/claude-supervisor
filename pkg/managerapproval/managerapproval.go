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
// it changed. An item whose text differs from the baseline revision carries no approval: its
// rows stay with the operator.
//
// Every unreadable or missing fact refuses the row. A refused row stays at `phase: todo`.
package managerapproval

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/bborbe/errors"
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
	ReasonOneWay = "one-way-step"
	// ReasonStepNotMarked is a one-way step the task page does not mark for its own answer.
	ReasonStepNotMarked    = "one-way-step-not-marked"
	ReasonDoorReason       = "door-reason-missing"
	ReasonNoItem           = "no-item-named"
	ReasonItemNotOpen      = "item-not-open-on-subject"
	ReasonOtherSubject     = "belongs-to-another-subject"
	ReasonSubjectNotActive = "subject-not-in-execution"
	ReasonCovered          = "item-already-covered"
	ReasonCoverageUnknown  = "coverage-not-stated"
	// ReasonNoApproval is a subject without a recorded approval to compare its items with.
	ReasonNoApproval = "subject-approval-not-recorded"
	// ReasonOperatorAnswered is a row the operator already answered a card about.
	ReasonOperatorAnswered = "operator-answered"
	ReasonAnswerUnreadable = "operator-answer-unreadable"
	ReasonItemChanged      = "item-changed-since-approval"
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
	// OneWaySteps are the task's one-way steps, each copied from its open `# Tasks` line.
	// Every one must carry the production-touching marker on the page: the approval covers
	// the task, and a marked step still waits for an answer on its own card.
	OneWaySteps []string `json:"one_way_steps"`
	// CoveredBy names the open row, approved or running, that already covers the item,
	// or is empty for none. Absent is not "none": it refuses the row.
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
	// Card is the answered approval card, on ReasonOperatorAnswered.
	Card string `json:"card,omitempty"`
}

// Confirmation states: what the manager does with one confirmation entry.
const (
	// ConfirmPost means no live card names this list: post one and store its id.
	ConfirmPost = "post"
	// ConfirmWaiting means the stored card is still open: write nothing.
	ConfirmWaiting = "waiting"
	// ConfirmConfirmed means the operator chose `confirm`: write Record.
	ConfirmConfirmed = "confirmed"
	// ConfirmDeclined means the operator chose another option, dismissed or hid the
	// card: write Key to criteria_declined_key.
	ConfirmDeclined = "declined"
)

// ConfirmOption is the card option that confirms the listed items; any other answer is
// not a confirmation.
const ConfirmOption = "confirm"

// Confirmation is the one card a subject with changed items needs. Hashes is parallel to
// Items: the token the operator's confirmation records for each item.
type Confirmation struct {
	Subject string   `json:"subject"`
	Kind    string   `json:"kind"`
	Items   []string `json:"items"`
	Hashes  []string `json:"hashes"`
	// Key names this kind, subject and exact list of items: the card is posted and found
	// again under it.
	Key string `json:"key"`
	// DedupKey is what `attention-ask post` takes for this card.
	DedupKey string `json:"dedup_key"`
	// State is what to do next: post, waiting, confirmed or declined.
	State string `json:"state"`
	// Card is the store item id of the card this state was read from, when there is one.
	Card string `json:"card,omitempty"`
	// Append is the value to give `criteria_confirm_card` on `post`, before the new card's
	// item id: the earlier entries kept, then `<key>:<hashes>:`. Append the ITEM_ID the
	// post printed and write the whole value.
	Append string `json:"append,omitempty"`
	// Record is the complete criteria_confirmed_items value to write once the operator
	// confirmed: the earlier confirmations that still match an item, plus Hashes.
	Record string `json:"record,omitempty"`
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
	// Members is a topic's declared goals and direct tasks, from its `## Goals` section.
	Members         []string
	ApprovedAt      string
	ApprovedBy      string
	ApprovedFor     string
	ApprovedForItem string
	// ConfirmedItems are the item hashes the operator confirmed for this subject. A
	// confirmed item stays approved until its text changes, which changes its hash.
	ConfirmedItems []string
	// ConfirmCard is `<key>:<item id>` of the last confirmation card posted for this
	// subject, so an answer given between two rounds is read in the next one.
	ConfirmCard string
	// DeclinedKey is the key of a confirmation list the operator turned down.
	DeclinedKey string
	Body        string
}

// Pages reads a page by kind and title. found is false when there is no such page.
type Pages interface {
	Page(ctx context.Context, kind, title string) (page Page, found bool, err error)
	// Started returns the open pages below a subject that have left the approval inbox.
	Started(ctx context.Context, subjectKind, subject string, members []string) ([]Page, error)
}

// History returns a page's text on both sides of a time: at the last revision committed
// before it, and at the first one committed at or after it.
type History interface {
	TextsAround(ctx context.Context, path string, at time.Time) (before, after string, err error)
}

// Answers returns an approval card that named a row and was already answered, or "".
type Answers interface {
	OperatorAnswered(ctx context.Context, row string) (card string, err error)
}

// Card is what the store says about one confirmation card.
type Card struct {
	// Answered is the operator's chosen option label. Empty while the card is open, when
	// the operator dismissed or hid it, and when a manager answered it.
	Answered string
	// ByManager is true when the answer is not the operator's own: a manager answered the
	// card, or the record carries no positive operator attribution. It is never a
	// confirmation, and the card is asked again.
	ByManager bool
	// Declined is true when the operator dismissed the card or it was hidden.
	Declined bool
	// Expired is true when the card ended without an operator answer: its deadline
	// passed, or it was closed with no answer. It is asked again.
	Expired bool
	// DedupKey is the card's dedup key as the store holds it (`criteria-confirm:<key>`).
	// It binds an answer to the exact item list the card asked about, so a confirmed
	// list can be checked against the card the operator actually answered.
	DedupKey string
}

// Cards reads the confirmation card a subject stored.
type Cards interface {
	// Card reads the card by its store item id. found is false when the store no longer
	// holds it, which for an unanswered card means it expired.
	Card(ctx context.Context, itemID string) (card Card, found bool, err error)
}

// Decider answers approval requests for one vault.
type Decider struct {
	Pages   Pages
	History History
	Answers Answers
	// Cards reads the confirmation card a subject stored. Nil reads as no card stored.
	Cards Cards
}

// owner is a subject whose closing items can carry an approval.
type owner struct {
	name    string
	kind    string
	page    Page
	changed map[string]bool
	// verified holds the confirmed hashes re-checked against the operator-answered cards;
	// the page's criteria_confirmed_items alone is manager-writable and never trusted.
	verified map[string]bool
	// covered holds the items a started page was already approved for; nil until read.
	covered map[string]bool
}

// Decide answers one request. Candidates are judged in the given order, and an item
// approved for one row counts as covered for the next.
func (d Decider) Decide(ctx context.Context, request Request) Decision {
	decision := Decision{Approve: []Approval{}, Refused: []Refusal{}, Confirm: []Confirmation{}}
	owners := map[string]*owner{}
	taken := map[string]bool{}
	approved := map[string]bool{}
	confirm := map[string]bool{}
	room := 0
	if request.Capacity.Live != nil && request.Capacity.Soft != nil {
		room = *request.Capacity.Soft - *request.Capacity.Live
	}
	for _, candidate := range request.Candidates {
		subject, item, reason := d.judge(ctx, request, candidate, owners)
		if entry, ok := d.confirmEntry(ctx, subject, reason, confirm); ok {
			decision.Confirm = append(decision.Confirm, entry)
		}
		if reason == "" && approved[candidate.Kind+"/"+candidate.Name] {
			reason = ReasonNotTodo // approved above, so it has left the inbox
		}
		if reason == "" && taken[subject.name+"\x00"+item.key] {
			reason = ReasonCovered
		}
		if reason == "" && room <= 0 {
			reason = ReasonNoCapacity
		}
		if reason != "" {
			decision.Refused = append(decision.Refused, Refusal{Name: candidate.Name, Reason: reason, Card: item.card})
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

// confirmEntry returns the subject's confirmation once per round, for a refusal that means
// the item's text is not the approved text.
func (d Decider) confirmEntry(
	ctx context.Context, subject *owner, reason string, seen map[string]bool,
) (Confirmation, bool) {
	if subject == nil || (reason != ReasonItemChanged && reason != ReasonNoApproval) {
		return Confirmation{}, false
	}
	key := subject.kind + "/" + subject.name
	if seen[key] {
		return Confirmation{}, false
	}
	seen[key] = true
	return d.confirmation(ctx, subject)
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
	if reason := doorReason(candidate, row); reason != "" {
		return nil, box{}, reason
	}
	if strings.TrimSpace(candidate.DoorReason) == "" {
		return nil, box{}, ReasonDoorReason
	}
	subject, reason := d.resolveOwner(ctx, request, candidate, row, owners)
	if reason != "" {
		return nil, box{}, reason
	}
	item, reason := subject.matchItem(candidate.Item)
	if reason != "" {
		return subject, item, reason
	}
	if candidate.CoveredBy == nil {
		return subject, item, ReasonCoverageUnknown
	}
	if strings.TrimSpace(*candidate.CoveredBy) != "" {
		return subject, item, ReasonCovered
	}
	if reason := subject.changedReason(item); reason != "" {
		return subject, item, reason
	}
	covered, err := d.coveredItems(ctx, subject)
	if err != nil {
		return subject, item, ReasonCoverageUnknown
	}
	if covered[normalise(item.label())] {
		return subject, item, ReasonCovered
	}
	card, err := d.Answers.OperatorAnswered(ctx, candidate.Name)
	if err != nil {
		return subject, item, ReasonAnswerUnreadable
	}
	if card != "" {
		item.card = card
		return subject, item, ReasonOperatorAnswered
	}
	return subject, item, ""
}

const (
	doorTwoWay     = "two-way"
	doorOneWaySelf = "one-way-self-contained"
)

// openTaskLine matches an open checkbox and captures its text.
var openTaskLine = regexp.MustCompile(`^\s*[-*] \[[ /]\]\s+(.+)$`)

// markedStep matches the production-touching marker in leading position. Anywhere else on
// the line the word is prose, not a marker.
var markedStep = regexp.MustCompile(`(?i)^(\*\*)?(⚠️\s*)?(\*\*)?production-touching\b`)

// doorReason refuses a candidate whose one-way part would not get its own answer. A two-way
// row passes. A task with self-contained one-way steps passes when it names them and its
// page marks each one. An unsure or wide door, and any one-way goal, stays with the operator.
func doorReason(candidate Candidate, row Page) string {
	if candidate.Door == doorTwoWay {
		return ""
	}
	if candidate.Door != doorOneWaySelf || candidate.Kind != "task" {
		return ReasonOneWay
	}
	if len(candidate.OneWaySteps) == 0 {
		return ReasonStepNotMarked
	}
	marked := markedSteps(row.Body)
	for _, step := range candidate.OneWaySteps {
		if match := openTaskLine.FindStringSubmatch(step); match != nil {
			step = match[1] // copied with its checkbox
		}
		if !marked[strings.Join(strings.Fields(step), " ")] {
			return ReasonStepNotMarked
		}
	}
	return ""
}

// markedSteps are the open lines under `# Tasks` that carry the marker.
func markedSteps(body string) map[string]bool {
	result := map[string]bool{}
	inTasks := false
	for _, line := range strings.Split(body, "\n") {
		if strings.HasPrefix(line, "# ") {
			inTasks = strings.TrimSpace(line) == "# Tasks"
			continue
		}
		match := openTaskLine.FindStringSubmatch(line)
		if !inTasks || match == nil || !markedStep.MatchString(match[1]) {
			continue
		}
		result[strings.Join(strings.Fields(match[1]), " ")] = true
	}
	return result
}

// coveredItems are the items a manager already approved a page for that is not closed yet.
// The caller's covered_by names running work; a row approved in an earlier round and not
// opened since is running nowhere, and only its record shows it.
func (d Decider) coveredItems(ctx context.Context, subject *owner) (map[string]bool, error) {
	if subject.covered != nil {
		return subject.covered, nil
	}
	started, err := d.Pages.Started(ctx, subject.kind, subject.name, subject.page.Members)
	if err != nil {
		return nil, errors.Wrapf(ctx, err, "read started pages of %s", subject.name)
	}
	subject.covered = map[string]bool{}
	for _, page := range started {
		if page.ApprovedFor == subject.name && page.ApprovedForItem != "" {
			subject.covered[normalise(page.ApprovedForItem)] = true
		}
	}
	return subject.covered, nil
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
	if kind == "topic" {
		if !d.inTopic(ctx, row, candidate.Name, request.Subject, owners) {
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
	if nested && !d.inTopic(ctx, subject.page, name, request.Subject, owners) {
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

// inTopic reports whether a topic declares a goal or a task: in the row's own `topics:`
// frontmatter, or in the topic's `## Goals` section, which is where most topics declare
// their members.
func (d Decider) inTopic(
	ctx context.Context, row Page, rowName, topicName string, owners map[string]*owner,
) bool {
	if row.belongsTo("topic", topicName) {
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
		if member == rowName {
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
	approved := map[string]bool{}
	if since, found := subject.baseline(); found {
		// Approved is what both revisions hold. The later one alone would also hold an edit
		// made after the approval and before the next sync commit.
		if before, after, err := d.History.TextsAround(ctx, subject.Path, since); err == nil {
			earlier := map[string]bool{}
			for _, item := range boxes(kind, before) {
				earlier[item.key] = !item.dropped
			}
			for _, item := range boxes(kind, after) {
				approved[item.key] = earlier[item.key] && !item.dropped
			}
		}
	}
	confirmed := map[string]bool{}
	for _, token := range d.confirmedItems(ctx, kind, name, subject) {
		confirmed[token] = true
	}
	result.verified = confirmed
	for _, item := range result.openItems() {
		// A confirmation is by the item's text hash, never by a timestamp: the operator
		// confirmed exactly this text, and any rewording gives it a new hash.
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

// matchItem finds the subject's open closing item whose text the candidate names. An item
// copied with its checkbox still matches; a missing or closed item is refused.
func (o *owner) matchItem(named string) (box, string) {
	if match := boxLine.FindStringSubmatch(strings.TrimSpace(strings.ReplaceAll(named, "\n", " "))); match != nil {
		named = match[2] // copied with its checkbox
	}
	key := normalise(named)
	if key == "" {
		return box{}, ReasonNoItem
	}
	for _, open := range o.openItems() {
		if open.key == key {
			return open, ""
		}
	}
	return box{}, ReasonItemNotOpen
}

// changedReason is the refusal for an item whose text is not the approved text. An item
// the operator confirmed is not changed (loadOwner leaves it out), so it passes even when
// the subject has no approval baseline at all.
func (o *owner) changedReason(item box) string {
	if !o.changed[item.key] {
		return ""
	}
	if _, recorded := o.page.baseline(); !recorded {
		return ReasonNoApproval
	}
	return ReasonItemChanged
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
	return strings.Join(o.confirmationTokens(), ",")
}

// verifiedTokens are the page's confirmed hashes that re-checked against an
// operator-answered card.
func (o *owner) verifiedTokens() []string {
	tokens := []string{}
	for _, token := range o.page.ConfirmedItems {
		if o.verified[token] {
			tokens = append(tokens, token)
		}
	}
	return tokens
}

// confirmationTokens are the item hashes the operator will have confirmed once this list
// is confirmed: the earlier confirmations still on the page plus the changed hashes,
// sorted, so the same set always gives the same record and the same key.
func (o *owner) confirmationTokens() []string {
	present := map[string]bool{}
	for _, item := range boxes(o.kind, o.page.Body) {
		present[item.hash] = true
	}
	seen := map[string]bool{}
	tokens := []string{}
	for _, token := range append(o.verifiedTokens(), o.changedHashes()...) {
		if present[token] && !seen[token] {
			seen[token] = true
			tokens = append(tokens, token)
		}
	}
	sort.Strings(tokens)
	return tokens
}

// confirmedItems returns the item hashes the operator confirmed for this subject, after
// re-verifying them against the card the operator actually answered. The page's
// `criteria_confirmed_items` is manager-writable, so it is never trusted on its own: the
// tokens must hash to the stored key, and the stored card's dedup key must name that same
// key with an operator `confirm` answer on it. Anything else confirms nothing.
func (d Decider) confirmedItems(ctx context.Context, kind, name string, page Page) []string {
	if len(page.ConfirmedItems) == 0 || d.Cards == nil {
		return nil
	}
	wanted := map[string]bool{}
	for _, token := range page.ConfirmedItems {
		wanted[token] = true
	}
	trusted := map[string]bool{}
	for _, entry := range parseCardEntries(page.ConfirmCard) {
		for _, hash := range d.trustedHashes(ctx, kind, name, entry) {
			if wanted[hash] {
				trusted[hash] = true
			}
		}
	}
	result := []string{}
	for _, token := range page.ConfirmedItems {
		if trusted[token] {
			result = append(result, token)
		}
	}
	return result
}

// trustedHashes returns the hashes one stored entry confirms: the entry's hashes when its
// key hashes exactly them and the store says the operator answered that card `confirm`,
// with the card's dedup key naming the same key. Anything else confirms nothing.
func (d Decider) trustedHashes(ctx context.Context, kind, name string, entry cardEntry) []string {
	if !isCardID(entry.id) {
		return nil
	}
	hashes := append([]string{}, entry.hashes...)
	sort.Strings(hashes)
	if entry.key != confirmationKey(kind, name, hashes) {
		return nil
	}
	card, found, err := d.Cards.Card(ctx, entry.id)
	if err != nil || !found || card.ByManager || card.Expired || card.Answered != ConfirmOption {
		return nil
	}
	if card.DedupKey != "criteria-confirm:"+entry.key {
		return nil
	}
	return entry.hashes
}

// cardEntry is one stored confirmation card: the key of the item list it asked about, the
// store item id, and the item hashes that list held. Stored on the subject page as
// `<key>:<hashes>:<item id>` entries separated by `;` — the hashes come first so the
// step's `append` value is everything up to the item id the post printed.
type cardEntry struct {
	key    string
	id     string
	hashes []string
}

// parseCardEntries reads the stored entries. An entry that does not have all three parts
// is skipped: it confirms nothing.
func parseCardEntries(value string) []cardEntry {
	var entries []cardEntry
	for _, raw := range strings.Split(value, ";") {
		parts := strings.Split(strings.TrimSpace(raw), ":")
		if len(parts) != 3 || parts[0] == "" || parts[1] == "" || parts[2] == "" {
			continue
		}
		entries = append(entries, cardEntry{
			key: parts[0], id: parts[2], hashes: strings.Split(parts[1], ","),
		})
	}
	return entries
}

// replaceCardEntry is the stored value with this key's entry replaced (any earlier entry
// for the same key is dropped, so a re-posted card is the one the next round reads), up to
// the item id.
func replaceCardEntry(existing, key string, hashes []string) string {
	kept := []string{}
	for _, raw := range strings.Split(existing, ";") {
		raw = strings.TrimSpace(raw)
		if raw == "" || strings.HasPrefix(raw, key+":") {
			continue
		}
		kept = append(kept, raw)
	}
	entry := key + ":" + strings.Join(hashes, ",") + ":"
	if len(kept) == 0 {
		return entry
	}
	return strings.Join(kept, ";") + ";" + entry
}

// confirmation reports what the manager does about the subject's changed items: nothing
// when the operator declined exactly this list, else the one card the subject needs. The
// stored card is read here, not polled by the caller: only an operator answer counts, and
// a card that expired or was answered by a manager is asked again.
func (d Decider) confirmation(ctx context.Context, subject *owner) (Confirmation, bool) {
	hashes := subject.changedHashes()
	if len(hashes) == 0 {
		return Confirmation{}, false
	}
	// The key hashes the hashes sorted, so the same list gives the same key whatever order
	// the page lists the items in.
	keyHashes := append([]string{}, hashes...)
	sort.Strings(keyHashes)
	key := confirmationKey(subject.kind, subject.name, keyHashes)
	if subject.page.DeclinedKey == key {
		return Confirmation{}, false
	}
	entry := Confirmation{
		Subject: subject.name, Kind: subject.kind, Items: subject.changedItems(), Hashes: hashes,
		Key: key, DedupKey: "criteria-confirm:" + key, State: ConfirmPost,
	}
	entry.Append = replaceCardEntry(subject.page.ConfirmCard, key, hashes)
	var stored *cardEntry
	for _, candidate := range parseCardEntries(subject.page.ConfirmCard) {
		if candidate.key == key {
			stored = &candidate
			break
		}
	}
	if stored == nil || d.Cards == nil || !isCardID(stored.id) {
		// No card for this list yet, or a malformed stored id: post again rather than
		// wait on a read that can only fail.
		return entry, true
	}
	entry.Card = stored.id
	card, found, err := d.Cards.Card(ctx, stored.id)
	if err != nil {
		entry.State = ConfirmWaiting
		return entry, true
	}
	if !found {
		entry.Card = ""
		return entry, true // the store no longer holds it: it expired, ask again
	}
	switch {
	case card.ByManager || card.Expired:
		// Not the operator's answer, or no answer can arrive any more: ask again.
		entry.Card = ""
	case card.Answered == ConfirmOption && card.DedupKey == entry.DedupKey:
		entry.State = ConfirmConfirmed
		entry.Record = subject.confirmationRecord()
	case card.Answered == ConfirmOption:
		// A confirm answer on a card whose dedup key names another list is not this
		// list's confirmation, and never a decline: ask again.
		entry.Card = ""
	case card.Answered != "" || card.Declined:
		entry.State = ConfirmDeclined
	default:
		entry.State = ConfirmWaiting
	}
	return entry, true
}

// isCardID reports whether candidate has the shape the attention store mints for an item
// id: 32 lowercase hex characters.
func isCardID(candidate string) bool {
	if len(candidate) != 32 {
		return false
	}
	for _, char := range candidate {
		if !strings.ContainsRune("0123456789abcdef", char) {
			return false
		}
	}
	return true
}

// confirmationKey names one subject's exact list of changed items. Kind and subject come
// first, so two subjects with the same item text never share a card.
func confirmationKey(kind, subject string, hashes []string) string {
	return itemHash(kind + "\x00" + subject + "\x00" + strings.Join(hashes, ","))
}

// itemHash is the token an operator confirmation records for one item: the first 12 hex
// characters of the SHA-256 of its normalised text. Content, not a timestamp: a commit
// that batches other edits cannot bless an item the operator never saw, and any wording
// change produces a new hash that needs a new confirmation.
func itemHash(key string) string {
	sum := sha256.Sum256([]byte(key))
	return hex.EncodeToString(sum[:])[:12]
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
	// dropped is an item taken out with a mark of its own, as `[-]`: neither open nor done.
	dropped bool
	text    string
	key     string
	// hash is the confirmation token of the item's normalised text.
	hash string
	// card is the answered approval card a refusal names.
	card string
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
// text: Success Criteria, plus Definition of Done on a goal or Completion Gate on a topic. The lines below a box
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
			result = append(result, box{
				open:    match[1] == " " || match[1] == "/",
				dropped: !strings.Contains(" /xX", match[1]),
				text:    match[2],
			})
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

// nestedBox is a checkbox below an item, once the item's lines are joined.
var nestedBox = regexp.MustCompile(` ([-*+]) \[[ xX/]\] `)

// normalise folds whitespace and the marks of nested checkboxes, because ticking a
// sub-step is progress. Cancelling one is not, and any other mark stays. Any wording change is a change.
func normalise(value string) string {
	return nestedBox.ReplaceAllString(strings.Join(strings.Fields(value), " "), " $1 [ ] ")
}

// baseline is the time the subject was approved. An approval counts when the operator gave
// it, or when a topic manager approved the goal under this package's rule and recorded
// what for.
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
