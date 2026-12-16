// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package incidentledger

import (
	"fmt"
	"io"
	"sort"
	"strings"
	"time"
)

// OpenArgs are the arguments for `open`.
type OpenArgs struct {
	Session         string
	Kind            string
	Owner           string
	DetectedBy      string
	CardID          string
	DeadlineSeconds *int
}

// AnswerArgs are the arguments for `answer`.
type AnswerArgs struct {
	Session   string
	Kind      string
	By        string
	BySession string
}

// CloseArgs are the arguments for `close`.
type CloseArgs struct {
	Session        string
	Kind           string
	Outcome        string
	ResumeEvidence string
}

// EscalateArgs are the arguments for `escalate`.
type EscalateArgs struct {
	RoundID string
	DryRun  bool
}

func getDefault(data map[string]any, key string, def any) any {
	if value, ok := data[key]; ok {
		return value
	}
	return def
}

func getString(data map[string]any, key string) string {
	value, _ := data[key].(string)
	return value
}

func pyStr(value any) string {
	if value == nil {
		return "None"
	}
	return fmt.Sprint(value)
}

func incidentsOf(data map[string]any) []any {
	incidents, _ := data["incidents"].([]any)
	return incidents
}

func withLedger(errOut io.Writer, fn func(data map[string]any) int) int {
	lock, err := AcquireLock(LockPath())
	if err != nil {
		return Refuse(fmt.Sprintf("lock failed: %s", err), errOut)
	}
	defer lock.Release()
	data, refusal := ReadLedger()
	if refusal != nil {
		return Refuse(refusal.Reason, errOut)
	}
	return fn(data)
}

// CmdOpen opens one incident for the session/kind, idempotently.
func CmdOpen(args OpenArgs, out, errOut io.Writer) int {
	if !containsString(KINDS, args.Kind) {
		return Refuse("invalid kind: "+args.Kind, errOut)
	}
	openedAt := Now()
	key := DedupKey(args.Session, args.Kind)
	return withLedger(errOut, func(data map[string]any) int {
		incidents := incidentsOf(data)
		if existing := FindOpen(incidents, key); existing != nil {
			fmt.Fprintf(out, "already open %s (owner %s, opened %s, deadline %s)\n",
				key, pyStr(getDefault(existing, "owner", "?")), pyStr(getDefault(existing, "opened_at", "?")),
				pyStr(getDefault(existing, "deadline", "?")))
			return 0
		}
		incident := NewIncident(IncidentArgs(args), openedAt)
		data["incidents"] = append(incidents, incident)
		if err := WriteLedger(data); err != nil {
			return Refuse(err.Error(), errOut)
		}
		detected := getString(incident, "detected_by")
		if detected == "" {
			detected = "-"
		}
		fmt.Fprintf(out, "opened %s (kind %s, owner %s, deadline %s, detected_by %s)\n",
			key, pyStr(incident["kind"]), pyStr(incident["owner"]), pyStr(incident["deadline"]), detected)
		return 0
	})
}

// CmdAnswer stamps that a blocker's card was answered, and by whom.
func CmdAnswer(args AnswerArgs, out, errOut io.Writer) int {
	if args.By != "manager" && args.By != "operator" {
		return Refuse("invalid answer class: "+args.By, errOut)
	}
	key := DedupKey(args.Session, args.Kind)
	return withLedger(errOut, func(data map[string]any) int {
		incident := FindOpen(incidentsOf(data), key)
		if incident == nil {
			fmt.Fprintf(out, "no open incident for %s\n", key)
			return 0
		}
		incident["answered_at"] = Now()
		incident["answered_by"] = args.By
		bySession := args.BySession
		if bySession == "" {
			bySession = CallerID()
		}
		incident["answered_by_session"] = bySession
		if err := WriteLedger(data); err != nil {
			return Refuse(err.Error(), errOut)
		}
		fmt.Fprintf(out, "answered %s (by %s)\n", key, args.By)
		return 0
	})
}

// CmdClose closes an open incident on verified resume evidence.
func CmdClose(args CloseArgs, out, errOut io.Writer) int {
	if args.Outcome != "" && !containsString(ALL_OUTCOMES, args.Outcome) {
		return Refuse("invalid outcome: "+args.Outcome, errOut)
	}
	if args.Outcome == TIMED_OUT {
		return Refuse("`timed-out` is an escalation, not a close. Use `escalate`; a timed-out\n"+
			"      incident has no verified resume, so it never reaches close.", errOut)
	}
	if args.Outcome == SKIPPED_GONE {
		return Refuse("`skipped-gone` is the ledger's own gone-session retirement, not a verified\n"+
			"      resume. `escalate` writes it when the session is absent from the\n"+
			"      liveness probe; there is no evidence for a caller to supply.", errOut)
	}
	evidence := strings.Join(strings.Fields(args.ResumeEvidence), " ")
	if evidence == "" {
		return Refuse("close needs --resume-evidence naming the observed resume (the worker's\n"+
			"      next tool call or task change after the answer). A card close is not\n"+
			"      a resume: the attention store records `closed` as CLEARED, not\n"+
			"      answered, so closing on it would record a resolution nobody earned.", errOut)
	}
	key := DedupKey(args.Session, args.Kind)
	return withLedger(errOut, func(data map[string]any) int {
		incident := FindOpen(incidentsOf(data), key)
		if incident == nil {
			fmt.Fprintf(out, "no open incident for %s\n", key)
			return 0
		}
		outcome := args.Outcome
		if outcome == "" {
			outcome = getString(incident, "answered_by")
		}
		if outcome == "" {
			outcome = RESOLVED_BY_MANAGER
		}
		if (outcome == "manager" || outcome == "operator") && !truthy(incident["answered_at"]) {
			return Refuse(fmt.Sprintf("%s has no recorded answer. Run `answer` first: a resume without an\n"+
				"      answer is not a resolution, and closing on one would record a\n"+
				"      manager-resolved blocker nobody asked for.", key), errOut)
		}
		incident["outcome"] = outcome
		incident["closed_at"] = Now()
		incident["resume_evidence"] = evidence
		if err := WriteLedger(data); err != nil {
			return Refuse(err.Error(), errOut)
		}
		fmt.Fprintf(out, "closed %s (outcome %s)\n", key, outcome)
		return 0
	})
}

// PastDeadline reports whether an incident's deadline has passed.
func PastDeadline(incident map[string]any, at time.Time) bool {
	deadlineText, ok := incident["deadline"].(string)
	if !ok {
		return false
	}
	deadline := ParseTS(deadlineText)
	if deadline == nil {
		return false
	}
	return !at.Before(*deadline)
}

// EscalationLine is the escalation's own output line.
func EscalationLine(incident map[string]any) string {
	detected := getString(incident, "detected_by")
	if detected == "" {
		detected = "unknown"
	}
	return fmt.Sprintf("Blocker on session %s (%s) passed its deadline with no verified resume. "+
		"Owner: %s. Opened %s, deadline %s, detected by %s.",
		pyStr(incident["session_id"]), pyStr(incident["kind"]), pyStr(incident["owner"]),
		pyStr(incident["opened_at"]), pyStr(incident["deadline"]), detected)
}

// CmdEscalate escalates up to IncidentBudget open incidents past their deadline.
func CmdEscalate(args EscalateArgs, out, errOut io.Writer) int {
	at := ParseTS(Now())
	initial, refusal := ReadLedger()
	if refusal != nil {
		return Refuse(refusal.Reason, errOut)
	}
	var states map[string][2]string
	if anyDueStall(initial, at) {
		states = LiveStates(errOut)
		if states == nil {
			WarnLivenessUnavailable("escalating", errOut)
		}
	}
	return withLedger(errOut, func(data map[string]any) int {
		due := dueIncidents(incidentsOf(data), at)
		if len(due) == 0 {
			fmt.Fprintln(out, "nothing past its deadline")
			return 0
		}
		sortDue(due)
		stamp := "manual:" + CallerID()
		if args.RoundID != "" {
			stamp = "round:" + args.RoundID
		}
		ctx := &escalateContext{
			args: args, at: at, states: states, budget: IncidentBudget(), stamp: stamp,
			out: out, errOut: errOut,
		}
		for _, incident := range due {
			ctx.handle(incident)
		}
		ctx.report()
		if !args.DryRun {
			if err := WriteLedger(data); err != nil {
				return Refuse(err.Error(), errOut)
			}
		}
		return 0
	})
}

func anyDueStall(data map[string]any, at *time.Time) bool {
	for _, raw := range incidentsOf(data) {
		incident, ok := raw.(map[string]any)
		if ok && getString(incident, "outcome") == PENDING && getString(incident, "kind") == "stall" && PastDeadline(incident, *at) {
			return true
		}
	}
	return false
}

func dueIncidents(incidents []any, at *time.Time) []map[string]any {
	var due []map[string]any
	for _, raw := range incidents {
		incident, ok := raw.(map[string]any)
		if ok && getString(incident, "outcome") == PENDING && PastDeadline(incident, *at) {
			due = append(due, incident)
		}
	}
	return due
}

func sortDue(due []map[string]any) {
	sort.SliceStable(due, func(i, j int) bool {
		di := ParseTS(getString(due[i], "deadline"))
		dj := ParseTS(getString(due[j], "deadline"))
		if di != nil && dj != nil && !di.Equal(*dj) {
			return di.Before(*dj)
		}
		return getString(due[i], "dedup_key") < getString(due[j], "dedup_key")
	})
}

type escalateContext struct {
	args       EscalateArgs
	at         *time.Time
	states     map[string][2]string
	budget     int
	stamp      string
	out        io.Writer
	errOut     io.Writer
	gone       []string
	working    []string
	held       []string
	slotsSpent int
	malformed  int
}

func (c *escalateContext) handle(incident map[string]any) {
	sessionID := AsSessionID(incident["session_id"])
	if getString(incident, "kind") == "stall" && c.states != nil {
		if handled := c.stallGate(incident, sessionID); handled {
			return
		}
	}
	if c.slotsSpent >= c.budget {
		c.held = append(c.held, getString(incident, "dedup_key"))
		return
	}
	c.slotsSpent++
	if c.args.DryRun {
		fmt.Fprintf(c.out, "would escalate %s (stamp %s)\n", getString(incident, "dedup_key"), c.stamp)
		return
	}
	incident["outcome"] = TIMED_OUT
	incident["escalated_by"] = c.stamp
	fmt.Fprintf(c.out, "escalated %s (stamp %s)\n", getString(incident, "dedup_key"), c.stamp)
	fmt.Fprintf(c.out, "  %s\n", EscalationLine(incident))
}

func (c *escalateContext) stallGate(incident map[string]any, sessionID string) bool {
	if sessionID == "" {
		c.malformed++
		return false
	}
	if _, live := c.states[sessionID]; !live {
		if !c.args.DryRun {
			incident["outcome"] = SKIPPED_GONE
			incident["closed_at"] = Now()
			incident["resume_evidence"] = fmt.Sprintf("session absent from the liveness probe taken at %s (%s)",
				c.at.Format(TS_FORMAT), c.stamp)
		}
		c.gone = append(c.gone, getString(incident, "dedup_key"))
		return true
	}
	if !ParkedOnAHuman(sessionID, c.states) {
		c.working = append(c.working, getString(incident, "dedup_key"))
		return true
	}
	return false
}

func (c *escalateContext) report() {
	if c.malformed > 0 {
		fmt.Fprintf(c.errOut, "warning: %d stall incident(s) carry a malformed session_id, so the "+
			"gone gate cannot judge them; escalating unfiltered\n", c.malformed)
	}
	if len(c.gone) > 0 {
		verb := "retired"
		if c.args.DryRun {
			verb = "would retire"
		}
		fmt.Fprintf(c.out, "%s %d stall incident(s) for gone sessions: %s\n", verb, len(c.gone), BoundedNames(c.gone, 5))
	}
	if len(c.working) > 0 {
		fmt.Fprintf(c.out, "skipped %d stall incident(s) for sessions mid-command: %s\n", len(c.working), strings.Join(c.working, ", "))
	}
	if len(c.held) > 0 {
		verb := "held back"
		if c.args.DryRun {
			verb = "would hold back"
		}
		fmt.Fprintf(c.out, "%s %d incident(s) past their deadline: %s\n", verb, len(c.held), BoundedNames(c.held, 5))
	}
}
