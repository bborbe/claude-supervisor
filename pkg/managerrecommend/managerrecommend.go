// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

// Package managerrecommend decides what a goal or topic manager may recommend for its own
// subject.
//
// A manager recommends only the work an open closing item of its own subject needs: Success
// Criteria and Definition of Done on a goal, Success Criteria and Completion Gate on a topic
// (operator, 2026-12-24). The subject is in one of three states:
//
//   - close: every closing item is met. Recommend nothing; close the subject or suggest it.
//   - recommend: an open item can move now, or no task covers it yet. Recommend only those
//     items, naming each one.
//   - defer: open items remain and nothing can start now. Set defer_date to the earliest
//     date the work can start.
//
// No false defer: a subject with work that can start now, an open operator question, or an
// unapproved or missing task never gets a defer_date. Those states report their wait instead.
package managerrecommend

import (
	"context"
	"regexp"
	"strings"
	"time"

	"github.com/bborbe/errors"
)

// Tier is the tier of the manager asking.
type Tier string

const (
	// TierGoal is a goal manager: its own goal's closing items.
	TierGoal Tier = "goal"
	// TierTopic is a topic manager: its own topic's closing items.
	TierTopic Tier = "topic"
)

// State is the subject's next step.
type State string

const (
	// StateClose means every closing item is met.
	StateClose State = "close"
	// StateRecommend means at least one open item can move now or has no task yet.
	StateRecommend State = "recommend"
	// StateWaitOperator means an open item waits on an operator decision or approval.
	StateWaitOperator State = "wait-operator"
	// StateDefer means every open item waits on a known future date.
	StateDefer State = "defer"
	// StateWaitBlocked means an open item is blocked with no known date.
	StateWaitBlocked State = "wait-blocked"
)

// Reason is an open item's classification.
type Reason string

// Item classification reasons, printed in the manager's report.
const (
	ReasonCanMove        Reason = "can-move-now"
	ReasonMissingTask    Reason = "no-task-covers-item"
	ReasonOperator       Reason = "waits-on-operator"
	ReasonUnapprovedTask Reason = "task-not-approved"
	ReasonDeferred       Reason = "task-deferred"
	ReasonBlocked        Reason = "blocked-by-open-task"
	ReasonBlockedNoDate  Reason = "blocked-no-date"
	ReasonUndatedDefer   Reason = "defer-date-invalid"
)

// Recommendation is one piece of work the manager may offer, tied to the item it closes.
type Recommendation struct {
	Item   string `json:"item"`
	Task   string `json:"task,omitempty"`
	Action string `json:"action"`
}

// Defer is the date the subject's work can next start.
type Defer struct {
	Date   string `json:"date"`
	Reason string `json:"reason"`
}

// Waiting is one open item that cannot move now, and why.
type Waiting struct {
	Item   string `json:"item"`
	Task   string `json:"task,omitempty"`
	Reason string `json:"reason"`
	Until  string `json:"until,omitempty"`
}

// Decision is the answer for one subject.
type Decision struct {
	Tier      Tier             `json:"tier"`
	Subject   string           `json:"subject"`
	State     State            `json:"state"`
	OpenItems []string         `json:"open_items"`
	Recommend []Recommendation `json:"recommend"`
	Defer     *Defer           `json:"defer"`
	Waiting   []Waiting        `json:"waiting"`
}

// Page is one vault page as the decision needs it.
type Page struct {
	Title           string
	Status          string
	Phase           string
	PhaseSet        bool
	OperatorFlagged bool
	ApprovedAt      string
	Goals           []string
	Topics          []string
	Members         []string
	DeferDate       string
	DeferInvalid    bool
	BlockedBy       []string
	BlockedByScalar bool
	BlockedByRaw    string
	Body            string
}

// Pages reads pages and task rows from the vault.
type Pages interface {
	Page(ctx context.Context, kind, title string) (Page, bool, error)
	Tasks(ctx context.Context) ([]Page, error)
}

// Decider answers recommendation requests for one vault.
type Decider struct {
	Pages Pages
}

// Decide answers one subject. today is the local date as YYYY-MM-DD; a defer_date later than
// today is a future clock.
func (d Decider) Decide(ctx context.Context, tier Tier, subject, today string) (Decision, error) {
	decision := Decision{
		Tier: tier, Subject: subject,
		OpenItems: []string{}, Recommend: []Recommendation{}, Waiting: []Waiting{},
	}
	page, found, err := d.Pages.Page(ctx, string(tier), subject)
	if err != nil {
		return decision, err
	}
	if !found {
		return decision, errors.Errorf(ctx, "subject %s %q not found", tier, subject)
	}
	if page.Status == "completed" || page.Status == "aborted" {
		// A closed subject recommends nothing, whatever boxes remain on its page.
		for _, item := range openBoxes(string(tier), page.Body) {
			decision.OpenItems = append(decision.OpenItems, item.text)
		}
		decision.State = StateClose
		return decision, nil
	}
	if !hasClosingSections(string(tier), page.Body) {
		return decision, errors.Errorf(ctx, "subject %s %q has no closing sections", tier, subject)
	}
	items := openBoxes(string(tier), page.Body)
	for _, item := range items {
		decision.OpenItems = append(decision.OpenItems, item.text)
	}
	if len(items) == 0 {
		decision.State = StateClose
		return decision, nil
	}
	tasks, err := d.Pages.Tasks(ctx)
	if err != nil {
		return decision, err
	}
	member := memberTasks(tier, subject, page, tasks)
	for index := range member {
		// The body names the item. An unreadable task page is an error, never "covers
		// nothing": treating it as missing would recommend filing a task that exists.
		full, ok, pageErr := d.Pages.Page(ctx, "task", member[index].Title)
		if pageErr != nil {
			return decision, pageErr
		}
		if !ok {
			return decision, errors.Errorf(ctx, "task page %q not found", member[index].Title)
		}
		member[index] = full
	}
	rows := map[string]Page{}
	for _, task := range tasks {
		if _, duplicate := rows[task.Title]; duplicate {
			return decision, errors.Errorf(ctx, "two tasks are named %q", task.Title)
		}
		rows[task.Title] = task
	}
	classified := make([]itemClass, 0, len(items))
	for _, item := range items {
		classified = append(classified, d.classifyItem(ctx, item, member, rows, today))
	}
	decision.State = aggregate(classified)
	for _, c := range classified {
		if decision.State == StateRecommend && (c.reason == ReasonCanMove || c.reason == ReasonMissingTask) {
			action := "open-task"
			if c.reason == ReasonMissingTask {
				action = "file-task"
			}
			decision.Recommend = append(decision.Recommend, Recommendation{
				Item: c.item.text, Task: c.task, Action: action,
			})
			continue
		}
		decision.Waiting = append(decision.Waiting, Waiting{
			Item: c.item.text, Task: c.task, Reason: string(c.reason), Until: c.until,
		})
	}
	if decision.State == StateDefer {
		decision.Defer = earliestDefer(classified)
	}
	return decision, nil
}

// itemClass is one open item's classification.
type itemClass struct {
	item   box
	task   string
	reason Reason
	until  string
}

// aggregate folds the item classifications into the subject's next step.
func aggregate(classes []itemClass) State {
	for _, c := range classes {
		if c.reason == ReasonCanMove || c.reason == ReasonMissingTask {
			return StateRecommend
		}
	}
	for _, c := range classes {
		if c.reason == ReasonOperator || c.reason == ReasonUnapprovedTask || c.reason == ReasonUndatedDefer {
			return StateWaitOperator
		}
	}
	for _, c := range classes {
		if c.reason == ReasonBlockedNoDate {
			return StateWaitBlocked
		}
		if (c.reason == ReasonDeferred || c.reason == ReasonBlocked) && c.until == "" {
			return StateWaitBlocked
		}
	}
	return StateDefer
}

// earliestDefer is the earliest date any open item can start.
func earliestDefer(classes []itemClass) *Defer {
	earliest := ""
	names := []string{}
	for _, c := range classes {
		if c.until == "" {
			continue
		}
		if earliest == "" || c.until < earliest {
			earliest = c.until
		}
		names = append(names, c.item.label()+" until "+c.until)
	}
	if earliest == "" {
		return nil
	}
	return &Defer{Date: earliest, Reason: strings.Join(names, "; ")}
}

// classifyItem finds the tasks that cover one open item and classifies the item.
func (d Decider) classifyItem(
	_ context.Context,
	item box,
	member []Page,
	rows map[string]Page,
	today string,
) itemClass {
	result := itemClass{item: item, reason: ReasonMissingTask}
	order := map[Reason]int{
		ReasonCanMove: 0, ReasonUnapprovedTask: 1, ReasonOperator: 1,
		ReasonDeferred: 2, ReasonBlocked: 2, ReasonBlockedNoDate: 3, ReasonUndatedDefer: 3,
	}
	best := 99
	for _, task := range member {
		if !covers(task, item) {
			continue
		}
		reason, until := classifyTask(task, rows, today)
		if reason == "" {
			continue
		}
		rank := order[reason]
		better := rank < best ||
			(rank == best && until != "" && (result.until == "" || until < result.until))
		if better {
			best = rank
			result.reason, result.until, result.task = reason, until, task.Title
		}
	}
	return result
}

// classifyTask classifies one task row for the recommendation rule. An empty reason means
// the task is terminal and closes nothing.
func classifyTask(task Page, rows map[string]Page, today string) (reason Reason, until string) {
	if task.Status == "completed" || task.Status == "aborted" {
		return "", ""
	}
	if task.Status == "hold" || task.Status == "backlog" {
		return ReasonOperator, ""
	}
	// An operator-wait state is decided before any defer_date: a date never hides a
	// decision the operator still owes.
	if task.Phase == "todo" && !task.approved() {
		return ReasonUnapprovedTask, ""
	}
	if task.Phase == "human_review" || task.Phase == "ai_review" {
		return ReasonOperator, ""
	}
	if task.Phase == "" && !task.approved() {
		return ReasonOperator, ""
	}
	if task.DeferInvalid {
		return ReasonUndatedDefer, ""
	}
	if task.DeferDate != "" && task.DeferDate > today {
		return ReasonDeferred, task.DeferDate
	}
	blockers, unknown := openBlockers(task, rows)
	if len(blockers) > 0 || unknown {
		earliest := ""
		dated := !unknown
		for _, blocker := range blockers {
			if blocker.DeferDate != "" && blocker.DeferDate > today {
				if earliest == "" || blocker.DeferDate < earliest {
					earliest = blocker.DeferDate
				}
				continue
			}
			dated = false
		}
		if dated && earliest != "" {
			return ReasonBlocked, earliest
		}
		return ReasonBlockedNoDate, ""
	}
	return ReasonCanMove, ""
}

// openBlockers returns the blockers that are still open, and whether any blocker link
// names no task row. An unresolvable blocker is not cleared: it blocks with no known date.
// A completed blocker is cleared; an aborted blocker still blocks until the blocked task
// is re-scoped.
func openBlockers(task Page, rows map[string]Page) (open []Page, unknown bool) {
	var names []string
	for _, raw := range task.BlockedBy {
		if name := linkName(raw); name != "" {
			names = append(names, name)
		}
	}
	if task.BlockedByScalar {
		for _, match := range wikilink.FindAllStringSubmatch(task.BlockedByRaw, -1) {
			if name := strings.TrimSpace(match[1]); name != "" {
				names = append(names, name)
			}
		}
		if len(names) == 0 {
			if name := strings.TrimSpace(task.BlockedByRaw); name != "" {
				names = append(names, name)
			}
		}
	}
	for _, name := range names {
		blocker, ok := rows[name]
		if !ok {
			unknown = true
			continue
		}
		if blocker.Status == "completed" {
			continue
		}
		open = append(open, blocker)
	}
	return open, unknown
}

// memberTasks returns the non-terminal tasks that belong to the subject. A goal's members
// name it in goals; a topic's members name the topic in topics or belong to one of its
// declared goals.
func memberTasks(tier Tier, subject string, page Page, tasks []Page) []Page {
	var result []Page
	for _, task := range tasks {
		if task.Status == "completed" || task.Status == "aborted" {
			continue
		}
		if tier == TierGoal && contains(task.Goals, subject) {
			result = append(result, task)
			continue
		}
		if tier == TierTopic && (contains(task.Topics, subject) || intersects(task.Goals, page.Members)) {
			result = append(result, task)
		}
	}
	return result
}

// covers reports whether a task names the item, by its label (SC1, DoD1, G1) in the task's
// `# Tasks` section, or in a cross-reference to the subject's item (e.g. "the proof for its
// SC5", "the goal's SC5", "closes SC5"), or by the item's full text anywhere in the body.
// A task's own SC1/DoD1 line does not credit it with closing the subject's same-numbered
// item; a label mentioned only in Progress does not either.
func covers(task Page, item box) bool {
	if label := item.label(); label != "" {
		if labelWord(label).MatchString(sectionBody(task.Body, "# Tasks")) {
			return true
		}
		cross := crossRef(label)
		for _, line := range bodyLines(task.Body, "# Progress") {
			if cross.MatchString(line) {
				return true
			}
		}
	}
	key := normalise(item.text)
	return len(key) > 12 && strings.Contains(normalise(task.Body), key)
}

// crossRef matches a line that refers to the subject's item by label: "its SC5", "the
// goal's SC5", "closes SC5", "proof for SC5" / "proof for its SC5".
func crossRef(label string) *regexp.Regexp {
	return regexp.MustCompile(
		`(?i)\b(?:its|goal'?s|closes|proof\s+for(?:\s+its)?)\s+` + regexp.QuoteMeta(label) + `\b`)
}

// sectionBody returns the body of one `# ` section, skipping fenced code.
func sectionBody(body, section string) string {
	var lines []string
	inside, fenced := false, false
	for _, line := range strings.Split(strings.ReplaceAll(body, "\r\n", "\n"), "\n") {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "```") || strings.HasPrefix(trimmed, "~~~") {
			fenced = !fenced
			continue
		}
		if !fenced && strings.HasPrefix(line, "# ") {
			inside = strings.TrimRight(line, " \t") == section
			continue
		}
		if inside && !fenced {
			lines = append(lines, line)
		}
	}
	return strings.Join(lines, "\n")
}

// bodyLines returns a task page's lines outside one `# ` section and outside fenced code.
func bodyLines(body, excluded string) []string {
	var lines []string
	skip, fenced := false, false
	for _, line := range strings.Split(strings.ReplaceAll(body, "\r\n", "\n"), "\n") {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "```") || strings.HasPrefix(trimmed, "~~~") {
			fenced = !fenced
			continue
		}
		if !fenced && strings.HasPrefix(line, "# ") {
			skip = strings.TrimRight(line, " \t") == excluded
			continue
		}
		if !skip && !fenced {
			lines = append(lines, line)
		}
	}
	return lines
}

var (
	boxLine  = regexp.MustCompile(`^[ \t]*[-*+] \[(.)\]\s+(.*)$`)
	boxLabel = regexp.MustCompile(`^\W*((?:SC|DoD|G)\s*\d+[a-z]?)\b`)
	wikilink = regexp.MustCompile(`\[\[([^\]|#]+)`)
)

// labelWord matches an item label as a whole word. Compiling per call keeps the package
// free of shared mutable state.
func labelWord(label string) *regexp.Regexp {
	return regexp.MustCompile(`\b` + regexp.QuoteMeta(label) + `\b`)
}

// hasClosingSections reports whether the page carries both closing sections of its kind.
// A page missing one is not a subject with nothing left — it is unreadable as a subject.
// A heading inside a fenced code block is not a section heading.
func hasClosingSections(kind, body string) bool {
	found := map[string]bool{}
	fenced := false
	for _, line := range strings.Split(strings.ReplaceAll(body, "\r\n", "\n"), "\n") {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "```") || strings.HasPrefix(trimmed, "~~~") {
			fenced = !fenced
			continue
		}
		if fenced {
			continue
		}
		heading := strings.TrimRight(line, " \t")
		if strings.HasPrefix(heading, "# ") {
			found[heading] = true
		}
	}
	if !found["# Success Criteria"] {
		return false
	}
	if kind == "topic" {
		return found["# Completion Gate"]
	}
	return found["# Definition of Done"]
}

// box is one checkbox of a closing section.
type box struct {
	open bool
	text string
	key  string
}

// label is the short name of an item: SC3, DoD1, G1, or its first words.
func (b box) label() string {
	if match := boxLabel.FindStringSubmatch(b.text); match != nil {
		return match[1]
	}
	runes := []rune(b.text)
	if len(runes) > 120 {
		return string(runes[:120])
	}
	return b.text
}

// openBoxes returns the open checkboxes of the subject's closing sections: Success Criteria
// plus Definition of Done on a goal, plus Completion Gate on a topic.
func openBoxes(kind, body string) []box {
	sections := map[string]bool{"# Success Criteria": true}
	if kind == "topic" {
		sections["# Completion Gate"] = true
	} else {
		sections["# Definition of Done"] = true
	}
	var result []box
	inside, fenced, current := false, false, false
	for _, line := range strings.Split(strings.ReplaceAll(body, "\r\n", "\n"), "\n") {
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
			open := match[1] != "x" && match[1] != "X"
			if open {
				result = append(result, box{open: open, text: match[2]})
			}
			current = open
			continue
		}
		if current && trimmed != "" && (line[0] == ' ' || line[0] == '\t' || fenced) {
			if len(result) > 0 && result[len(result)-1].open {
				result[len(result)-1].text += " " + trimmed
			}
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

// approved reports whether the task is operator-approved: an operator flag or an approval
// timestamp.
func (p Page) approved() bool {
	return p.ApprovedAt != "" || p.OperatorFlagged
}

func normalise(value string) string {
	return strings.Join(strings.Fields(value), " ")
}

func contains(values []string, want string) bool {
	for _, value := range values {
		if value == want {
			return true
		}
	}
	return false
}

func intersects(values, wanted []string) bool {
	for _, value := range values {
		if contains(wanted, value) {
			return true
		}
	}
	return false
}

func linkName(raw string) string {
	name := strings.TrimSpace(raw)
	name = strings.TrimSuffix(strings.TrimPrefix(name, "[["), "]]")
	name, _, _ = strings.Cut(name, "|")
	name, _, _ = strings.Cut(name, "#")
	return strings.TrimSpace(name)
}

// ParseDay reads a YYYY-MM-DD date or an RFC3339 timestamp. Anything else is not a day.
func ParseDay(value string) (time.Time, bool) {
	value = strings.TrimSpace(value)
	if day, err := time.Parse("2006-01-02", value); err == nil {
		return day, true
	}
	if at, err := time.Parse(time.RFC3339, value); err == nil {
		return at, true
	}
	return time.Time{}, false
}
