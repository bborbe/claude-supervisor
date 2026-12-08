// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package criteriagate

import (
	"crypto/sha1" //nolint:gosec // the dedupe key is a join key, not a security primitive
	"encoding/hex"
	"regexp"
	"sort"
	"strings"
)

// Verdict words, exactly as the Python emits them.
const (
	VerdictOpen        = "open"
	VerdictTicked      = "ticked"
	VerdictCovered     = "covered"
	VerdictSupports    = "supports"
	VerdictUntraced    = "untraced"
	VerdictCriteriaMet = "criteria-met"
)

// Trace kinds, the vocabulary `parseRows` classifies a goal page's task rows into.
const (
	TraceCloses      = "closes"
	TraceSupports    = "supports"
	TraceNoCriterion = "no-criterion"
)

// ReasonUntraced is the reason a row with no trace token carries.
const ReasonUntraced = "no — closes / — supports / — no criterion trace"

// ReasonSupports is the reason a traced-but-non-closing row carries.
const ReasonSupports = "traced but closes nothing — not opened, not untraced"

// boxRe matches a checkbox bullet — the only shape a Success Criterion, DoD item
// or traced task row takes on a goal page.
//
// `[/]` (in progress) is a box, and it is NOT ticked. Omit it and a goal whose
// only non-`[x]` criterion is `[/]` reads criteria-met — suppressing every open —
// while the closure verb refuses on `[/]`. Ticked means `[x]`/`[X]` and nothing
// else.
var boxRe = regexp.MustCompile(`^\s*[-*]\s*\[([ xX/])\]\s*(.*)$`)

// linkRe matches a wikilink, with or without a display alias.
var linkRe = regexp.MustCompile(`^\[\[([^\]|]+)(?:\|[^\]]+)?\]\]`)

// traceRe matches the trace a task row carries after its link. Only `closes`
// opens; `supports` and `no criterion` are TRACED and must NOT be reported
// untraced. A bare "SC1" mention is never a trace.
var traceRe = regexp.MustCompile(`(?i)[—–-]\s*(closes|supports)\s+(SC|DoD)\s*(\d+)`)

// noCriterionRe matches the explicit "none" trace.
var noCriterionRe = regexp.MustCompile(`(?i)[—–-]\s*no criterion`)

// scIDRe matches an explicit criterion id prefix (`SC1:`, `SC1.`).
var scIDRe = regexp.MustCompile(`(?i)^(SC\d+)\s*[:.]`)

// headingRe matches a level-1 markdown heading.
var headingRe = regexp.MustCompile(`^#\s+(.*)$`)

// Criterion is one Success Criterion or Definition of Done box.
type Criterion struct {
	ID     string
	Ticked bool
	Text   string
}

// Row is one task row as the goal page declares it.
type Row struct {
	TraceKind string
	Criterion string
	Ticked    bool
}

// RowInput is one candidate row the caller hands in.
type RowInput struct {
	Task     string `json:"task"`
	Phase    string `json:"phase"`
	Approved bool   `json:"approved"`
	Live     bool   `json:"live"`
	Status   string `json:"status"`
}

// Input is the whole payload the gate decides on.
type Input struct {
	Goal     string     `json:"goal"`
	GoalText string     `json:"goal_text"`
	Rows     []RowInput `json:"rows"`
	Skip     bool       `json:"skip"`
}

// Verdict is one row's decision.
type Verdict struct {
	Task      string  `json:"task"`
	Verdict   string  `json:"verdict"`
	Criterion *string `json:"criterion"`
	Reason    string  `json:"reason"`
}

// Untraced names a row carrying no trace token.
type Untraced struct {
	Task string `json:"task"`
}

// Abort names a leftover row of a criteria-met goal.
type Abort struct {
	Task   string `json:"task"`
	Reason string `json:"reason"`
}

// Producer is one card candidate: a todo, unapproved row closing the next open
// criterion.
type Producer struct {
	Task      string `json:"task"`
	Criterion string `json:"criterion"`
}

// Card is the narrowed approval ask for the round's next open criterion.
type Card struct {
	NextCriterion string     `json:"next_criterion"`
	Producers     []Producer `json:"producers"`
	DedupeKey     string     `json:"dedupe_key"`
}

// Output is the whole result.
type Output struct {
	CriteriaMet   bool       `json:"criteria_met"`
	NextCriterion *string    `json:"next_criterion"`
	Verdicts      []Verdict  `json:"verdicts"`
	Untraced      []Untraced `json:"untraced"`
	ToAbort       []Abort    `json:"to_abort"`
	Card          *Card      `json:"card"`
}

// splitLines splits on the three line terminators a vault file actually uses.
//
// Python's `str.splitlines` also breaks on \x0b, \x0c, \x1c-\x1e, \x85,
// and  . A vault page does not carry those, and splitting on them here would
// change nothing a caller can observe — but the three real terminators must be
// handled or a CRLF page silently loses its last column.
func splitLines(body string) []string {
	body = strings.ReplaceAll(body, "\r\n", "\n")
	body = strings.ReplaceAll(body, "\r", "\n")
	return strings.Split(body, "\n")
}

// Section returns the lines under `# <name>` up to the next level-1 heading.
func Section(body, name string) string {
	want := strings.ToLower(strings.TrimSpace(name))
	var out []string
	active := false
	for _, line := range splitLines(body) {
		if m := headingRe.FindStringSubmatch(line); m != nil {
			active = strings.ToLower(strings.TrimSpace(m[1])) == want
			continue
		}
		if active {
			out = append(out, line)
		}
	}
	return strings.Join(out, "\n")
}

// ParseCriteria returns the goal's Success Criteria and Definition of Done boxes,
// in page order.
func ParseCriteria(body string) (sc []Criterion, dod []Criterion) {
	for _, line := range splitLines(Section(body, "Success Criteria")) {
		m := boxRe.FindStringSubmatch(line)
		if m == nil {
			continue
		}
		text := strings.TrimSpace(m[2])
		id := ""
		if idm := scIDRe.FindStringSubmatch(text); idm != nil {
			id = strings.ToUpper(idm[1])
		} else {
			id = "SC" + itoa(len(sc)+1)
		}
		sc = append(sc, Criterion{ID: id, Ticked: strings.ToLower(m[1]) == "x", Text: text})
	}
	for _, line := range splitLines(Section(body, "Definition of Done")) {
		m := boxRe.FindStringSubmatch(line)
		if m == nil {
			continue
		}
		dod = append(dod, Criterion{
			ID:     "DoD" + itoa(len(dod)+1),
			Ticked: strings.ToLower(m[1]) == "x",
			Text:   strings.TrimSpace(m[2]),
		})
	}
	return sc, dod
}

// ParseRows returns the goal page's task rows keyed by task name.
//
// A row is a checkbox bullet whose text BEGINS with a wikilink — a criterion line
// or a mis-shaped bullet carrying a link further along is not a task row.
func ParseRows(body string) map[string]Row {
	rows := map[string]Row{}
	for _, line := range splitLines(Section(body, "Tasks")) {
		m := boxRe.FindStringSubmatch(line)
		if m == nil {
			continue
		}
		rest := m[2]
		stripped := strings.TrimLeft(rest, " \t")
		if !strings.HasPrefix(stripped, "[[") {
			continue
		}
		lm := linkRe.FindStringSubmatch(stripped)
		if lm == nil {
			continue
		}
		row := Row{Ticked: strings.ToLower(m[1]) == "x"}
		row.TraceKind, row.Criterion = classifyTrace(rest)
		rows[strings.TrimSpace(lm[1])] = row
	}
	return rows
}

// classifyTrace returns the trace kind and criterion a task row's text carries.
//
// Only `closes` opens; `supports` and `no criterion` are TRACED and must NOT be
// reported untraced — SC3 reserves `untraced` for a row with no trace AT ALL.
func classifyTrace(rest string) (kind, criterion string) {
	if tm := traceRe.FindStringSubmatch(rest); tm != nil {
		kind = TraceSupports
		if strings.ToLower(tm[1]) == TraceCloses {
			kind = TraceCloses
		}
		prefix := "DoD"
		if strings.ToUpper(tm[2]) == "SC" {
			prefix = "SC"
		}
		return kind, prefix + tm[3]
	}
	if noCriterionRe.MatchString(rest) {
		return TraceNoCriterion, ""
	}
	return "", ""
}

// NextOpenCriterion returns the first unticked SC in page order, then the first
// unticked DoD item, or nil when every box is ticked.
func NextOpenCriterion(sc, dod []Criterion) *string {
	for _, c := range sc {
		if !c.Ticked {
			id := c.ID
			return &id
		}
	}
	for _, c := range dod {
		if !c.Ticked {
			id := c.ID
			return &id
		}
	}
	return nil
}

// DedupeKey is the goal plus the sorted set of task names, sha1-shortened.
//
// The key is the join that makes a second round with nothing changed post no
// second card.
func DedupeKey(goal string, names []string) string {
	sorted := append([]string(nil), names...)
	sort.Strings(sorted)
	sum := sha1.Sum([]byte(goal + "|" + strings.Join(sorted, ","))) //nolint:gosec // join key
	return hex.EncodeToString(sum[:])[:12]
}

// Decide runs the gate over a payload.
//
// It returns an error only for a malformed payload — a planner that guesses on a
// bad payload opens the wrong row.
func Decide(in Input) (*Output, error) {
	sc, dod := ParseCriteria(in.GoalText)
	rows := ParseRows(in.GoalText)
	all := append(append([]Criterion{}, sc...), dod...)
	ticked := map[string]bool{}
	for _, c := range all {
		ticked[c.ID] = c.Ticked
	}
	allMet := len(all) > 0
	for _, c := range all {
		if !c.Ticked {
			allMet = false
			break
		}
	}

	liveCriteria := map[string]struct{}{}
	for _, r := range in.Rows {
		if !r.Live {
			continue
		}
		if row, ok := rows[r.Task]; ok && row.TraceKind == TraceCloses {
			liveCriteria[row.Criterion] = struct{}{}
		}
	}

	out := &Output{
		Verdicts: []Verdict{},
		Untraced: []Untraced{},
		ToAbort:  []Abort{},
	}
	for _, r := range in.Rows {
		// Python rejects an EMPTY task name only; a whitespace-only one is a name.
		if r.Task == "" {
			return nil, ErrMissingTask
		}
		out.Verdicts = append(out.Verdicts, verdictFor(r, rows, ticked, liveCriteria, allMet, in.Goal, out))
	}
	out.CriteriaMet = allMet
	if !allMet {
		out.NextCriterion = NextOpenCriterion(sc, dod)
	}
	out.Card = buildCard(in, rows, out.NextCriterion)
	return out, nil
}

// verdictFor appends one row's verdict, and its untraced/abort side entry.
func verdictFor(
	r RowInput,
	rows map[string]Row,
	ticked map[string]bool,
	liveCriteria map[string]struct{},
	allMet bool,
	goal string,
	out *Output,
) Verdict {
	if allMet {
		reason := "goal criteria met — " + goal
		out.ToAbort = append(out.ToAbort, Abort{Task: r.Task, Reason: reason})
		return Verdict{Task: r.Task, Verdict: VerdictCriteriaMet, Reason: reason}
	}
	row, ok := rows[r.Task]
	if !ok || row.TraceKind == "" {
		out.Untraced = append(out.Untraced, Untraced{Task: r.Task})
		return Verdict{Task: r.Task, Verdict: VerdictUntraced, Reason: ReasonUntraced}
	}
	if row.TraceKind != TraceCloses {
		return Verdict{
			Task:      r.Task,
			Verdict:   VerdictSupports,
			Criterion: optString(row.Criterion),
			Reason:    ReasonSupports,
		}
	}
	crit := row.Criterion
	if ticked[crit] {
		return Verdict{
			Task:      r.Task,
			Verdict:   VerdictTicked,
			Criterion: optString(crit),
			Reason:    "criterion " + crit + " already met",
		}
	}
	if _, covered := liveCriteria[crit]; covered && !r.Live {
		return Verdict{
			Task:      r.Task,
			Verdict:   VerdictCovered,
			Criterion: optString(crit),
			Reason:    "criterion " + crit + " already covered by a live task",
		}
	}
	return Verdict{
		Task:      r.Task,
		Verdict:   VerdictOpen,
		Criterion: optString(crit),
		Reason:    "closes open criterion " + crit,
	}
}

// buildCard narrows the approval ask to the next open criterion's producers.
func buildCard(in Input, rows map[string]Row, next *string) *Card {
	if next == nil || in.Skip {
		return nil
	}
	producers := []Producer{}
	for _, r := range in.Rows {
		row, ok := rows[r.Task]
		if !ok || row.TraceKind != TraceCloses || row.Criterion != *next {
			continue
		}
		// Only a row still in the operator's inbox is a card candidate.
		if r.Phase != "todo" || r.Approved {
			continue
		}
		producers = append(producers, Producer{Task: r.Task, Criterion: *next})
	}
	if len(producers) == 0 {
		return nil
	}
	names := make([]string, 0, len(producers))
	for _, p := range producers {
		names = append(names, p.Task)
	}
	return &Card{
		NextCriterion: *next,
		Producers:     producers,
		DedupeKey:     DedupeKey(in.Goal, names),
	}
}

// optString returns a pointer to s, or nil when s is empty — the JSON null the
// Python emits for an absent criterion.
func optString(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}

// itoa is strconv.Itoa without the import churn in the hot parse path.
func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	var buf [20]byte
	i := len(buf)
	for n > 0 {
		i--
		buf[i] = byte('0' + n%10)
		n /= 10
	}
	return string(buf[i:])
}
