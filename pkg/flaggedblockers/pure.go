// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

// Package flaggedblockers is the Go port of the deleted flagged-blockers consumer.
package flaggedblockers

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/bborbe/claude-supervisor/pkg"
)

// OpenStatuses are fetched up front; completed is never fetched.
var OpenStatuses = []string{"in_progress", "next", "backlog", "hold"}

// LazyStatuses are fetched only on a miss.
var LazyStatuses = []string{"aborted"}

// Closed statuses.
var Closed = []string{"completed", "aborted"}

// Actions in the card's order.
var Actions = []string{"approve", "needs manager", "open", "parked", "approval card", "stalled", "drop blocker", "decide", "goal", "check"}

// Acted are the two actions the round acts on.
var Acted = []string{"approve", "open"}

// OperatorKinds is the one action that becomes an operator card. `decide` is
// two-way (a vault edit + a session start the fleet tier can take and undo),
// so it is routed as a fleet-tier decision — see Routing.Decide — and raises
// no operator card ([[Script-Raised Cards Stop Asking the Operator Two-Way Questions]]).
var OperatorKinds = []string{"approve"}

var wikilinkPattern = regexp.MustCompile(`^\[\[(.*?)(?:\|.*)?\]\]$`)

// StripLink removes a surrounding wikilink.
func StripLink(name string) string {
	name = strings.TrimSpace(name)
	if match := wikilinkPattern.FindStringSubmatch(name); match != nil {
		return strings.TrimSpace(match[1])
	}
	return name
}

// NormaliseGoalLink mirrors vault-cli's normaliseGoalLink in its order.
func NormaliseGoalLink(link string) string {
	name := strings.TrimSpace(link)
	if strings.HasPrefix(name, "[[") {
		name = name[2:]
	}
	if strings.HasSuffix(name, "]]") {
		name = name[:len(name)-2]
	}
	for _, sep := range []string{"|", "#"} {
		if index := strings.Index(name, sep); index >= 0 {
			name = name[:index]
		}
	}
	if index := strings.LastIndex(name, "/"); index >= 0 {
		name = name[index+1:]
	}
	return strings.TrimSpace(name)
}

func strOf(value any) string {
	text, _ := value.(string)
	return text
}

func boolOf(value any) bool {
	switch typed := value.(type) {
	case bool:
		return typed
	case string:
		return typed != ""
	case float64:
		return typed != 0
	}
	return false
}

func listOf(value any) []any {
	switch typed := value.(type) {
	case []any:
		return typed
	case []string:
		out := make([]any, len(typed))
		for i, item := range typed {
			out[i] = item
		}
		return out
	}
	return nil
}

func stringList(value any) []string {
	items := listOf(value)
	if items == nil {
		if text, ok := value.(string); ok && text != "" {
			return []string{text}
		}
		return nil
	}
	out := make([]string, 0, len(items))
	for _, item := range items {
		if text, ok := item.(string); ok {
			out = append(out, text)
		}
	}
	return out
}

// PageGetter is the page source classify reads.
type PageGetter interface {
	Get(vault, title string) map[string]any
}

// OpenBlockers returns the page's blocked_by links that do not resolve closed.
func OpenBlockers(page map[string]any, index PageGetter) []string {
	var out []string
	for _, link := range stringList(page["blocked_by"]) {
		name := StripLink(link)
		if name == "" {
			continue
		}
		target := index.Get(strOf(page["vault"]), name)
		if target == nil || strOf(target["status"]) == "completed" {
			continue
		}
		out = append(out, name)
	}
	return out
}

// ChainEnds follows blocked_by to rows nothing further blocks.
func ChainEnds(vault, name string, index PageGetter, path []string) ([]string, [][]string) {
	for _, p := range path {
		if p == name {
			start := 0
			for i, item := range path {
				if item == name {
					start = i
					break
				}
			}
			loop := append(append([]string{}, path[start:]...), name)
			return nil, [][]string{loop}
		}
	}
	page := index.Get(vault, name)
	if page == nil || strOf(page["kind"]) != "task" || containsStr(Closed, strOf(page["status"])) {
		return []string{name}, nil
	}
	nxt := OpenBlockers(page, index)
	if len(nxt) == 0 {
		return []string{name}, nil
	}
	var ends []string
	var cycles [][]string
	for _, child := range nxt {
		e, c := ChainEnds(vault, child, index, append(append([]string{}, path...), name))
		ends = append(ends, e...)
		cycles = append(cycles, c...)
	}
	return ends, cycles
}

func containsStr(values []string, target string) bool {
	for _, value := range values {
		if value == target {
			return true
		}
	}
	return false
}

// ApprovalSubjects returns managed_by then goals, or (no goal).
func ApprovalSubjects(page map[string]any) []string {
	var out []string
	if text, ok := page["managed_by"].(string); ok {
		if name := NormaliseGoalLink(text); name != "" {
			out = append(out, name)
		}
	}
	for _, goal := range stringList(page["goals"]) {
		if name := NormaliseGoalLink(goal); name != "" {
			out = append(out, name)
		}
	}
	if len(out) == 0 {
		return []string{"(no goal)"}
	}
	return out
}

func anyLiveManager(page map[string]any, subjects []string, managerOf func(string, string) bool) bool {
	if managerOf == nil {
		return false
	}
	vault := strOf(page["vault"])
	for _, subject := range subjects {
		if managerOf(vault, subject) {
			return true
		}
	}
	return false
}

func parked(page map[string]any, now time.Time) string {
	value := strOf(page["defer_date"])
	state, _, _ := pkg.DeferState(context.Background(), value, now)
	if state == pkg.DeferDeferred {
		return "deferred until " + pkg.Display(context.Background(), value)
	}
	if state == pkg.DeferInvalid {
		return "defer_date " + pyRepr(value) + " is unreadable — withheld"
	}
	return ""
}

func pyRepr(value string) string {
	if !strings.Contains(value, "'") {
		return "'" + value + "'"
	}
	if !strings.Contains(value, `"`) {
		return `"` + value + `"`
	}
	return "'" + strings.ReplaceAll(value, "'", `\'`) + "'"
}

// ActionFor returns one action per end-of-chain blocker.
func ActionFor(page map[string]any, censusReason string, live map[string]bool,
	managerOf func(string, string) bool, now time.Time) (string, string) {
	if page == nil {
		return "check", "no open page of that name in vault-api, while the census reads it open"
	}
	if strOf(page["kind"]) == "goal" {
		return "goal", "a goal page; its own manager drives it"
	}
	status := strOf(page["status"])
	phase := strOf(page["phase"])
	if status == "aborted" {
		return "drop blocker", "aborted, so it can never complete; remove the edge (the round never does)"
	}
	if status == "hold" || status == "backlog" || status == "next" {
		return "decide", "status " + status + "; nothing is running it"
	}
	session := strOf(page["claude_session_id"])
	if session != "" && live[session] {
		return "", "live"
	}
	if censusReason == "progress-stalled" {
		return "stalled", "flagged, opened, and its progress stalled; the wrapper's stall card owns it"
	}
	if phase == "todo" || phase == "" {
		if boolOf(page["flag"]) {
			return "approval card", "flagged and awaiting approval; approve it on the flagged batch card"
		}
		if strOf(page["approved_at"]) != "" || strOf(page["approved_by"]) != "" {
			return "check", "carries an approval but is still at phase todo"
		}
		if why := parked(page, now); why != "" {
			return "parked", why
		}
		subjects := ApprovalSubjects(page)
		if managerOf != nil && !anyLiveManager(page, subjects, managerOf) {
			return "needs manager", "no live manager for " + subjects[0]
		}
		return "approve", "unapproved at phase todo"
	}
	if phase == "ai_review" || phase == "human_review" {
		return "decide", "phase " + phase + "; it waits on a review, not a session"
	}
	if phase == "done" {
		return "check", "phase done while its status is still open"
	}
	if why := parked(page, now); why != "" {
		return "parked", why
	}
	return "open", "approved (phase " + phase + ") with no live session"
}

// Slot is the worker count and target.
type Slot struct {
	Count  *int `json:"count"`
	Target any  `json:"target"`
}

// Plan is the classify output.
type Plan struct {
	BlockedRows int       `json:"blocked_rows"`
	RawBlockers int       `json:"raw_blockers"`
	EndBlockers int       `json:"end_blockers"`
	Claimed     int       `json:"claimed"`
	Blockers    []Blocker `json:"blockers"`
	Cycles      []Cycle   `json:"cycles"`
	Slot        *Slot     `json:"slot"`
	RowCard     bool      `json:"row_card,omitempty"`
	// OpenedSkipped is the number of open rows dropped by DropOpenedOpen because they were
	// already queued or opened in the previous round; 0 when none were dropped.
	OpenedSkipped int `json:"-"`
}

// Blocker is one end-of-chain blocker.
type Blocker struct {
	Vault         string   `json:"vault"`
	Name          string   `json:"name"`
	Kind          string   `json:"kind"`
	Status        string   `json:"status"`
	Phase         string   `json:"phase"`
	Assignee      string   `json:"assignee"`
	Action        string   `json:"action"`
	Why           string   `json:"why"`
	Frees         []string `json:"frees"`
	FreesLive     []string `json:"frees_live"`
	OwnManager    string   `json:"own_manager"`
	FreedManagers []string `json:"freed_managers"`
}

// Cycle is one blocked_by loop.
type Cycle struct {
	Vault string   `json:"vault"`
	Loop  []string `json:"loop"`
}

// Classify builds one plan per census.
func Classify(census map[string]any, index PageGetter, live map[string]bool,
	managerOf func(string, string) bool, now time.Time, slot *Slot) *Plan {
	rows := mapList(census["rows"])
	reasons := map[string]any{}
	censusLive := map[string]bool{}
	for _, row := range rows {
		vault := strOf(row["vault"])
		name := strOf(row["name"])
		reasons[vault+"\x00"+name] = row["reason"]
		if strOf(row["reason"]) == "not-absent" {
			censusLive[vault+"\x00"+name] = true
		}
	}
	raw := map[string]map[string]bool{}
	for _, row := range rows {
		if strOf(row["reason"]) != "blocked" {
			continue
		}
		vault := strOf(row["vault"])
		waitingOn, _ := row["waiting_on"].(map[string]any)
		var blockers []any
		if waitingOn != nil {
			blockers = listOf(waitingOn["blockers"])
		}
		for _, link := range blockers {
			b := StripLink(strOf(link))
			if b == "" || censusLive[vault+"\x00"+b] {
				continue
			}
			key := vault + "\x00" + b
			if raw[key] == nil {
				raw[key] = map[string]bool{}
			}
			raw[key][strOf(row["name"])] = true
		}
	}
	rawKeys := make([]string, 0, len(raw))
	for key := range raw {
		rawKeys = append(rawKeys, key)
	}
	sort.Strings(rawKeys)
	ends := map[string]map[string]bool{}
	var cycles []Cycle
	for _, key := range rawKeys {
		parts := strings.SplitN(key, "\x00", 2)
		vault, b := parts[0], parts[1]
		e, c := ChainEnds(vault, b, index, nil)
		for _, loop := range c {
			cycles = append(cycles, Cycle{Vault: vault, Loop: loop})
		}
		for _, name := range e {
			endKey := vault + "\x00" + name
			if ends[endKey] == nil {
				ends[endKey] = map[string]bool{}
			}
			for freed := range raw[key] {
				ends[endKey][freed] = true
			}
		}
	}
	endKeys := make([]string, 0, len(ends))
	for key := range ends {
		endKeys = append(endKeys, key)
	}
	sort.Strings(endKeys)
	blockers := make([]Blocker, 0, len(endKeys))
	claimed := 0
	for _, key := range endKeys {
		parts := strings.SplitN(key, "\x00", 2)
		vault, name := parts[0], parts[1]
		if censusLive[key] {
			claimed++
			continue
		}
		page := index.Get(vault, name)
		var reason string
		if value, ok := reasons[key]; ok && value != nil {
			reason = strOf(value)
		}
		action, why := ActionFor(page, reason, live, managerOf, now)
		if action == "" {
			claimed++
			continue
		}
		freed := sortedSet(ends[key])
		pageKind := "task"
		pageStatus, pagePhase, pageAssignee, own := "", "", "", ""
		if page != nil {
			if kind := strOf(page["kind"]); kind != "" {
				pageKind = kind
			}
			pageStatus = strOf(page["status"])
			pagePhase = strOf(page["phase"])
			pageAssignee = strOf(page["assignee"])
			own = strOf(page["claude_session_id"])
		}
		freesLive := []string{}
		for _, f := range freed {
			s := strOf(index.Get(vault, f)["claude_session_id"])
			if s != "" && live[s] && !containsStr(freesLive, f) {
				freesLive = append(freesLive, f)
			}
		}
		sort.Strings(freesLive)
		freedManagersSet := map[string]bool{}
		for _, f := range freed {
			s := strOf(index.Get(vault, f)["claude_session_id"])
			if s != "" && live[s] {
				freedManagersSet[s] = true
			}
		}
		ownManager := ""
		if own != "" && live[own] {
			ownManager = own
		}
		blockers = append(blockers, Blocker{
			Vault: vault, Name: name, Kind: pageKind, Status: pageStatus, Phase: pagePhase,
			Assignee: pageAssignee, Action: action, Why: why, Frees: freed,
			FreesLive: freesLive, OwnManager: ownManager, FreedManagers: sortedSet(freedManagersSet),
		})
	}
	sort.SliceStable(blockers, func(i, j int) bool {
		ai, aj := indexOf(Actions, blockers[i].Action), indexOf(Actions, blockers[j].Action)
		if ai != aj {
			return ai < aj
		}
		return blockers[i].Name < blockers[j].Name
	})
	seen := map[string]bool{}
	uniqCycles := []Cycle{}
	for _, cycle := range cycles {
		loopSet := map[string]bool{}
		for _, name := range cycle.Loop {
			loopSet[name] = true
		}
		key := cycle.Vault + "\x00" + strings.Join(sortedSet(loopSet), "\x00")
		if seen[key] {
			continue
		}
		seen[key] = true
		uniqCycles = append(uniqCycles, cycle)
	}
	blockedRowSet := map[string]bool{}
	for _, freed := range raw {
		for name := range freed {
			blockedRowSet[name] = true
		}
	}
	return &Plan{
		BlockedRows: len(blockedRowSet),
		RawBlockers: len(raw),
		EndBlockers: len(blockers),
		Claimed:     claimed,
		Blockers:    blockers,
		Cycles:      uniqCycles,
		Slot:        slot,
	}
}

func indexOf(values []string, target string) int {
	for i, value := range values {
		if value == target {
			return i
		}
	}
	return len(values)
}

func mapList(value any) []map[string]any {
	items := listOf(value)
	out := make([]map[string]any, 0, len(items))
	for _, item := range items {
		if row, ok := item.(map[string]any); ok {
			out = append(out, row)
		}
	}
	return out
}

func sortedSet(set map[string]bool) []string {
	out := make([]string, 0, len(set))
	for key := range set {
		out = append(out, key)
	}
	sort.Strings(out)
	return out
}

// RowCardOptions returns the option pair and recommendation for one operator row.
func RowCardOptions(row Blocker) ([]string, string) {
	if row.Action == "approve" {
		return []string{"approve and open", "not now"}, "approve and open"
	}
	status := row.Status
	phase := row.Phase
	label := status
	if phase == "ai_review" || phase == "human_review" {
		label = phase
	} else if label == "" {
		label = phase
		if label == "" {
			label = "it is"
		}
	}
	return []string{"start now", "leave as " + label}, "start now"
}

// SlotFree is true only when a live count is under a known target.
func SlotFree(slot *Slot) bool {
	if slot == nil || slot.Count == nil {
		return false
	}
	if text, ok := slot.Target.(string); ok && text == "unlimited" {
		return true
	}
	switch target := slot.Target.(type) {
	case int:
		return *slot.Count < target
	case float64:
		return *slot.Count < int(target)
	}
	return false
}

// SlotLine is the recommendation sentence.
func SlotLine(slot *Slot, recommended string) string {
	if slot == nil || slot.Count == nil || slot.Target == nil {
		return "The worker count or target could not be read, so nothing is recommended."
	}
	count := *slot.Count
	targetText := targetString(slot.Target)
	if SlotFree(slot) {
		return "A session slot is free (" + itoa(count) + " of " + targetText + " workers), so `" + recommended + "` is recommended."
	}
	return "No session slot is free (" + itoa(count) + " of " + targetText + " workers), so nothing is recommended."
}

func itoa(value int) string { return strconv.Itoa(value) }

func targetString(target any) string {
	switch value := target.(type) {
	case string:
		return value
	case int:
		return intToString(value)
	case float64:
		return intToString(int(value))
	}
	return ""
}

func intToString(value int) string { return strconv.Itoa(value) }

// FreedLabel names why freeing a row matters.
func FreedLabel(row Blocker, name string) string {
	if containsStr(row.FreesLive, name) {
		return name + " (running, cannot continue without it)"
	}
	return name + " (flagged, waiting)"
}

// RowCardPayload builds one row's card body: what starting it frees, what it is, and what each
// option does. The first line is the causal fact — starting this row is what frees the flagged
// rows waiting on it — because that is the consequence the operator is deciding about; the row's
// own state (its status, or why it waits) is the second clause, never the headline.
func RowCardPayload(row Blocker, slot *Slot) string {
	options, recommended := RowCardOptions(row)
	n := len(row.Frees)
	live := map[string]bool{}
	for _, f := range row.FreesLive {
		live[f] = true
	}
	ordered := append([]string{}, row.Frees...)
	sort.SliceStable(ordered, func(i, j int) bool {
		if live[ordered[i]] != live[ordered[j]] {
			return live[ordered[i]]
		}
		return ordered[i] < ordered[j]
	})
	limit := len(ordered)
	if limit > 3 {
		limit = 3
	}
	labels := make([]string, 0, limit)
	for _, f := range ordered[:limit] {
		labels = append(labels, FreedLabel(row, f))
	}
	freed := strings.Join(labels, ", ")
	if n > 3 {
		freed += " +" + intToString(n-3) + " more"
	}
	effect := "approves it and opens it"
	if row.Action != "approve" {
		effect = "sets it in_progress and opens it"
	}
	plural := "s"
	if n == 1 {
		plural = ""
	}
	verb := "Start"
	if row.Action == "approve" {
		verb = "Approve"
	}
	payload := verb + " " + row.Name + " to unblock " + intToString(n) + " row" + plural
	if freed != "" {
		payload += ": " + freed + "."
	} else {
		payload += "."
	}
	payload += "\n`" + recommended + "` " + effect + " — " + row.Why + "."
	payload += "\n`" + options[1] + "` leaves the row and its " + intToString(n) + " blocked row" + plural + " as they are."
	payload += "\n" + SlotLine(slot, recommended)
	return payload
}

// RowCardKey is one dedup key per row and action.
func RowCardKey(row Blocker) string {
	raw := row.Vault + "|" + row.Name + "|" + row.Action
	sum := sha256.Sum256([]byte(raw))
	return "flagged-row-card:" + hex.EncodeToString(sum[:])[:16]
}

// RowCard is one operator card.
type RowCard struct {
	Vault       string   `json:"vault"`
	Name        string   `json:"name"`
	Action      string   `json:"action"`
	Status      string   `json:"status"`
	Phase       string   `json:"phase"`
	Options     []string `json:"options"`
	Recommend   string   `json:"recommend"`
	Payload     string   `json:"payload"`
	Frees       []string `json:"frees"`
	DedupKey    string   `json:"dedup_key"`
	LivenessRef string   `json:"liveness_ref"`
	SubjectPage string   `json:"subject_page"`
}

// RowCards returns the operator cards this plan posts.
func RowCards(plan *Plan) []RowCard {
	rows := make([]Blocker, 0)
	for _, b := range plan.Blockers {
		if containsStr(OperatorKinds, b.Action) {
			rows = append(rows, b)
		}
	}
	sort.SliceStable(rows, func(i, j int) bool {
		if len(rows[i].Frees) != len(rows[j].Frees) {
			return len(rows[i].Frees) > len(rows[j].Frees)
		}
		return rows[i].Name < rows[j].Name
	})
	room := SlotFree(plan.Slot)
	out := make([]RowCard, 0, len(rows))
	for _, b := range rows {
		options, recommended := RowCardOptions(b)
		if !room {
			recommended = ""
		}
		liveness := ""
		if len(b.FreedManagers) > 0 {
			liveness = "owner:" + b.FreedManagers[0]
		}
		subject := ""
		if b.Vault != "" {
			subject = "task:" + b.Vault + ":" + b.Name
		}
		frees := b.Frees
		if frees == nil {
			frees = []string{}
		}
		out = append(out, RowCard{
			Vault: b.Vault, Name: b.Name, Action: b.Action, Status: b.Status, Phase: b.Phase,
			Options: options, Recommend: recommended, Payload: RowCardPayload(b, plan.Slot),
			Frees: frees, DedupKey: RowCardKey(b), LivenessRef: liveness, SubjectPage: subject,
		})
	}
	return out
}

// OpenRow is one open request.
type OpenRow struct {
	Vault string `json:"vault"`
	Name  string `json:"name"`
}

// MessageRow is one SendMessage target.
type MessageRow struct {
	Vault  string   `json:"vault"`
	Name   string   `json:"name"`
	Action string   `json:"action"`
	Why    string   `json:"why"`
	Frees  []string `json:"frees"`
	To     []string `json:"to"`
}

// FallbackRow is one row escalated to the Fleet Manager.
type FallbackRow struct {
	Vault  string   `json:"vault"`
	Name   string   `json:"name"`
	Action string   `json:"action"`
	Why    string   `json:"why"`
	Frees  []string `json:"frees"`
}

// SilentRow is one row already carded elsewhere or parked.
type SilentRow struct {
	Vault  string `json:"vault"`
	Name   string `json:"name"`
	Action string `json:"action"`
}

// RenderOnlyRow is one check row.
type RenderOnlyRow struct {
	Vault string `json:"vault"`
	Name  string `json:"name"`
	Why   string `json:"why"`
}

// Routing is what the round does with every non-operator row.
type Routing struct {
	Open       []OpenRow       `json:"open"`
	Message    []MessageRow    `json:"message"`
	Fallback   []FallbackRow   `json:"fallback"`
	Silent     []SilentRow     `json:"silent"`
	RenderOnly []RenderOnlyRow `json:"render_only"`
	// Decide are the `decide` rows the fleet tier starts itself: set
	// `status: in_progress` and open it. No operator card — two-way.
	Decide []OpenRow `json:"decide"`
}

// Route returns the routing plan.
func Route(plan *Plan) Routing {
	out := Routing{
		Open: []OpenRow{}, Message: []MessageRow{}, Fallback: []FallbackRow{},
		Silent: []SilentRow{}, RenderOnly: []RenderOnlyRow{}, Decide: []OpenRow{},
	}
	for _, b := range plan.Blockers {
		if containsStr(OperatorKinds, b.Action) {
			continue
		}
		switch b.Action {
		case "open":
			out.Open = append(out.Open, OpenRow{Vault: b.Vault, Name: b.Name})
		case "decide":
			out.Decide = append(out.Decide, OpenRow{Vault: b.Vault, Name: b.Name})
		case "goal", "drop blocker":
			var targets []string
			if b.Action == "goal" {
				if b.OwnManager != "" {
					targets = []string{b.OwnManager}
				}
			} else {
				targets = append(targets, b.FreedManagers...)
			}
			sort.Strings(targets)
			targets = uniqueStrings(targets)
			frees := b.Frees
			if frees == nil {
				frees = []string{}
			}
			if len(targets) > 0 {
				out.Message = append(out.Message, MessageRow{Vault: b.Vault, Name: b.Name, Action: b.Action, Why: b.Why, Frees: frees, To: targets})
			} else {
				out.Fallback = append(out.Fallback, FallbackRow{Vault: b.Vault, Name: b.Name, Action: b.Action, Why: b.Why, Frees: frees})
			}
		case "needs manager":
			frees := b.Frees
			if frees == nil {
				frees = []string{}
			}
			out.Fallback = append(out.Fallback, FallbackRow{Vault: b.Vault, Name: b.Name, Action: b.Action, Why: b.Why, Frees: frees})
		case "stalled", "approval card", "parked":
			out.Silent = append(out.Silent, SilentRow{Vault: b.Vault, Name: b.Name, Action: b.Action})
		default:
			out.RenderOnly = append(out.RenderOnly, RenderOnlyRow{Vault: b.Vault, Name: b.Name, Why: b.Why})
		}
	}
	return out
}

func uniqueStrings(values []string) []string {
	out := make([]string, 0, len(values))
	for _, v := range values {
		if v != "" && !containsStr(out, v) {
			out = append(out, v)
		}
	}
	return out
}

// CheckLines is one vault|name|why line per check row.
func CheckLines(plan *Plan) []string {
	r := Route(plan)
	out := make([]string, 0, len(r.RenderOnly))
	for _, b := range r.RenderOnly {
		out = append(out, b.Vault+"|"+b.Name+"|"+b.Why)
	}
	return out
}

// RenderLines is the round's flagged drive report.
func RenderLines(plan *Plan) []string {
	r := Route(plan)
	lines := []string{
		"flagged drive: " + intToString(len(RowCards(plan))) + " operator card(s), " +
			intToString(len(r.Open)) + " open request(s), " +
			intToString(len(r.Decide)) + " decide row(s), " +
			intToString(len(r.Message)) + " message(s), " +
			intToString(len(r.Fallback)) + " fallback card(s), " +
			intToString(len(r.RenderOnly)) + " check row(s)",
	}
	if plan.OpenedSkipped > 0 {
		lines = append(lines, "  already opened: "+intToString(plan.OpenedSkipped)+" row(s) opened last round, not listed")
	}
	for _, b := range r.RenderOnly {
		lines = append(lines, "  check: "+b.Name+" — "+b.Why)
	}
	for _, b := range r.Fallback {
		lines = append(lines, "  no manager: "+b.Name+" — "+b.Action+", escalate to the Fleet Manager")
	}
	for _, b := range plan.Blockers {
		if b.Action == "parked" {
			lines = append(lines, "  parked: "+b.Name+" — "+b.Why)
		}
	}
	for _, c := range plan.Cycles {
		lines = append(lines, "  cycle, no action: "+strings.Join(c.Loop, " -> "))
	}
	return lines
}

var (
	yesPattern      = regexp.MustCompile(`(?i)^\s*(y|yes|ok|all|go|approve( all)?)\s*[.!]?\s*$`)
	kindPattern     = regexp.MustCompile(`(?i)^\s*(text|option|options|skip)\s*:\s*`)
	negationPattern = regexp.MustCompile(`(?i)\b(no|not|none|nothing|don'?t|skip|cancel)\b`)
)

// Interpret reads an answer against the plan.
func Interpret(plan *Plan, answer string) (string, []Blocker) {
	text := answer
	if match := kindPattern.FindStringSubmatchIndex(text); match != nil {
		kind := strings.ToLower(text[match[2]:match[3]])
		if kind == "skip" {
			return "declined", nil
		}
		text = text[match[1]:]
	}
	if strings.ToLower(strings.TrimSpace(text)) == "skip" {
		return "declined", nil
	}
	if strings.TrimSpace(text) == "" {
		return "unmatched", nil
	}
	if plan.RowCard {
		if len(plan.Blockers) == 0 {
			return "unmatched", nil
		}
		return interpretRowCard(plan.Blockers[0], text)
	}
	var acted []struct {
		index int
		row   Blocker
	}
	for i, b := range plan.Blockers {
		if containsStr(Acted, b.Action) {
			acted = append(acted, struct {
				index int
				row   Blocker
			}{i + 1, b})
		}
	}
	if len(acted) == 0 {
		return "declined", nil
	}
	if yesPattern.MatchString(text) {
		rows := make([]Blocker, 0, len(acted))
		for _, a := range acted {
			rows = append(rows, a.row)
		}
		if len(rows) == 0 {
			return "unmatched", nil
		}
		return "confirmed", rowsFor(rows)
	}
	rest := strings.ToLower(text)
	named := map[int]bool{}
	type indexed struct {
		index int
		name  string
	}
	byLen := make([]indexed, 0, len(plan.Blockers))
	for i, b := range plan.Blockers {
		byLen = append(byLen, indexed{i + 1, b.Name})
	}
	sort.SliceStable(byLen, func(i, j int) bool { return len(byLen[i].name) > len(byLen[j].name) })
	for _, item := range byLen {
		if updated, found := removeWordInsensitive(rest, item.name); found {
			named[item.index] = true
			rest = updated
		}
	}
	if negationPattern.MatchString(rest) {
		return "declined", nil
	}
	numbers := extractNumbers(rest)
	var rows []Blocker
	for _, a := range acted {
		if named[a.index] || numbers[a.index] {
			rows = append(rows, a.row)
		}
	}
	if len(rows) == 0 {
		return "unmatched", nil
	}
	return "confirmed", rowsFor(rows)
}

func isWordRune(r rune) bool {
	return r == '_' || (r >= '0' && r <= '9') || (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z')
}

// removeWordInsensitive removes every occurrence of name bounded by non-word characters,
// replacing each with a space (Python's `(?<!\w)name(?!\w)` substitution).
func removeWordInsensitive(text, name string) (string, bool) {
	if name == "" {
		return text, false
	}
	runes := []rune(text)
	needle := []rune(strings.ToLower(name))
	var out []rune
	found := false
	i := 0
	for i < len(runes) {
		if i+len(needle) <= len(runes) && strings.ToLower(string(runes[i:i+len(needle)])) == string(needle) {
			leftOK := i == 0 || !isWordRune(runes[i-1])
			rightOK := i+len(needle) == len(runes) || !isWordRune(runes[i+len(needle)])
			if leftOK && rightOK {
				out = append(out, ' ')
				i += len(needle)
				found = true
				continue
			}
		}
		out = append(out, runes[i])
		i++
	}
	if !found {
		return text, false
	}
	return string(out), true
}

func extractNumbers(text string) map[int]bool {
	out := map[int]bool{}
	runes := []rune(text)
	isWord := func(r rune) bool {
		return r == '_' || r == '-' || (r >= '0' && r <= '9') || (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z')
	}
	for i := 0; i < len(runes); {
		if runes[i] < '0' || runes[i] > '9' {
			i++
			continue
		}
		j := i
		for j < len(runes) && runes[j] >= '0' && runes[j] <= '9' {
			j++
		}
		length := j - i
		leftOK := i == 0 || !isWord(runes[i-1])
		rightOK := j == len(runes) || !isWord(runes[j])
		if length >= 1 && length <= 3 && leftOK && rightOK {
			n, _ := strconv.Atoi(string(runes[i:j]))
			out[n] = true
		}
		i = j
	}
	return out
}

func interpretRowCard(row Blocker, text string) (string, []Blocker) {
	options, _ := RowCardOptions(row)
	norm := strings.ToLower(strings.TrimRight(strings.Join(strings.Fields(text), " "), ".!"))
	if norm == strings.ToLower(options[0]) {
		return "confirmed", rowsFor([]Blocker{row})
	}
	if norm == strings.ToLower(options[1]) {
		return "declined", nil
	}
	if yesPattern.MatchString(text) {
		return "confirmed", rowsFor([]Blocker{row})
	}
	if negationPattern.MatchString(text) {
		return "declined", nil
	}
	if strings.Contains(norm, strings.ToLower(row.Name)) {
		return "confirmed", rowsFor([]Blocker{row})
	}
	return "unmatched", nil
}

func rowsFor(blockers []Blocker) []Blocker {
	out := make([]Blocker, 0, len(blockers))
	for _, b := range blockers {
		out = append(out, Blocker{
			Vault: b.Vault, Name: b.Name, Action: b.Action,
			Assignee: b.Assignee, Status: b.Status, Phase: b.Phase,
		})
	}
	return out
}

// Confirm returns the rows an answer confirms.
func Confirm(plan *Plan, answer string) []Blocker {
	_, rows := Interpret(plan, answer)
	return rows
}

var answerTailPattern = regexp.MustCompile(`^(ANSWERED_BY|ANSWERED_CLIENT|ANSWERED_AT):`)

// ParsePoll maps attention-ask poll output to (state, answer).
func ParsePoll(out string) (string, string) {
	lines := splitLines(out)
	if len(lines) == 0 {
		return "unreadable", ""
	}
	head := lines[0]
	if strings.HasPrefix(head, "ANSWERED:") {
		body := []string{strings.TrimSpace(head[len("ANSWERED:"):])}
		for _, line := range lines[1:] {
			if answerTailPattern.MatchString(line) {
				break
			}
			body = append(body, line)
		}
		return "answered", strings.TrimSpace(strings.Join(body, "\n"))
	}
	token := strings.TrimSpace(strings.SplitN(head, ":", 2)[0])
	if token == "DECLINED" || token == "HIDDEN" {
		return "declined", ""
	}
	if token == "FAILED" && strings.Contains(head, "no such item") {
		return "gone", ""
	}
	return "open", ""
}

// StaleReason returns why an answered row must not be acted on, or "".
func StaleReason(row Blocker, page map[string]any, live map[string]bool) string {
	if page == nil {
		return "the row no longer resolves open"
	}
	session := strOf(page["claude_session_id"])
	if session != "" && live[session] {
		return "it now has a live session"
	}
	if row.Action == "approve" {
		if boolOf(page["flag"]) {
			return "it is now flagged, so the flagged batch card owns its approval"
		}
		if strOf(page["phase"]) != row.Phase {
			return "its phase is now " + orNone(strOf(page["phase"]))
		}
		return ""
	}
	if row.Action == "decide" {
		if strOf(page["status"]) != row.Status {
			return "its status is now " + orNone(strOf(page["status"]))
		}
		if strOf(page["phase"]) != row.Phase {
			return "its phase is now " + orNone(strOf(page["phase"]))
		}
		return ""
	}
	return ""
}

func orNone(value string) string {
	if value == "" {
		return "(none)"
	}
	return value
}

func splitLines(text string) []string {
	if text == "" {
		return nil
	}
	lines := strings.Split(text, "\n")
	if strings.HasSuffix(text, "\n") {
		lines = lines[:len(lines)-1]
	}
	return lines
}
