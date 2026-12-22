// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package incidentledger

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/bborbe/claude-supervisor/pkg/driveledger"
)

type driveObs struct {
	verdict any
	streak  int
}

func streakOf(row map[string]any) int {
	value := row["unverifiable_streak"]
	if !truthy(value) {
		return 0
	}
	switch v := value.(type) {
	case json.Number:
		f, err := v.Float64()
		if err != nil {
			return 0
		}
		return int(f)
	case float64:
		return int(v)
	case int:
		return v
	case string:
		parsed, err := json.Number(strings.TrimSpace(v)).Float64()
		if err != nil {
			return 0
		}
		return int(parsed)
	default:
		return 0
	}
}

// ReadDriveLedger reads the fleet-drive ledger's verdicts and streaks.
func ReadDriveLedger(path string) (map[string]driveObs, *RefusalError) {
	raw, err := os.ReadFile(path) //nolint:gosec // G703: the ledger path is the caller's own state file
	if err != nil {
		if os.IsNotExist(err) {
			return map[string]driveObs{}, nil
		}
		return nil, &RefusalError{Reason: fmt.Sprintf("%s is unreadable (%s); refusing to read it as no stalls", path, pythonErrText(err))}
	}
	decoded, ok := decodeJSON(string(raw))
	if !ok {
		return nil, &RefusalError{Reason: fmt.Sprintf("%s is unreadable (Expecting value: line 1 column 1 (char 0)); refusing to read it as no stalls", path)}
	}
	data, ok := decoded.(map[string]any)
	if !ok {
		return nil, &RefusalError{Reason: fmt.Sprintf("%s is not a drive ledger", path)}
	}
	observed := map[string]driveObs{}
	driveObsFromEntries(data, observed)
	driveObsFromLegacy(data, observed)
	return observed, nil
}

func driveObsFromEntries(data map[string]any, observed map[string]driveObs) {
	entries, ok := data["entries"].([]any)
	if !ok {
		return
	}
	for _, rawRow := range entries {
		row, ok := rawRow.(map[string]any)
		if !ok {
			continue
		}
		sid := AsSessionID(row["session_id"])
		if sid != "" {
			observed[sid] = driveObs{verdict: row["verdict"], streak: streakOf(row)}
		}
	}
}

func driveObsFromLegacy(data map[string]any, observed map[string]driveObs) {
	for key, rawRow := range data {
		if key == "entries" {
			continue
		}
		row, ok := rawRow.(map[string]any)
		if !ok {
			continue
		}
		var sidValue any = key
		if truthy(row["sid"]) {
			sidValue = row["sid"]
		} else if truthy(row["session_id"]) {
			sidValue = row["session_id"]
		}
		sid := AsSessionID(sidValue)
		if sid != "" {
			if _, exists := observed[sid]; !exists {
				observed[sid] = driveObs{verdict: row["verdict"], streak: streakOf(row)}
			}
		}
	}
}

// StallArgs are the arguments for `stall`.
type StallArgs struct {
	DriveLedger string
	RoundID     string
	DryRun      bool
}

type eligibleStall struct {
	sid    string
	streak int
}

// defaultDriveLedgerPath resolves the fleet-drive ledger the stall scan reads:
// `SUPERVISOR_DRIVE_LEDGER`, else the moved ledger, with the pre-move
// `~/.claude/state/fleet-drive/ledger.json` as a read fallback when the moved
// file does not exist yet.
func defaultDriveLedgerPath() string {
	current := driveledger.LedgerPath()
	if os.Getenv("SUPERVISOR_DRIVE_LEDGER") != "" || current == "" {
		return current
	}
	if _, err := os.Stat(current); err == nil {
		return current
	}
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return current
	}
	legacy := filepath.Join(home, ".claude", "state", "fleet-drive", "ledger.json")
	if _, err := os.Stat(legacy); err == nil {
		return legacy
	}
	return current
}

// CmdStall opens a stall incident for every session the drive leg has called stalled.
func CmdStall(args StallArgs, out, errOut io.Writer) int {
	required := StallRounds()
	driveLedger := args.DriveLedger
	if driveLedger == "" {
		driveLedger = defaultDriveLedgerPath()
	}
	observed, refusal := ReadDriveLedger(driveLedger)
	if refusal != nil {
		return Refuse(refusal.Reason, errOut)
	}
	if len(observed) == 0 {
		fmt.Fprintf(out, "no session has stalled for %d consecutive rounds\n", required)
		return 0
	}
	live := LiveSessions(errOut)
	if live == nil {
		WarnLivenessUnavailable("opening", errOut)
	}
	eligible, gone := collectStallEligible(observed, required, live)
	if len(gone) > 0 {
		fmt.Fprintf(out, "skipped %d gone session(s) past the threshold: %s\n", len(gone), BoundedNames(gone, 5))
	}
	opened := openStallIncidents(eligible, args, out, errOut)
	if opened < 0 {
		return REFUSED
	}
	if opened == 0 && len(gone) == 0 {
		fmt.Fprintf(out, "no session has stalled for %d consecutive rounds\n", required)
	}
	return 0
}

func collectStallEligible(observed map[string]driveObs, required int, live map[string]bool) ([]eligibleStall, []string) {
	var eligible []eligibleStall
	var gone []string
	sids := make([]string, 0, len(observed))
	for sid := range observed {
		sids = append(sids, sid)
	}
	sort.Strings(sids)
	for _, sid := range sids {
		row := observed[sid]
		verdict, _ := row.verdict.(string)
		if verdict != "unverifiable" || row.streak < required {
			continue
		}
		if live != nil && !live[sid] {
			gone = append(gone, fmt.Sprintf("%s(%d)", sid, row.streak))
			continue
		}
		eligible = append(eligible, eligibleStall{sid: sid, streak: row.streak})
	}
	sort.SliceStable(eligible, func(i, j int) bool {
		if eligible[i].streak != eligible[j].streak {
			return eligible[i].streak > eligible[j].streak
		}
		return eligible[i].sid < eligible[j].sid
	})
	return eligible, gone
}

func openStallIncidents(eligible []eligibleStall, args StallArgs, out, errOut io.Writer) int {
	budget := IncidentBudget()
	opened := 0
	code := withLedger(errOut, func(data map[string]any) int {
		for _, item := range eligible {
			key := DedupKey(item.sid, "stall")
			if FindOpen(incidentsOf(data), key) != nil {
				fmt.Fprintf(out, "already open %s (streak %d)\n", key, item.streak)
				continue
			}
			if opened >= budget {
				fmt.Fprintf(out, "held back %s (streak %d): the round's budget of %d is spent\n", item.sid, item.streak, budget)
				continue
			}
			incident := stallIncident(item, args.RoundID)
			data["incidents"] = append(incidentsOf(data), incident)
			opened++
			fmt.Fprintf(out, "opened %s (kind stall, streak %d, deadline %s)\n", key, item.streak, incident["deadline"])
		}
		if opened > 0 && !args.DryRun {
			if err := WriteLedger(data); err != nil {
				return Refuse(err.Error(), errOut)
			}
		}
		return 0
	})
	if code != 0 {
		return -1
	}
	return opened
}

func stallIncident(item eligibleStall, roundID string) map[string]any {
	at := Now()
	deadline := ""
	if openedAt := ParseTS(at); openedAt != nil {
		deadline = openedAt.Add(time.Duration(DeadlineSeconds()) * time.Second).Format(TS_FORMAT)
	}
	detected := "drive:unverifiable@" + at
	if roundID != "" {
		detected = "drive:unverifiable@" + roundID
	}
	return map[string]any{
		"dedup_key": DedupKey(item.sid, "stall"), "session_id": item.sid, "kind": "stall", "owner": item.sid,
		"opened_at": at, "deadline": deadline, "outcome": PENDING, "closed_at": nil,
		"detected_by": detected, "escalated_by": nil, "card_id": "", "resume_evidence": nil,
		"observations": item.streak,
	}
}

// ParseAnyTS parses the ISO shapes a transcript timestamp carries.
func ParseAnyTS(value any) *time.Time {
	if !truthy(value) {
		return nil
	}
	text := strings.TrimSpace(fmt.Sprint(value))
	text = strings.ReplaceAll(text, "Z", "+00:00")
	layouts := []string{
		"2006-01-02T15:04:05.999999999Z07:00",
		"2006-01-02 15:04:05.999999999Z07:00",
		"2006-01-02T15:04:05.999999999",
		"2006-01-02 15:04:05.999999999",
	}
	for _, layout := range layouts {
		if stamp, err := time.ParseInLocation(layout, text, time.UTC); err == nil {
			utc := stamp.UTC()
			return &utc
		}
	}
	return nil
}

// TranscriptFor resolves a session's transcript by id prefix.
func TranscriptFor(projectsRoot, sessionID string) *string {
	if projectsRoot == "" || sessionID == "" {
		return nil
	}
	prefix := sessionID
	if len(prefix) > 8 {
		prefix = prefix[:8]
	}
	matches, _ := filepath.Glob(filepath.Join(projectsRoot, "*", prefix+"*.jsonl"))
	sort.Strings(matches)
	if len(matches) == 0 {
		return nil
	}
	return &matches[0]
}

// ToolCallAfter returns the first tool call dated after since, read from the tail.
func ToolCallAfter(path string, since time.Time, limitBytes int64) (*time.Time, string) {
	if limitBytes == 0 {
		limitBytes = 262144
	}
	info, err := os.Stat(path)
	if err != nil {
		return nil, ""
	}
	handle, err := os.Open(path)
	if err != nil {
		return nil, ""
	}
	defer handle.Close()
	if info.Size() > limitBytes {
		if _, err := handle.Seek(info.Size()-limitBytes, io.SeekStart); err != nil {
			return nil, ""
		}
		data := make([]byte, limitBytes+1)
		n, _ := handle.Read(data)
		text := string(data[:n])
		if idx := strings.Index(text, "\n"); idx >= 0 {
			text = text[idx+1:]
		}
		return scanToolCallAfter(text, since)
	}
	data, err := io.ReadAll(handle)
	if err != nil {
		return nil, ""
	}
	return scanToolCallAfter(string(data), since)
}

func scanToolCallAfter(text string, since time.Time) (*time.Time, string) {
	for _, line := range splitLines(text) {
		decoded, ok := decodeJSON(line)
		if !ok {
			continue
		}
		record, ok := decoded.(map[string]any)
		if !ok || record["type"] != "assistant" {
			continue
		}
		stamp := ParseAnyTS(record["timestamp"])
		if stamp == nil || !stamp.After(since) {
			continue
		}
		if name, ok := firstToolUseName(record); ok {
			return stamp, name
		}
	}
	return nil, ""
}

func firstToolUseName(record map[string]any) (string, bool) {
	message, _ := record["message"].(map[string]any)
	content, _ := message["content"].([]any)
	for _, rawBlock := range content {
		block, ok := rawBlock.(map[string]any)
		if ok && block["type"] == "tool_use" {
			name, _ := block["name"].(string)
			if name == "" {
				name = "tool"
			}
			return name, true
		}
	}
	return "", false
}

// ResumeArgs are the arguments for `resume`.
type ResumeArgs struct {
	ProjectsRoot string
	DryRun       bool
}

// CmdResume closes every answered incident whose worker has since made a tool call.
func CmdResume(args ResumeArgs, out, errOut io.Writer) int {
	if args.ProjectsRoot == "" {
		return Refuse("resume needs --projects-root (~/.claude/projects)", errOut)
	}
	closed, wouldClose := 0, 0
	code := withLedger(errOut, func(data map[string]any) int {
		closed, wouldClose = applyResume(data, args, out)
		if closed > 0 && !args.DryRun {
			if err := WriteLedger(data); err != nil {
				return Refuse(err.Error(), errOut)
			}
		}
		return 0
	})
	if code != 0 {
		return code
	}
	if closed == 0 && wouldClose == 0 {
		fmt.Fprintln(out, "no verified resumes")
	}
	return 0
}

func applyResume(data map[string]any, args ResumeArgs, out io.Writer) (int, int) {
	closed, wouldClose := 0, 0
	for _, raw := range incidentsOf(data) {
		incident, ok := raw.(map[string]any)
		if !ok || getString(incident, "outcome") != PENDING {
			continue
		}
		evidence, outcome, ok := resumeEvidence(incident, args.ProjectsRoot)
		if !ok {
			continue
		}
		if args.DryRun {
			fmt.Fprintf(out, "would close %s (%s)\n", getString(incident, "dedup_key"), evidence)
			wouldClose++
			continue
		}
		incident["outcome"] = outcome
		incident["closed_at"] = Now()
		incident["resume_evidence"] = evidence
		closed++
		fmt.Fprintf(out, "closed %s on verified resume (outcome %s)\n", getString(incident, "dedup_key"), outcome)
	}
	return closed, wouldClose
}

func resumeEvidence(incident map[string]any, projectsRoot string) (string, string, bool) {
	answeredText := getString(incident, "answered_at")
	answeredAt := ParseTS(answeredText)
	if answeredAt == nil {
		return "", "", false
	}
	outcome := getString(incident, "answered_by")
	if !containsString(CLOSE_OUTCOMES, outcome) {
		return "", "", false
	}
	path := TranscriptFor(projectsRoot, getString(incident, "session_id"))
	if path == nil {
		return "", "", false
	}
	stamp, name := ToolCallAfter(*path, *answeredAt, 262144)
	if stamp == nil {
		return "", "", false
	}
	evidence := fmt.Sprintf("tool call %s at %s, after the answer at %s",
		name, stamp.Format(TS_FORMAT), answeredText)
	return evidence, outcome, true
}

func outcomeOf(incident map[string]any) string {
	outcome := getString(incident, "outcome")
	if outcome == "" {
		return PENDING
	}
	return outcome
}

func windowIncidents(incidents []any, days *int) []any {
	if days == nil {
		return incidents
	}
	now := ParseTS(Now())
	cutoff := now.Add(-time.Duration(*days) * 24 * time.Hour)
	var kept []any
	for _, raw := range incidents {
		incident, ok := raw.(map[string]any)
		if !ok {
			continue
		}
		opened := ParseTS(getString(incident, "opened_at"))
		if opened != nil && !opened.Before(cutoff) {
			kept = append(kept, incident)
		}
	}
	return kept
}

// ShareArgs are the arguments for `share`.
type ShareArgs struct {
	Days *int
}

// CmdShare prints the manager-resolved share over a window.
func CmdShare(args ShareArgs, out, errOut io.Writer) int {
	data, refusal := ReadLedger()
	if refusal != nil {
		return Refuse(refusal.Reason, errOut)
	}
	incidents := windowIncidents(incidentsOf(data), args.Days)
	var retired []any
	var active []any
	for _, raw := range incidents {
		if incident, ok := raw.(map[string]any); ok && outcomeOf(incident) == SKIPPED_GONE {
			retired = append(retired, incident)
		} else if ok {
			active = append(active, incident)
		}
	}
	total := len(active)
	counts := map[string]int{}
	for _, raw := range active {
		if incident, ok := raw.(map[string]any); ok {
			counts[outcomeOf(incident)]++
		}
	}
	resolved := counts[RESOLVED_BY_MANAGER]
	percent := 0.0
	if total > 0 {
		percent = 100.0 * float64(resolved) / float64(total)
	}
	window := "all time"
	if args.Days != nil {
		window = fmt.Sprintf("%d day(s)", *args.Days)
	}
	fmt.Fprintf(out, "window: %s\n", window)
	fmt.Fprintf(out, "total: %d\n", total)
	fmt.Fprintf(out, "resolved-by-manager: %d\n", resolved)
	fmt.Fprintf(out, "share: %.1f%%\n", percent)
	for _, outcome := range ALL_OUTCOMES {
		if outcome == SKIPPED_GONE {
			continue
		}
		fmt.Fprintf(out, "  %-12s %d\n", outcome, counts[outcome])
	}
	if len(retired) > 0 {
		fmt.Fprintf(out, "\nretired %d gone-session incident(s), excluded from the share -- their "+
			"session no longer exists, so no resolution was possible.\n", len(retired))
	}
	if total == 0 && len(retired) == 0 {
		fmt.Fprintln(out, "\n⚠️ no incidents in this window -- 0 / 0 / 0% is an empty population, "+
			"not a 0% resolution rate.")
	}
	return 0
}

// ListArgs are the arguments for `list`.
type ListArgs struct {
	Days *int
	Open bool
}

// CmdList lists incidents in the window.
func CmdList(args ListArgs, out, errOut io.Writer) int {
	data, refusal := ReadLedger()
	if refusal != nil {
		return Refuse(refusal.Reason, errOut)
	}
	incidents := windowIncidents(incidentsOf(data), args.Days)
	var filtered []any
	for _, raw := range incidents {
		if incident, ok := raw.(map[string]any); ok {
			if args.Open && getString(incident, "outcome") != PENDING {
				continue
			}
			filtered = append(filtered, incident)
		}
	}
	if len(filtered) == 0 {
		fmt.Fprintln(out, "no incidents")
		return 0
	}
	for _, raw := range filtered {
		incident, _ := raw.(map[string]any)
		suffix := ""
		if truthy(incident["escalated_by"]) {
			suffix = "  escalated_by=" + pyStr(incident["escalated_by"])
		}
		fmt.Fprintf(out, "%s  %-10s %-11s owner=%-10s opened=%s deadline=%s%s\n",
			pyStr(getDefault(incident, "dedup_key")), pyStr(getDefault(incident, "kind")),
			pyStr(getDefault(incident, "outcome")), pyStr(getDefault(incident, "owner")),
			pyStr(getDefault(incident, "opened_at")), pyStr(getDefault(incident, "deadline")), suffix)
	}
	return 0
}

// PruneArgs are the arguments for `prune`.
type PruneArgs struct {
	MaxAgeHours float64
}

// CmdPrune drops terminal incidents older than MaxAgeHours.
func CmdPrune(args PruneArgs, out, errOut io.Writer) int {
	now := ParseTS(Now())
	cutoff := now.Add(-time.Duration(args.MaxAgeHours * float64(time.Hour)))
	dropped := 0
	code := withLedger(errOut, func(data map[string]any) int {
		kept, count := pruneIncidents(incidentsOf(data), cutoff)
		dropped = count
		if dropped > 0 {
			data["incidents"] = kept
			if err := WriteLedger(data); err != nil {
				return Refuse(err.Error(), errOut)
			}
		}
		return 0
	})
	if code != 0 {
		return code
	}
	fmt.Fprintf(out, "pruned %d terminal incident(s) older than %gh\n", dropped, args.MaxAgeHours)
	return 0
}

func pruneIncidents(incidents []any, cutoff time.Time) ([]any, int) {
	var kept []any
	dropped := 0
	for _, raw := range incidents {
		incident, ok := raw.(map[string]any)
		if !ok {
			continue
		}
		if getString(incident, "outcome") == PENDING {
			kept = append(kept, incident)
			continue
		}
		stampText := getString(incident, "closed_at")
		if stampText == "" {
			stampText = getString(incident, "opened_at")
		}
		stamp := ParseTS(stampText)
		if stamp != nil && stamp.Before(cutoff) {
			dropped++
			continue
		}
		kept = append(kept, incident)
	}
	return kept, dropped
}
