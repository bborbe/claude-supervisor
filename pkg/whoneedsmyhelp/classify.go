// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package whoneedsmyhelp

import (
	"encoding/json"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

const (
	// CAUSE_OPERATOR is a pane holding a decision only the operator can make.
	CAUSE_OPERATOR = "awaiting-operator"
	// CAUSE_TASK is a pane waiting on another pane's decision.
	CAUSE_TASK = "waiting-on-task"
	// CAUSE_CLOCK is a pane parked on a trigger or clock.
	CAUSE_CLOCK = "waiting-on-clock"
	// CAUSE_CAP is a manager whose spawn the cap refused.
	CAUSE_CAP = "cap-blocked"
	// CAUSE_UNKNOWN is a park no classifier explained.
	CAUSE_UNKNOWN = "unknown"
	// FLAG_CARD_MISSING marks a gate with no board card.
	FLAG_CARD_MISSING = "board-card-missing"
	// FLAG_CARD_EXPIRED marks a gate whose card expired.
	FLAG_CARD_EXPIRED = "board-card-expired"
	// STATE_DECISION is a session asking the operator a question.
	STATE_DECISION = "decision"
	// STATE_EXTERNAL is a session waiting on an external mechanism.
	STATE_EXTERNAL = "external"
	// STATE_WORKING is a session mid-turn.
	STATE_WORKING = "working"
	// STATE_CLOSED is a session whose task is terminal.
	STATE_CLOSED = "closed"
	// STATE_UNCLASSIFIED is a session the four states cannot describe.
	STATE_UNCLASSIFIED = "unclassified"
	// MANAGER_QUESTION is the one question put to each live manager.
	MANAGER_QUESTION = "What is the next SC or DoD item you could complete soon, and what blocks it?"
	// goalDir and topicDir are the page test's two folders.
	goalDir  = "24 Goals"
	topicDir = "23 Topics"
	// markPermission and markQuestion are the modal footer markers.
	markPermission = "Esc to cancel"
	markQuestion   = "Enter to select"
	// liveWindowSeconds is how long a transcript may stay unwritten.
	liveWindowSeconds = 300
	// recurrenceThreshold is "seen on two or more distinct calendar days".
	recurrenceThreshold = 2
)

// states is the ordered state vocabulary the tally renders.
var states = []string{STATE_DECISION, STATE_EXTERNAL, STATE_WORKING, STATE_CLOSED, STATE_UNCLASSIFIED}

// terminalTask is the set of task statuses that make a session closed.
var terminalTask = map[string]bool{"completed": true, "aborted": true, "hold": true}

// operatorBound is the set of gate classes the operator may clear.
var operatorBound = map[string]bool{"C": true, "D": true, "E": true}

// askVerbs are the closer-line operator-facing verbs.
var askVerbs = []string{"approve:", "you run:", "review:", "pick —", "pick -", "pick–"}

// causeMechanism explains why each cause class recurs.
var causeMechanism = map[string]string{
	CAUSE_OPERATOR: "scripts/who-needs-me.py:1251 is_open_gate() — the closer holds a decision the operator owns",
	CAUSE_TASK:     "scripts/who-needs-me.py:1249 names_peer_gate() — the closer restates another pane's gate",
	CAUSE_CLOCK:    "scripts/who-needs-me.py:1247 is_parked_verb() — the closer names the event that resumes it",
	CAUSE_CAP:      "scripts/who-needs-me.py:1254 _cap_blocked() — the spawn cap refused the manager",
	CAUSE_UNKNOWN:  "scripts/who-needs-me.py:1256 — no classifier matched, so the park is unexplained",
}

var (
	entityRe        = regexp.MustCompile(`(?i)&(?:nbsp|#160|#xa0);`)
	paneRefRe       = regexp.MustCompile(`(?i)\bpane\s*#?\s*(\d+)\b`)
	pickRe          = regexp.MustCompile(`pick\s*[—–-]\s*(.+)`)
	optionRe        = regexp.MustCompile(`(\d+)\.\s*([^·]+)`)
	approveRe       = regexp.MustCompile(`approve:\s*(\S.*)`)
	youRunRe        = regexp.MustCompile(`you run:\s*(\S.*)`)
	triggerRe       = regexp.MustCompile(`(?i)later\s*\(on\s+([^)]+)\)`)
	watcherRe       = regexp.MustCompile(`⏰\s*(?:Ends|Next):\s*(.+)`)
	etaSlotRe       = regexp.MustCompile(`(?m)^\s*ETA:\s*(\S.*?)\s*$`)
	tdrRe           = regexp.MustCompile(`(?i)40 Decisions/TDR|trade-create|trade-close|vault-cli decision ack`)
	prodRe          = regexp.MustCompile(`(?i)make apply|make buca|make deploy|gh pr merge|launchctl|git push --force|kubectl\s+\S+\s+(apply|delete|patch|rollout)|--force\b|\bdeploy\b|\brelease\b`)
	mandateRe       = regexp.MustCompile(`(?i)spawn a ready-to-start worker|ready-to-start worker|auto-resume|restart the stale worker|kill and restart|topic-page write-back|auto-compaction|close the gate-met topic|gate-met topic`)
	operatorReplyRe = regexp.MustCompile(`(?i)^your\b.*?\b(reply|answer|pick|approval)\b`)
	noMechanismRe   = regexp.MustCompile(`(?i)^(no|nothing|none|you)\b`)
	capRefusalRe    = regexp.MustCompile(`(?i)maxWorker(Soft|Hard)|maxManagers(Soft|Hard)|maxConcurrent(Hard)?`)
	declaredRe      = regexp.MustCompile(`(?m)^\s*(?:(?:🟢|🟡|🔵|🔴|⚪)\s*(ACTIVE|WAITING|READY|BLOCKED|DONE)|State:\s*(working|external|decision|closed|unclassified))\b`)
	pickFirstRe     = regexp.MustCompile(`^pick\s*[—–-]\s*1\.\s*(.*?)(?:\s*·\s*2\.|$)`)
)

const (
	closeGate   = "approve: /vault-cli:session-close"
	closeTarget = "/vault-cli:session-close"
	parkedVerb  = "later (on "
)

// machineMarkers are the panel's own `⏰` markers, lowercased as the Python
// compares them case-sensitively.
var machineMarkers = []string{"⏰ ends:", "⏰ next:"}

// declaredIcons maps a panel state icon word to its state.
var declaredIcons = map[string]string{
	"ACTIVE":  STATE_WORKING,
	"WAITING": STATE_EXTERNAL,
	"READY":   STATE_DECISION,
	"BLOCKED": STATE_DECISION,
	"DONE":    STATE_CLOSED,
}

// NormalizeCloser reduces a closer verb to a comparable form: entities
// stripped and whitespace collapsed.
func NormalizeCloser(text string) string {
	replaced := entityRe.ReplaceAllString(text, " ")
	return strings.Join(strings.Fields(replaced), " ")
}

// IsParkedVerb reports whether a closer names the event that resumes the work.
func IsParkedVerb(detail string) bool {
	return strings.HasPrefix(NormalizeCloser(detail), parkedVerb)
}

// answered reports whether the hook marked the record answered.
func answered(rec Record) bool {
	return rec.State == "answered"
}

// isRenderedPanel reports a closer panel rendered by the Stop handler.
func isRenderedPanel(rec Record) bool {
	return rec.Event == "Stop"
}

// namesPeerGate reports whether this closer restates another pane's gate.
func (e *engine) namesPeerGate(rec Record, openPanes map[string]struct{}) bool {
	if len(openPanes) == 0 {
		return false
	}
	mine := rec.paneKey()
	for _, match := range paneRefRe.FindAllStringSubmatch(rec.Detail, -1) {
		if match[1] != mine {
			if _, ok := openPanes[match[1]]; ok {
				return true
			}
		}
	}
	return false
}

// isCloseGateCloser reports whether a closer's decision is closing the session.
func isCloseGateCloser(text string) bool {
	normalized := NormalizeCloser(text)
	if normalized == "" || IsParkedVerb(normalized) {
		return false
	}
	if strings.HasPrefix(normalized, closeGate) {
		return true
	}
	match := pickFirstRe.FindStringSubmatch(normalized)
	return match != nil && strings.Contains(match[1], closeTarget)
}

// currentCloser returns the session's live closer, falling back to Detail.
func (e *engine) currentCloser(rec Record) string {
	if line := e.closerFromTranscript(rec); line != "" {
		return line
	}
	return rec.Detail
}

// isReapable reports a close gate whose anchored task reads completed.
func (e *engine) isReapable(rec Record, taskStatus func(Record) *string) bool {
	if !isCloseGateCloser(e.currentCloser(rec)) {
		return false
	}
	if taskStatus == nil {
		return false
	}
	status := taskStatus(rec)
	return status != nil && *status == "completed"
}

// isOpenGate reports a gate the operator has not answered yet.
func (e *engine) isOpenGate(
	rec Record,
	openPanes map[string]struct{},
	taskStatus func(Record) *string,
	includePanels bool,
) bool {
	if answered(rec) || (rec.Kind != "permission" && rec.Kind != "question") {
		return false
	}
	if IsParkedVerb(rec.Detail) {
		return false
	}
	if e.isReapable(rec, taskStatus) {
		return false
	}
	if e.namesPeerGate(rec, openPanes) {
		return false
	}
	if isRenderedPanel(rec) && !includePanels {
		return false
	}
	return true
}

// capBlocked reports a manager whose spawn the cap refused.
func (e *engine) capBlocked(rec Record) bool {
	if strings.ToLower(rec.Role) != "manager" {
		return false
	}
	return capRefusalRe.MatchString(e.lastAssistantText(rec))
}

// causeClass returns why this pane is parked — one class, first match wins.
func (e *engine) causeClass(
	rec Record,
	openPanes map[string]struct{},
	taskStatus func(Record) *string,
) string {
	if IsParkedVerb(rec.Detail) {
		return CAUSE_CLOCK
	}
	if e.namesPeerGate(rec, openPanes) {
		return CAUSE_TASK
	}
	if e.isOpenGate(rec, openPanes, taskStatus, true) {
		return CAUSE_OPERATOR
	}
	if e.capBlocked(rec) {
		return CAUSE_CAP
	}
	return CAUSE_UNKNOWN
}

// causeLabel returns the class plus its parameter.
func (e *engine) causeLabel(
	rec Record,
	cause string,
	peers []Record,
	pmap PaneMap,
	registry map[string]string,
) string {
	if cause == CAUSE_CLOCK {
		if match := triggerRe.FindStringSubmatch(rec.Detail); match != nil {
			return cause + " " + strings.TrimSpace(match[1])
		}
		return cause
	}
	if cause == CAUSE_TASK {
		if peer, ok := peerPane(rec, peers); ok {
			return cause + " " + e.nameOf(peer, pmap, registry)
		}
	}
	return cause
}

// peerPane returns the peer record this closer restates.
func peerPane(rec Record, peers []Record) (Record, bool) {
	mine := rec.paneKey()
	named := make(map[string]struct{})
	for _, match := range paneRefRe.FindAllStringSubmatch(rec.Detail, -1) {
		if match[1] != mine {
			named[match[1]] = struct{}{}
		}
	}
	for _, peer := range peers {
		if _, ok := named[peer.paneKey()]; ok {
			return peer, true
		}
	}
	return Record{}, false
}

// boardFlags returns the board-hygiene flags for a pane.
func (e *engine) boardFlags(
	rec Record,
	cause string,
	carded map[string]struct{},
	storeOK bool,
) []string {
	if cause != CAUSE_OPERATOR || !storeOK {
		return nil
	}
	if _, ok := carded[rec.SessionID]; ok {
		return nil
	}
	if e.postedCloser(rec.SessionID) != "" {
		return []string{FLAG_CARD_EXPIRED}
	}
	return []string{FLAG_CARD_MISSING}
}

// postedCloser returns the closer this session already posted a card for.
func (e *engine) postedCloser(sessionID string) string {
	if sessionID == "" {
		return ""
	}
	path := filepath.Join(e.cfg.StateDir, sessionID+".posted.json")
	raw, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	rec, ok := decodeAnyMap(raw)
	if !ok {
		return ""
	}
	ts, ok := pyToFloat(rec["ts"])
	if !ok {
		return ""
	}
	now := float64(e.cfg.now().UnixNano()) / 1e9
	if math.IsNaN(ts) || math.IsInf(ts, 0) || ts > now+60 || now-ts > e.cfg.PostedCloserTTL {
		return ""
	}
	closer, ok := rec["closer"].(string)
	if !ok {
		return ""
	}
	return NormalizeCloser(closer)
}

// storeSessionIDs returns the session ids a store card exists for.
func (e *engine) storeSessionIDs(records []Record) map[string]struct{} {
	if e.storeCarded != nil {
		return e.storeCarded
	}
	out := make(map[string]struct{})
	for _, rec := range records {
		if rec.StoreVouched {
			out[rec.SessionID] = struct{}{}
		}
	}
	return out
}

// isOperatorAsk reports whether the session's closer is an operator-facing ask.
func (e *engine) isOperatorAsk(rec Record) bool {
	text := NormalizeCloser(e.closerFromTranscript(rec))
	if text == "" {
		return false
	}
	for _, verb := range askVerbs {
		if strings.HasPrefix(text, verb) {
			return true
		}
	}
	return pickRe.MatchString(text)
}

// optionsOf returns the answer set the closer names and its recommendation.
func optionsOf(closer string) ([]string, string) {
	text := NormalizeCloser(closer)
	if text == "" {
		return nil, ""
	}
	if match := pickRe.FindStringSubmatch(text); match != nil {
		found := make([]string, 0)
		for _, option := range optionRe.FindAllStringSubmatch(match[1], -1) {
			found = append(found, strings.TrimSpace(option[2]))
		}
		if len(found) == 0 {
			return nil, ""
		}
		return found, found[0]
	}
	for _, rx := range []*regexp.Regexp{approveRe, youRunRe} {
		if match := rx.FindStringSubmatch(text); match != nil {
			value := strings.TrimSpace(match[1])
			return []string{value}, value
		}
	}
	return nil, ""
}

// gateClass returns the runbook's A-E class, or "" for a non-gate.
func (e *engine) gateClass(
	rec Record,
	cause string,
	shape *string,
	taskText string,
) string {
	if cause == CAUSE_CLOCK {
		return ""
	}
	text := NormalizeCloser(e.currentCloser(rec))
	options, _ := optionsOf(text)
	if tdrRe.MatchString(text) {
		return "E"
	}
	if (shape != nil && *shape == "permission") || prodRe.MatchString(text) {
		return "D"
	}
	if mandateRe.MatchString(text) {
		return "A"
	}
	if quoteable(taskText, options) {
		return "B"
	}
	return "C"
}

// quoteable is class B's mechanical test: the task file quotes an option.
func quoteable(taskText string, options []string) bool {
	if taskText == "" || len(options) == 0 {
		return false
	}
	body := strings.ToLower(taskText)
	for _, option := range options {
		probe := strings.ToLower(NormalizeCloser(option))
		if utf8.RuneCountInString(probe) >= 12 && strings.Contains(body, probe) {
			return true
		}
	}
	return false
}

// waitReason returns what the pane is waiting on, from its closer.
func (e *engine) waitReason(rec Record) string {
	return truncRunes(NormalizeCloser(e.currentCloser(rec)), 120)
}

// watcherOf returns the watched mechanism and its end from the `⏰` line.
func (e *engine) watcherOf(rec Record) string {
	text := e.lastAssistantText(rec)
	if text == "" {
		text = e.currentCloser(rec)
	}
	match := watcherRe.FindStringSubmatch(text)
	if match == nil {
		return ""
	}
	return strings.TrimSpace(match[1])
}

// triggerOf returns the clock a `later (on <trigger>):` closer names.
func (e *engine) triggerOf(rec Record) string {
	match := triggerRe.FindStringSubmatch(e.currentCloser(rec))
	if match == nil {
		return ""
	}
	return strings.TrimSpace(match[1])
}

// etaOf returns the closer's trigger, else the panel's ETA slot.
func (e *engine) etaOf(rec Record) string {
	if trigger := e.triggerOf(rec); trigger != "" {
		return trigger
	}
	match := etaSlotRe.FindStringSubmatch(e.lastAssistantText(rec))
	if match == nil {
		return ""
	}
	return strings.TrimSpace(match[1])
}

// isMachineBound reports whether the closer names the resuming event.
func isMachineBound(closer string) bool {
	text := NormalizeCloser(closer)
	if IsParkedVerb(text) {
		return true
	}
	for _, marker := range machineMarkers {
		if strings.HasPrefix(text, marker) {
			return true
		}
	}
	return false
}

// stripLead removes leading non-word characters and underscores.
func stripLead(text string) string {
	runes := []rune(text)
	index := 0
	for index < len(runes) {
		r := runes[index]
		if unicode.IsLetter(r) || unicode.IsNumber(r) {
			break
		}
		index++
	}
	return string(runes[index:])
}

// isOperatorReply reports a watcher line asking the operator for something.
func isOperatorReply(watcher string) bool {
	return operatorReplyRe.MatchString(stripLead(watcher))
}

// namesMachine reports a watcher line naming something other than the operator.
func namesMachine(watcher string) bool {
	lead := stripLead(watcher)
	if lead == "" || isOperatorReply(watcher) {
		return false
	}
	return !noMechanismRe.MatchString(lead)
}

// declaredState returns the state the session's last panel claims.
func (e *engine) declaredState(rec Record) *string {
	matches := declaredRe.FindAllStringSubmatch(e.lastAssistantText(rec), -1)
	if len(matches) == 0 {
		return nil
	}
	last := matches[len(matches)-1]
	if last[1] != "" {
		if mapped, ok := declaredIcons[last[1]]; ok {
			return &mapped
		}
		return nil
	}
	word := last[2]
	return &word
}

// machineWait reports a `nothing` closer waiting on a named machine.
func (e *engine) machineWait(rec Record) bool {
	if !namesMachine(e.watcherOf(rec)) {
		return false
	}
	declared := e.declaredState(rec)
	return declared == nil || *declared == STATE_EXTERNAL
}

// stateOf returns the four-state label, or unclassified with the reason.
func (e *engine) stateOf(
	regStatus, cause, gate, watcher, eta string,
	taskStatus *string,
	shape *string,
	readable, isParked bool,
	closer string,
	alive *bool,
	declared *string,
) (string, string) {
	if operatorBound[gate] {
		return STATE_DECISION, ""
	}
	if isParked {
		return e.parkedState(cause, gate, watcher, eta, shape, readable, closer, declared)
	}
	return unparkedState(regStatus, taskStatus, alive, declared)
}

// parkedState is the parked branch of stateOf.
func (e *engine) parkedState(
	cause, gate, watcher, eta string,
	shape *string,
	readable bool,
	closer string,
	declared *string,
) (string, string) {
	if eta != "" || cause == CAUSE_CLOCK || isMachineBound(closer) ||
		(namesMachine(watcher) && (declared == nil || *declared == STATE_EXTERNAL)) {
		return STATE_EXTERNAL, ""
	}
	if gate == "A" || gate == "B" {
		return STATE_EXTERNAL, fmt.Sprintf("manager-cleared gate (class %s)", gate)
	}
	switch {
	case cause == CAUSE_TASK:
		return STATE_UNCLASSIFIED, "restates a peer gate"
	case cause == CAUSE_CAP:
		return STATE_UNCLASSIFIED, "spawn cap"
	case shape != nil && *shape == "permission":
		return STATE_UNCLASSIFIED, "permission prompt (ask rule)"
	case shape != nil && *shape == "question":
		return STATE_UNCLASSIFIED, "modal question with no closer verb"
	case watcher != "" && isOperatorReply(watcher):
		return STATE_UNCLASSIFIED, "watcher asks the operator, not a machine"
	case cause == CAUSE_OPERATOR:
		return STATE_UNCLASSIFIED, "operator gate with no closer verb"
	case !readable:
		return STATE_UNCLASSIFIED, "transcript unreadable"
	}
	return STATE_UNCLASSIFIED, "no state signal"
}

// unparkedState is the not-parked branch of stateOf.
func unparkedState(
	regStatus string,
	taskStatus *string,
	alive *bool,
	declared *string,
) (string, string) {
	if regStatus == "busy" {
		return STATE_WORKING, ""
	}
	if taskStatus != nil && terminalTask[*taskStatus] {
		return STATE_CLOSED, ""
	}
	if taskStatus == nil && declared != nil && *declared == STATE_CLOSED {
		return STATE_CLOSED, ""
	}
	if regStatus == "shell" && alive != nil && !*alive {
		return STATE_UNCLASSIFIED, "bare shell"
	}
	if regStatus == "shell" && alive != nil && *alive {
		return STATE_WORKING, ""
	}
	if declared != nil && *declared == STATE_WORKING {
		return STATE_WORKING, ""
	}
	return STATE_UNCLASSIFIED, "idle with no ask"
}

// withLiveCloser returns the record with Detail refreshed from the transcript.
func (e *engine) withLiveCloser(rec Record) Record {
	text := e.closerFromTranscript(rec)
	if text == "" {
		return rec
	}
	out := rec
	out.Detail = text
	if out.Kind == "idle" && !strings.HasPrefix(text, "nothing") && !IsParkedVerb(text) {
		out.Kind = "question"
	}
	return out
}

// representative picks the one record that stands for a session.
func (e *engine) representative(recs []Record) Record {
	asks := make([]Record, 0)
	for _, rec := range recs {
		if NormalizeCloser(e.currentCloser(rec)) != "" {
			asks = append(asks, rec)
		}
	}
	pool := asks
	if len(pool) == 0 {
		pool = recs
	}
	open := make([]Record, 0)
	for _, rec := range pool {
		if !answered(rec) && (rec.Kind == "permission" || rec.Kind == "question") {
			open = append(open, rec)
		}
	}
	candidates := open
	if len(candidates) == 0 {
		candidates = pool
	}
	best := candidates[0]
	bestTS := best.TS
	for _, rec := range candidates[1:] {
		if rec.TS < bestTS {
			best = rec
			bestTS = rec.TS
		}
	}
	return best
}

// reclassifyIdle re-derives an `idle` record from its transcript.
func (e *engine) reclassifyIdle(rec Record) Record {
	if rec.Kind != "idle" {
		return rec
	}
	ask := e.closerFromTranscript(rec)
	if ask == "" || strings.HasPrefix(ask, "nothing") || IsParkedVerb(ask) {
		return rec
	}
	if ask == e.postedCloser(rec.SessionID) {
		return rec
	}
	out := rec
	out.Kind = "question"
	out.Detail = ask
	return out
}

// truncRunes truncates a string to limit runes.
func truncRunes(text string, limit int) string {
	runes := []rune(text)
	if len(runes) <= limit {
		return text
	}
	return string(runes[:limit])
}

// decodeAnyMap decodes a JSON object with numbers preserved.
func decodeAnyMap(raw []byte) (map[string]any, bool) {
	decoder := json.NewDecoder(strings.NewReader(string(raw)))
	decoder.UseNumber()
	var decoded map[string]any
	if err := decoder.Decode(&decoded); err != nil || decoded == nil {
		return nil, false
	}
	return decoded, true
}

// unmarshalMap decodes a JSON object into a map.
func unmarshalMap(raw []byte, out *map[string]any) error {
	return json.Unmarshal(raw, out)
}

// pyToFloat mirrors `float(value or 0)`.
func pyToFloat(value any) (float64, bool) {
	if !pyTruthy(value) {
		return 0, true
	}
	switch typed := value.(type) {
	case json.Number:
		parsed, err := typed.Float64()
		return parsed, err == nil
	case float64:
		return typed, true
	case bool:
		if typed {
			return 1, true
		}
		return 0, true
	case string:
		parsed, err := strconv.ParseFloat(strings.TrimSpace(typed), 64)
		return parsed, err == nil
	}
	return 0, false
}
