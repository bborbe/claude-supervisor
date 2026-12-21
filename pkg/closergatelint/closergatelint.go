// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

// Package closergatelint is the Go home of `scripts/closer-gate-lint.py` — the
// `Stop` hook that refuses an operator gate on a step the global rules already
// authorise, plus the closer-shape checks (session-bound `⏰ Ends:`, unqualified
// PR references, paneless pane-only asks, manager-owned pick options, absent
// cards, ownerless BLOCKED lines).
//
// Fail-open on every path: exit 0 having done nothing is always allowed.
package closergatelint

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/bborbe/claude-supervisor/pkg/menuguard"
	"github.com/bborbe/claude-supervisor/pkg/reapcloser"
	"github.com/bborbe/claude-supervisor/pkg/statehome"
)

// KillSwitchEnv disables the hook when set to `off`.
const KillSwitchEnv = "SUPERVISOR_CLOSER_GATE_LINT"

// StateDirEnv overrides the record directory.
const StateDirEnv = "SUPERVISOR_CLOSER_GATE_LINT_STATE_DIR"

// StateSubdir is the default record subdirectory under the service state root
// (`$XDG_STATE_HOME/claude-supervisor`, else `~/.local/state/claude-supervisor`).
const StateSubdir = "closer-gate-lint"

// RecordCapBytes is the size past which a session record is trimmed.
const RecordCapBytes = 262144

// RecordKeep is the number of most recent lines a trimmed record keeps.
const RecordKeep = 200

// UnknownSession is the record name used when the payload carries no session id.
const UnknownSession = "unknown-session"

// DecisionAllow and DecisionBlock are the two record decisions.
const (
	DecisionAllow = "allow"
	DecisionBlock = "block"
)

// RetryReason is the one reason that is not a fresh decision: a closer the lint
// already blocked, seen again on the continued turn's `Stop`.
const RetryReason = "blocked-retry"

// StoreProbeEnv set to `off` disables the absent-card store probe.
const StoreProbeEnv = "SUPERVISOR_CLOSER_GATE_LINT_STORE"

// StoreItemIDLen is `attention-ask`'s `STORE_ITEM_ID_LEN` — the only length
// `poll` addresses.
const StoreItemIDLen = 32

// PanelLessEntryEnv and PanelLessEntry identify a session with no pane.
const (
	PanelLessEntryEnv = "CLAUDE_CODE_ENTRYPOINT"
	PanelLessEntry    = "sdk-cli"
)

const (
	storeDefaultURL = "http://localhost:18080"
	storeTimeout    = 1500 * time.Millisecond
	recordFieldLen  = 200
	maxAbsentProbes = 3
)

var (
	gateRe         = regexp.MustCompile("(?i)^(approve|review):[" + pySpace + "]*(.+)$")
	handleGateRe   = regexp.MustCompile("(?i)^(approve|review|you run):[" + pySpace + "]*(.+)$")
	gateOrHandleRe = regexp.MustCompile(`(?i)^(?:approve|review|you run|pick)(?:$|` + pyNonWord + `)`)
	cardHandleRe   = regexp.MustCompile(`(?i)(?:\b(?:card|item)(?:[ _-]?id)?|\bpoll)\b[\s:#` + "`" + `'"=]*([0-9a-f]{4,})\b`)
	hexLetterRe    = regexp.MustCompile(`(?i)[a-f]`)
	fullCardRe     = regexp.MustCompile(`(?i)\b[0-9a-f]{32}\b`)
	pickLead       = regexp.MustCompile(`(?i)^\s*pick\b\s*[—–-]?\s*`)
	pickAnyLead    = regexp.MustCompile(`(?i)^\s*pick\s+any\b\s*[—–-]?\s*`)
	pickItem       = regexp.MustCompile(`^(\d+)\.\s+(.+)$`)
	pickRec        = regexp.MustCompile(`(?is)^(.*?)\s*\(recommended(?:\s*[—–-]\s*(.*?))?\)\s*$`)
	paneOnlyAskRe  = regexp.MustCompile(`(?i)\bshift\s*[-+]?\s*tab\b`)
	harnessSlashRe = regexp.MustCompile(`(?i)/(?:reload-plugins|exit|rename)`)
	prBare         = regexp.MustCompile(`(?i)\b(?:PR|pull\s+requests?)\s*#?\s*\d+`)
	prRepoOnly     = regexp.MustCompile(`\b[A-Za-z0-9_.-]+#\d+`)
	prQualified    = regexp.MustCompile(
		`[A-Za-z0-9_.-]+/[A-Za-z0-9_.-]+#\d+` +
			`|(?:https?://)?(?:www\.)?github\.com/[\p{L}\p{N}_.-]+/[\p{L}\p{N}_.-]+/pull/\d+`)
	prWord       = regexp.MustCompile(`(?i)\bPR\b|\bpull\s+requests?\b`)
	prObservable = regexp.MustCompile(
		`(?i:\b(?:PR|pull\s+requests?)\s*#?\s*\d+)` +
			`|[A-Za-z0-9_.-]+/[A-Za-z0-9_.-]+#\d+` +
			`|(?:https?://)?(?:www\.)?github\.com/[\p{L}\p{N}_.-]+/[\p{L}\p{N}_.-]+/pull/\d+` +
			`|#\d+`)
	recordSafeRe = regexp.MustCompile(`[^A-Za-z0-9._-]`)
)

type namedPattern struct {
	name    string
	pattern *regexp.Regexp
}

// allow is derived from the After Opening a PR and Execution Phase No Re-Ask
// rules. Order is irrelevant; the name is what the record carries.
var allow = []namedPattern{
	{"github-pr-watch", regexp.MustCompile(`(?i)/github-pr-watch\b`)},
	{"coding-local-review", regexp.MustCompile(`(?i)/coding:local-review\b`)},
	{"coding-pr-review", regexp.MustCompile(`(?i)/coding:pr-review\b`)},
	{"gh-pr-ready", regexp.MustCompile(`(?i)\bgh\b.*\bpr\s+ready\b`)},
	{"dark-factory-prompt-approve", regexp.MustCompile(`(?i)\bdark-factory\s+prompt\s+approve\b`)},
	{"dark-factory-spec-approve", regexp.MustCompile(`(?i)\bdark-factory\s+spec\s+approve\b`)},
	{"vault-cli-session-close", regexp.MustCompile(`(?i)/vault-cli:session-close\b`)},
	{"gh-pr-merge", regexp.MustCompile(`(?i)\bgh\b.*\bpr\s+merge\b`)},
}

// deny is global, checked before allow: `--admin` bypasses branch protection.
var deny = []*regexp.Regexp{regexp.MustCompile(`(?i)--admin\b`)}

// proseAliases carries the one measured prose alias for the local review verb.
var proseAliases = []namedPattern{
	{"coding-local-review", regexp.MustCompile(`(?i)\blocal review\b`)},
}

// when is the precondition each allow-listed verb carries in the rules.
var when = map[string]string{
	"gh-pr-merge":             "the PR is bot-approved and its CI is green (§ After Opening a PR § Merge on Green)",
	"gh-pr-ready":             "the local review loop is clean, CI is green and origin/master is merged",
	"vault-cli-session-close": "the task is terminal on disk (§ Async State Closer)",
}

// unqualifiedPR returns the bare PR reference in an `⏰ Ends:` slot that no
// qualified span covers, or "".
func unqualifiedPR(line string) string {
	body := EndsBody(line)
	if body == "" {
		return ""
	}
	spans := prQualified.FindAllStringIndex(body, -1)
	covered := func(start, end int) bool {
		for _, span := range spans {
			if span[0] <= start && end <= span[1] {
				return true
			}
		}
		return false
	}
	for _, pattern := range []*regexp.Regexp{prBare, prRepoOnly} {
		for _, match := range pattern.FindAllStringIndex(body, -1) {
			// Python's `(?<!/)` lookbehind: a `repo#N` tail of a qualified
			// `owner/repo#N` is never a bare reference.
			if pattern == prRepoOnly && match[0] > 0 && body[match[0]-1] == '/' {
				continue
			}
			if covered(match[0], match[1]) {
				continue
			}
			return body[match[0]:match[1]]
		}
	}
	return ""
}

// prWithoutNumber returns the PR word in an `⏰ Ends:` slot that names a pull
// request but no number, or "".
func prWithoutNumber(line string) string {
	body := EndsBody(line)
	if body == "" {
		return ""
	}
	word := prWord.FindString(body)
	if word == "" {
		return ""
	}
	if prObservable.MatchString(body) {
		return ""
	}
	return word
}

// unpollableHandles returns card handles in body that `poll` cannot address.
func unpollableHandles(body string) []string {
	var out []string
	for _, match := range cardHandleRe.FindAllStringSubmatch(body, -1) {
		handle := match[1]
		if len(handle) != StoreItemIDLen && hexLetterRe.MatchString(handle) {
			out = append(out, handle)
		}
	}
	return out
}

// cardInStore returns true/false when the store answers, nil when it cannot be asked.
func cardInStore(itemID string, getenv func(string) string) *bool {
	if strings.ToLower(strings.TrimSpace(getenv(StoreProbeEnv))) == "off" {
		return nil
	}
	base := getenv("ATTENTION_STORE_URL")
	if base == "" {
		base = storeDefaultURL
	}
	base = strings.TrimRight(base, "/")
	client := &http.Client{Timeout: storeTimeout}
	request, err := http.NewRequestWithContext(
		context.Background(), http.MethodGet, base+"/api/1.0/attention/"+itemID, nil)
	if err != nil {
		return nil
	}
	response, err := client.Do(request)
	if err != nil {
		return nil
	}
	_, _ = io.Copy(io.Discard, response.Body)
	_ = response.Body.Close()
	switch {
	case response.StatusCode >= 200 && response.StatusCode < 300:
		value := true
		return &value
	case response.StatusCode == http.StatusNotFound:
		value := false
		return &value
	default:
		return nil
	}
}

// probeSafely runs one card probe, treating a panic as "cannot tell".
func probeSafely(probe func(string) *bool, handle string) (result *bool) {
	defer func() {
		if recover() != nil {
			result = nil
		}
	}()
	return probe(handle)
}

// absentCardHandles returns full-width card ids in body the store does not hold.
// Fail-open: unknown is not absent.
func absentCardHandles(
	body string,
	getenv func(string) string,
	probe func(string) *bool,
	maxProbes int,
) []string {
	if probe == nil {
		probe = func(id string) *bool { return cardInStore(id, getenv) }
	}
	seen := make(map[string]bool)
	var absent []string
	probed := 0
	for _, handle := range fullCardRe.FindAllString(body, -1) {
		if seen[handle] {
			continue
		}
		seen[handle] = true
		if probed >= maxProbes {
			break
		}
		probed++
		if result := probeSafely(probe, handle); result != nil && !*result {
			absent = append(absent, handle)
		}
	}
	return absent
}

// managerOwnedLabel reports whether label names a manager-owned action, using
// the guard's own predicate. Fail-open: a panic reports failed so the caller
// skips the whole check.
func managerOwnedLabel(label string) (owned bool, failed bool) {
	defer func() {
		if recover() != nil {
			owned, failed = false, true
		}
	}()
	result := menuguard.CheckLabels([]string{label}, nil)
	return len(result) > 0 && result[0] != nil, false
}

// managerOwnedPickOption returns the recommended option text of a `pick —`
// closer when it names a manager-owned action, or "".
func managerOwnedPickOption(body string) string {
	anyLead := pickAnyLead.FindString(body)
	lead := anyLead
	if lead == "" {
		lead = pickLead.FindString(body)
	}
	if lead == "" {
		return ""
	}
	parts := strings.Split(body[len(lead):], "·")
	if len(parts) < 2 {
		return ""
	}
	items := make([]string, 0, len(parts))
	for _, part := range parts {
		item := pickItem.FindStringSubmatch(strings.TrimSpace(part))
		if item == nil {
			return ""
		}
		items = append(items, strings.TrimSpace(item[2]))
	}
	single := anyLead == ""
	for _, text := range items {
		rec := pickRec.FindStringSubmatch(text)
		if rec == nil {
			continue
		}
		label := strings.TrimSpace(rec[1])
		if label == "" {
			return ""
		}
		owned, failed := managerOwnedLabel(label)
		if failed {
			return ""
		}
		if owned {
			return label
		}
		if single {
			return ""
		}
	}
	return ""
}

// paneOnlyAsk returns the pane-only phrase a paneless session's operator-verb
// closer asks for, or "".
func paneOnlyAsk(body string, getenv func(string) string) string {
	if strings.TrimSpace(getenv(PanelLessEntryEnv)) != PanelLessEntry {
		return ""
	}
	if !gateOrHandleRe.MatchString(body) {
		return ""
	}
	if fullCardRe.MatchString(body) {
		return ""
	}
	shift := paneOnlyAskRe.FindStringIndex(body)
	slashStart, slashEnd := firstHarnessSlash(body)
	switch {
	case shift == nil && slashStart < 0:
		return ""
	case slashStart < 0:
		return body[shift[0]:shift[1]]
	case shift == nil:
		return body[slashStart:slashEnd]
	case shift[0] <= slashStart:
		return body[shift[0]:shift[1]]
	default:
		return body[slashStart:slashEnd]
	}
}

// firstHarnessSlash returns the leftmost standalone harness slash command's span,
// or -1 when there is none. Standalone mirrors Python's
// `(?<![\w/.~-])/(?:reload-plugins|exit|rename)(?![\w./-])`.
func firstHarnessSlash(body string) (int, int) {
	for _, loc := range harnessSlashRe.FindAllStringIndex(body, -1) {
		if slashBoundaryBefore(body, loc[0]) && slashBoundaryAfter(body, loc[1]) {
			return loc[0], loc[1]
		}
	}
	return -1, -1
}

func isPyWord(r rune) bool {
	return r == '_' || unicode.IsLetter(r) || unicode.IsDigit(r)
}

func slashBoundaryBefore(body string, index int) bool {
	if index == 0 {
		return true
	}
	r, _ := utf8.DecodeLastRuneInString(body[:index])
	return !isPyWord(r) && r != '/' && r != '.' && r != '~' && r != '-'

}

func slashBoundaryAfter(body string, index int) bool {
	if index >= len(body) {
		return true
	}
	r, _ := utf8.DecodeRuneInString(body[index:])
	return !isPyWord(r) && r != '/' && r != '.' && r != '-'

}

// matchAllow returns the allow-list entry name the closer's action names, or "".
func matchAllow(body string) string {
	for _, pattern := range deny {
		if pattern.MatchString(body) {
			return ""
		}
	}
	for _, entry := range allow {
		if entry.pattern.MatchString(body) {
			return entry.name
		}
	}
	for _, entry := range proseAliases {
		if entry.pattern.MatchString(body) {
			return entry.name
		}
	}
	return ""
}

// stateDir is the record directory, read at call time.
func stateDir(getenv func(string) string) string {
	if directory := getenv(StateDirEnv); directory != "" {
		return directory
	}
	return statehome.ServiceStateDir(StateSubdir)
}

// sessionIDString is the record-path spelling of a payload's session id.
func sessionIDString(value any) string {
	if text, ok := value.(string); ok && text != "" {
		return text
	}
	return UnknownSession
}

// recordPath is the record path for one session.
func recordPath(sessionID any, directory string, getenv func(string) string) string {
	if directory == "" {
		directory = stateDir(getenv)
	}
	safe := recordSafeRe.ReplaceAllString(sessionIDString(sessionID), "_")
	if safe == "" {
		safe = UnknownSession
	}
	return filepath.Join(directory, safe+".jsonl")
}

// previousRecord is the last record written for this session, or an empty map.
func previousRecord(sessionID any, getenv func(string) string) map[string]any {
	directory := getenv(StateDirEnv)
	if directory == "" {
		directory = stateDir(getenv)
	}
	data, err := os.ReadFile(recordPath(sessionID, directory, getenv))
	if err != nil {
		return map[string]any{}
	}
	last := ""
	for _, line := range strings.Split(string(data), "\n") {
		if strings.TrimSpace(line) != "" {
			last = line
		}
	}
	if last == "" {
		return map[string]any{}
	}
	var out map[string]any
	if err := json.Unmarshal([]byte(last), &out); err != nil {
		return map[string]any{}
	}
	return out
}

// trimRecords keeps the most recent keep lines once path passes capBytes.
func trimRecords(path string, capBytes int, keep int) {
	info, err := os.Stat(path)
	if err != nil || info.Size() <= int64(capBytes) {
		return
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return
	}
	lines := strings.SplitAfter(string(data), "\n")
	if len(lines) > 0 && lines[len(lines)-1] == "" {
		lines = lines[:len(lines)-1]
	}
	if len(lines) > keep {
		lines = lines[len(lines)-keep:]
	}
	tmp := path + ".tmp"
	//nolint:gosec // G703: path is recordPath, whose session id is sanitized to [A-Za-z0-9._-].
	if err := os.WriteFile(tmp, []byte(strings.Join(lines, "")), 0o600); err != nil {
		return
	}
	_ = os.Rename(tmp, path)
}

// writeRecord appends one record. Never fails the caller.
func writeRecord(record map[string]any, getenv func(string) string) {
	directory := stateDir(getenv)
	if err := os.MkdirAll(directory, 0o700); err != nil {
		return
	}
	path := recordPath(record["session_id"], directory, getenv)
	var buffer strings.Builder
	encoder := json.NewEncoder(&buffer)
	encoder.SetEscapeHTML(false)
	if err := encoder.Encode(record); err != nil {
		return
	}
	file, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return
	}
	_, _ = file.WriteString(buffer.String())
	_ = file.Close()
	trimRecords(path, RecordCapBytes, RecordKeep)
}

// nowISO is Python's `datetime.now(timezone.utc).isoformat()`.
func nowISO() string {
	now := time.Now().UTC()
	if now.Nanosecond()/1000 == 0 {
		return now.Format("2006-01-02T15:04:05+00:00")
	}
	return now.Format("2006-01-02T15:04:05.000000+00:00")
}

// truncate mirrors Python's `s[:n]` on characters.
func truncate(text string, limit int) string {
	runes := []rune(text)
	if len(runes) > limit {
		return string(runes[:limit])
	}
	return text
}

func nullIfEmpty(text string) any {
	if text == "" {
		return nil
	}
	return text
}

// evaluation carries the payload state one verdict writes into its record.
type evaluation struct {
	sessionID any
	ends      string
	getenv    func(string) string
	cardProbe func(string) *bool
}

// Evaluate is the whole decision: exit code, stderr text and record.
func Evaluate(
	payload map[string]any,
	getenv func(string) string,
	cardProbe func(string) *bool,
) (int, string, map[string]any) {
	if getenv == nil {
		getenv = os.Getenv
	}
	current := &evaluation{
		sessionID: payload["session_id"],
		getenv:    getenv,
		cardProbe: cardProbe,
	}
	if strings.ToLower(strings.TrimSpace(getenv(KillSwitchEnv))) == "off" {
		return current.verdict(0, "kill-switch", "", "", "", "", "")
	}
	if active, ok := payload["stop_hook_active"].(bool); ok && active {
		return current.retryVerdict(payload)
	}
	transcript, _ := payload["transcript_path"].(string)
	if transcript == "" {
		return current.verdict(0, "no-transcript-path", "", "", "", "", "")
	}
	scan, err := reapcloser.Scan(transcript, reapcloser.ScanBytes)
	if err != nil {
		return current.verdict(0, "transcript-unreadable", "", "", "", "", "")
	}
	if !scan.Found {
		return current.verdict(0, "no-closer", "", "", "", "", "")
	}
	current.ends = lastEndsLine(scan.Message, scan.HasMessage)
	return current.evaluateCloser(scan.YouLine, scan.Message)
}

// lastEndsLine is the last message line carrying the `⏰ Ends:` marker.
func lastEndsLine(message string, hasMessage bool) string {
	if !hasMessage {
		return ""
	}
	normalized := strings.ReplaceAll(message, "\r\n", "\n")
	normalized = strings.ReplaceAll(normalized, "\r", "\n")
	ends := ""
	for _, line := range strings.Split(normalized, "\n") {
		if strings.Contains(line, EndsMarker) {
			ends = strings.TrimSpace(line)
		}
	}
	return ends
}

// verdict builds the exit code, stderr text and record.
func (e *evaluation) verdict(code int, reason, verb, matched, closer, class, phrase string) (int, string, map[string]any) {
	text := ""
	decision := DecisionAllow
	if code != 0 {
		text = message(reason, verb, matched)
		decision = DecisionBlock
	}
	record := map[string]any{
		"ts":         nowISO(),
		"session_id": e.sessionID,
		"decision":   decision,
		"reason":     reason,
		"verb":       nullIfEmpty(verb),
		"matched":    nullIfEmpty(matched),
		"closer":     nullIfEmpty(truncate(closer, recordFieldLen)),
		"ends":       nullIfEmpty(truncate(e.ends, recordFieldLen)),
		"class":      nullIfEmpty(class),
		"phrase":     nullIfEmpty(truncate(phrase, recordFieldLen)),
	}
	return code, text, record
}

// evaluateCloser runs the checks in the Python's order.
func (e *evaluation) evaluateCloser(line, message string) (int, string, map[string]any) {
	if e.ends != "" {
		if code, text, record, fired := e.endsChecks(line); fired {
			return code, text, record
		}
	}
	body := CloserBody(line)
	if code, text, record, fired := e.closerChecks(line, body, message); fired {
		return code, text, record
	}
	gate := gateRe.FindStringSubmatch(body)
	if gate == nil {
		return e.verdict(0, "not-a-gate", "", "", line, "", "")
	}
	verb := strings.ToLower(gate[1])
	matched := matchAllow(body)
	if matched == "" {
		return e.verdict(0, "not-allow-listed", verb, "", line, "", "")
	}
	return e.verdict(2, "allow-listed", verb, matched, line, "", "")
}

// endsChecks runs the three `⏰ Ends:` shape checks.
func (e *evaluation) endsChecks(line string) (int, string, map[string]any, bool) {
	if class := SessionBoundClass(e.ends); class != "" {
		phrase := EndsBody(e.ends)
		code, _, record := e.verdict(2, "session-bound-ends", "", "", line, class, phrase)
		return code, endsMessage(class, phrase), record, true
	}
	if bare := unqualifiedPR(e.ends); bare != "" {
		code, _, record := e.verdict(2, "unqualified-pr-reference", "", "", line, "", bare)
		return code, prMessage(bare), record, true
	}
	if word := prWithoutNumber(e.ends); word != "" {
		code, _, record := e.verdict(2, "pr-reference-without-number", "", "", line, "", word)
		return code, prWordMessage(word), record, true
	}
	return 0, "", nil, false
}

// closerChecks runs the closer-body checks in the Python's order.
func (e *evaluation) closerChecks(line, body, message string) (int, string, map[string]any, bool) {
	if paneOnly := paneOnlyAsk(body, e.getenv); paneOnly != "" {
		code, _, record := e.verdict(2, "paneless-pane-only-ask", "", "", line, "", paneOnly)
		return code, panelessMessage(paneOnly), record, true
	}
	if pickVerb := managerOwnedPickOption(body); pickVerb != "" {
		code, _, record := e.verdict(2, "manager-owned-pick", "", "", line, "", pickVerb)
		return code, managerPickMessage(pickVerb), record, true
	}
	if gate := handleGateRe.FindStringSubmatch(body); gate != nil {
		if bad := unpollableHandles(body); len(bad) > 0 {
			code, _, record := e.verdict(2, "unpollable-handle", strings.ToLower(gate[1]), "", line, "", "")
			return code, handleMessage(bad), record, true
		}
	}
	if gateOrHandleRe.MatchString(body) {
		if absent := absentCardHandles(body, e.getenv, e.cardProbe, maxAbsentProbes); len(absent) > 0 {
			code, _, record := e.verdict(2, "absent-card", "", "", line, "", "")
			return code, absentCardMessage(absent), record, true
		}
	}
	if message != "" && BlockedLineRE.MatchString(message) && !OwnerNamed(body, message) {
		code, _, record := e.verdict(2, "ownerless-blocked", "", "", line, "", "")
		return code, blockedOwnerMessage(), record, true
	}
	return 0, "", nil, false
}

// retryVerdict is the `stop_hook_active` branch: ONE re-block of a re-emitted
// closer, then allow.
func (e *evaluation) retryVerdict(payload map[string]any) (int, string, map[string]any) {
	inner := make(map[string]any, len(payload))
	for key, value := range payload {
		inner[key] = value
	}
	inner["stop_hook_active"] = false
	code, text, record := Evaluate(inner, e.getenv, e.cardProbe)
	closer, _ := record["closer"].(string)
	if code != 2 {
		return e.verdict(0, "stop-hook-active", "", "", closer, "", "")
	}
	previous := previousRecord(payload["session_id"], e.getenv)
	if closer == "" || previous["decision"] != DecisionBlock {
		return e.verdict(0, "stop-hook-active", "", "", closer, "", "")
	}
	if previous["reason"] == RetryReason {
		return e.verdict(0, "stop-hook-active", "", "", closer, "", "")
	}
	if previous["closer"] != closer {
		return e.verdict(0, "stop-hook-active", "", "", closer, "", "")
	}
	if prevEnds, ok := previous["ends"]; ok && prevEnds != record["ends"] {
		return e.verdict(0, "stop-hook-active", "", "", closer, "", "")
	}
	verb, _ := record["verb"].(string)
	matched, _ := record["matched"].(string)
	class, _ := record["class"].(string)
	phrase, _ := record["phrase"].(string)
	code2, _, retry := e.verdict(2, RetryReason, verb, matched, closer, class, phrase)
	return code2, retryMessage(text), retry
}

func message(reason, verb, matched string) string {
	if reason != "allow-listed" {
		return ""
	}
	lines := []string{
		fmt.Sprintf("closer-gate-lint: `%s:` names %s, which the global rules already "+
			"authorise for this step (CLAUDE.md § Execution Phase No Re-Ask; § After Opening "+
			"a PR; § Async State Closer).", verb, matched),
	}
	if precondition, ok := when[matched]; ok {
		lines = append(lines,
			"Precondition those rules attach, which this hook cannot check: "+precondition+".")
	}
	lines = append(lines,
		"Verify the precondition, then perform the step now and continue — do not end the "+
			"turn on an operator gate. Keep the `approve:`/`review:` line only if the "+
			"precondition does not hold, or the action is outside this task's declared scope.")
	return strings.Join(lines, "\n") + "\n"
}

func retryMessage(text string) string {
	return "closer-gate-lint: this closer was blocked on the previous stop and has been " +
		"re-emitted unchanged. Blocking once more instead of releasing it through the loop " +
		"guard; perform the step now. (A third identical stop is allowed, so this cannot " +
		"loop.)\n" + text
}

func endsMessage(class, phrase string) string {
	return fmt.Sprintf("closer-gate-lint: `⏰ Ends: %s` waits on a %s — a mechanism that runs "+
		"inside this session and dies with it, so its notice can never arrive once the "+
		"session ends and no keeper can probe it. CLAUDE.md § Async State Closer: the "+
		"observable must outlive the session. Rewrite `⏰ Ends:` to lead with something "+
		"readable after this session is gone — a file (path or mtime), a full 32-hex card "+
		"id, a `defer_date` / ISO date, or an external probe (PR, CI, `gh`, `kubectl`, a "+
		"pod) — and keep the watcher in the `(mechanism, id)` slot as the wake. If nothing "+
		"durable exists yet, make the producer write one, or set `defer_date` and exit.\n",
		phrase, class)
}

func prMessage(phrase string) string {
	return fmt.Sprintf("closer-gate-lint: `⏰ Ends: …%s…` names a pull request with no repository, "+
		"so the round's re-probe cannot resolve it and renders `unprobeable` — a wait "+
		"nobody can re-check. Write the reference QUALIFIED, in the same `⏰ Ends:` slot: "+
		"`owner/repo#N` (e.g. `bborbe/nuke#698`) or a "+
		"`https://github.com/owner/repo/pull/N` URL. ⚠️ `repo#N` without an owner is not "+
		"enough — the owner would have to be guessed, and the probe would land on another "+
		"org's identically numbered PR.\n", phrase)
}

func prWordMessage(phrase string) string {
	return fmt.Sprintf("closer-gate-lint: `⏰ Ends: …%s…` names a pull request but carries no PR "+
		"number, so the round's re-probe resolves nothing and renders `unprobeable` — a "+
		"wait nobody can re-check. ⚠️ A repository or a branch name is not a PR reference: "+
		"the probe needs the number. Write it QUALIFIED, in the same `⏰ Ends:` slot: "+
		"`owner/repo#N` (e.g. `bborbe/nuke#698`) or a "+
		"`https://github.com/owner/repo/pull/N` URL.\n", phrase)
}

func panelessMessage(phrase string) string {
	return fmt.Sprintf("closer-gate-lint: this session has no pane (%s=%s), and the closer asks "+
		"the operator for `%s` — a keystroke or harness command nobody can perform here, so "+
		"the card it mints cannot be answered. CLAUDE.md § Permission Mode Precheck and § "+
		"Deploy Then Verify Plugins: route it instead. One risky or production-touching "+
		"command → post it with `~/.claude/scripts/approve-run.py` (a card the operator "+
		"answers; the helper runs the command). Routine shipping steps blocked by the "+
		"classifier → `SendMessage` your manager to switch this worker's mode or respawn it "+
		"with `shipping: true`, and close `🔴 BLOCKED` naming that manager. A plugin reload "+
		"→ tell your manager (a restart, same session id) or the Fleet Manager, or finish "+
		"without it. Never put the keystroke to the operator.\n",
		PanelLessEntryEnv, PanelLessEntry, phrase)
}

func managerPickMessage(label string) string {
	return fmt.Sprintf("closer-gate-lint: this `pick` closer's RECOMMENDED option — `%s` — names a "+
		"manager-owned action, so the mint guard (`attention-log.py` `mint_closer_question`) "+
		"suppresses the card. That suppression is CORRECT — a manager-owned action must "+
		"never be an operator menu option — but it is SILENT, so this turn looked like it "+
		"asked and nothing reached the operator. Do not wait for an answer: perform the "+
		"manager-owned step yourself now (flag / approve / open / resume / ready / file / "+
		"re-prioritise / repair a page box), or, if the operator genuinely must decide, "+
		"rewrite the `pick` so EVERY option is operator-only.\n", label)
}

func absentCardMessage(handles []string) string {
	named := make([]string, len(handles))
	for index, handle := range handles {
		named[index] = "`" + handle + "`"
	}
	return fmt.Sprintf("closer-gate-lint: the closer names card %s, which the attention store "+
		"does not hold. An operator answering that id has nothing to answer, so the gate "+
		"never reaches anyone. Post the ask with `attention-ask post`, name the `ITEM_ID:` "+
		"it prints, then end the turn.\n", strings.Join(named, ", "))
}

func blockedOwnerMessage() string {
	return "closer-gate-lint: this closer reports `🔴 BLOCKED` but names no owner. A block " +
		"nobody owns is invisible: the fleet round can only route it to a manager or " +
		"re-check an observable if the closer names one. CLAUDE.md § Async State Closer — " +
		"name the owner in the `👤 You:` line. ⚠️ **All five arms `OWNER_RE` accepts**, " +
		"because this message steers what the next model writes and naming three of them " +
		"sent it to mint a card where a cheaper form already passes: the full 32-hex card " +
		"id or session-id prefix the operator must answer; the manager or supervisor that " +
		"owns it; a re-checkable `⏰ Ends:` observable; an operator verb (`pick` / " +
		"`approve:` / `review:` / `you run:`); or the `parked-wait` form `later (on " +
		"<trigger>): …`. `waiting on someone` is not an owner.\n"
}

func handleMessage(handles []string) string {
	named := make([]string, len(handles))
	for index, handle := range handles {
		named[index] = "`" + handle + "`"
	}
	return fmt.Sprintf("closer-gate-lint: the closer names card handle %s, which is not a full "+
		"%d-hex store item id — `attention-ask poll` refuses it, so nobody can answer "+
		"this gate through the store. Replace it with the full id from the post's `ITEM_ID:` "+
		"line, then end the turn.\n", strings.Join(named, ", "), StoreItemIDLen)
}

// bareRecord is a record for a path that failed before a payload was parsed.
func bareRecord(reason string) map[string]any {
	return map[string]any{
		"ts":         nowISO(),
		"session_id": nil,
		"decision":   DecisionAllow,
		"reason":     reason,
		"verb":       nil,
		"matched":    nil,
		"closer":     nil,
		"class":      nil,
		"phrase":     nil,
	}
}

// Main is the `claude-wrapper closer-gate-lint` entry point: read the hook payload
// from stdin, decide, write the record, print the message to stderr, return 0/2.
func Main(stdin io.Reader, stderr io.Writer, getenv func(string) string) (code int) {
	if getenv == nil {
		getenv = os.Getenv
	}
	defer func() {
		if recover() != nil {
			writeRecord(bareRecord("internal-error"), getenv)
			code = 0
		}
	}()
	data, err := io.ReadAll(stdin)
	if err != nil {
		writeRecord(bareRecord("malformed-stdin"), getenv)
		return 0
	}
	var decoded any
	if err := json.Unmarshal(data, &decoded); err != nil {
		writeRecord(bareRecord("malformed-stdin"), getenv)
		return 0
	}
	payload, ok := decoded.(map[string]any)
	if !ok {
		writeRecord(bareRecord("non-object"), getenv)
		return 0
	}
	code, text, record := Evaluate(payload, getenv, nil)
	writeRecord(record, getenv)
	if code != 0 && stderr != nil {
		_, _ = io.WriteString(stderr, text)
	}
	return code
}
