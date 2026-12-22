// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package menuguard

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

	"github.com/bborbe/claude-supervisor/pkg/managerrule"
	"github.com/bborbe/claude-supervisor/pkg/statehome"
)

// The decision and reason vocabulary.
const (
	DecisionAllow = "allow"
	DecisionDeny  = "deny"

	ReasonManagerOwned   = "manager-owned-action"
	ReasonReloadRoute    = "reload-route-offered"
	ReasonNoAction       = "no-manager-action"
	ReasonNonManager     = "non-manager"
	ReasonKillSwitch     = "kill-switch"
	ReasonRoundAsk       = "round-ask"
	ReasonRoundStoreDown = "round-ask-store-unreachable"

	FailOpenMalformedStdin = "fail-open: malformed-stdin"
	FailOpenNonObject      = "fail-open: non-object-payload"
	FailOpenNoSession      = "fail-open: no-session-id"
	FailOpenUnknownSession = "fail-open: unknown-session"
	FailOpenNoVault        = "fail-open: unresolvable-vault"
	FailOpenInternal       = "fail-open: internal-error"
)

const (
	killSwitchEnv  = "SUPERVISOR_MANAGER_MENU_GUARD"
	stateDirEnv    = "SUPERVISOR_MANAGER_MENU_GUARD_STATE_DIR"
	stateSubdir    = "manager-menu-guard"
	unknownSession = "unknown-session"
	colourWindow   = 262144
	colourCap      = 8388608
	recordCapBytes = 262144
	recordKeep     = 200
	storeURLDef    = "http://localhost:18080"
	storeProbePath = "/healthz"
	storeTimeout   = time.Second
	ruleHomes      = "commands/goal-loop.md § Manager contract; commands/steps/goal-drive.md § Drive"
)

var reloadRouteRe = regexp.MustCompile(`(?i)/reload-plugins`)
var restartRouteRe = regexp.MustCompile(`(?i)/supervisor:restart`)
var recordSanitizeRe = regexp.MustCompile(`[^A-Za-z0-9._-]`)

// Record is one per-invocation JSONL record.
type Record struct {
	Decision   string      `json:"decision"`
	Manager    *bool       `json:"manager"`
	ManagerArm *string     `json:"manager_arm"`
	Prompt     *PromptInfo `json:"prompt"`
	Reason     string      `json:"reason"`
	SessionID  *string     `json:"session_id"`
	TS         string      `json:"ts"`
	Verbs      []string    `json:"verbs"`
}

// Deps are the hook's seams.
type Deps struct {
	Getenv         func(string) string
	RegistryEntry  func(string) map[string]any
	VaultPageNames func() (map[string]string, map[string]string)
	ManagerArm     func(map[string]any, map[string]string, map[string]string) managerrule.Arm
	TaskPageTitles func() map[string]string
	TranscriptPath func(map[string]any) string
	IsFile         func(string) bool
	TurnPrompt     func(string) *PromptInfo
	StoreReachable func() bool
	Now            func() time.Time
	StateDir       func() string
}

// EnvDeps binds the hook's real environment and filesystem.
func EnvDeps(stdin io.Reader, stderr io.Writer, storeReachable func() bool) Deps {
	return Deps{
		Getenv:         os.Getenv,
		RegistryEntry:  managerrule.RegistryEntry,
		VaultPageNames: managerrule.VaultPageNames,
		ManagerArm:     managerrule.ManagerArmWithPages,
		TaskPageTitles: managerrule.TaskPageTitles,
		TranscriptPath: managerrule.TranscriptPath,
		IsFile: func(path string) bool {
			info, err := os.Stat(path)
			return err == nil && !info.IsDir()
		},
		TurnPrompt:     func(path string) *PromptInfo { return TurnPrompt(path, colourWindow, colourCap) },
		StoreReachable: storeReachable,
		Now:            time.Now,
		StateDir:       defaultStateDir,
	}
}

func defaultStateDir() string {
	if value := os.Getenv(stateDirEnv); value != "" {
		return value
	}
	if dir := statehome.ServiceStateDir(stateSubdir); dir != "" {
		return dir
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return filepath.Join(".local", "state", "claude-supervisor", stateSubdir)
	}
	return filepath.Join(home, ".local", "state", "claude-supervisor", stateSubdir)
}

// StoreReachable probes the attention store's health endpoint.
func StoreReachable(ctx context.Context, base string) bool {
	if base == "" {
		base = storeURLDef
	}
	base = strings.TrimRight(base, "/")
	client := &http.Client{
		Timeout:   storeTimeout,
		Transport: &http.Transport{Proxy: nil},
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, base+storeProbePath, nil)
	if err != nil {
		return false
	}
	resp, err := client.Do(req)
	if err != nil {
		return false
	}
	defer func() { _ = resp.Body.Close() }()
	return resp.StatusCode >= 200 && resp.StatusCode < 300
}

func sessionIDFrom(payload map[string]any, getenv func(string) string) string {
	if value, ok := payload["session_id"].(string); ok && strings.TrimSpace(value) != "" {
		return strings.TrimSpace(value)
	}
	return strings.TrimSpace(getenv("CLAUDE_CODE_SESSION_ID"))
}

func boolPtr(value bool) *bool { return &value }
func armPtr(arm string) *string {
	if arm == "" {
		return nil
	}
	return &arm
}
func optionalString(value string) *string {
	if value == "" {
		return nil
	}
	return &value
}

// Evaluate returns the whole verdict for one invocation.
func Evaluate(payload map[string]any, deps Deps) (int, string, Record) {
	e := &evaluation{
		deps:      deps,
		payload:   payload,
		sessionID: sessionIDFrom(payload, deps.Getenv),
	}
	if strings.ToLower(strings.TrimSpace(deps.Getenv(killSwitchEnv))) == "off" {
		return e.verdict(0, ReasonKillSwitch, nil, nil, nil, "")
	}
	if code, text, record, handled := e.roundRule(); handled {
		return code, text, record
	}
	return e.menuRule()
}

type evaluation struct {
	deps         Deps
	payload      map[string]any
	sessionID    string
	prompt       *PromptInfo
	knownSet     bool
	knownManager bool
	knownArm     string
}

func (e *evaluation) verdict(code int, reason string, manager *bool, arm *string, verbs []string, text string) (int, string, Record) {
	if verbs == nil {
		verbs = []string{}
	}
	decision := DecisionAllow
	if code != 0 {
		decision = DecisionDeny
	}
	return code, text, Record{
		Decision:   decision,
		Manager:    manager,
		ManagerArm: arm,
		Prompt:     e.prompt,
		Reason:     reason,
		SessionID:  optionalString(e.sessionID),
		TS:         e.deps.Now().UTC().Format(time.RFC3339Nano),
		Verbs:      verbs,
	}
}

func (e *evaluation) roundRule() (int, string, Record, bool) {
	if e.sessionID == "" {
		return 0, "", Record{}, false
	}
	entry := e.deps.RegistryEntry(e.sessionID)
	if entry == nil {
		return 0, "", Record{}, false
	}
	topics, goals := e.deps.VaultPageNames()
	if len(topics) == 0 && len(goals) == 0 {
		return 0, "", Record{}, false
	}
	arm := e.deps.ManagerArm(entry, topics, goals)
	e.knownSet = true
	e.knownManager = arm != ""
	e.knownArm = string(arm)
	if arm == "" {
		return 0, "", Record{}, false
	}
	found := e.deps.TurnPrompt(e.transcriptPath(entry))
	if found != nil {
		e.prompt = found
	}
	if found == nil || found.Kind != PromptKindRound {
		return 0, "", Record{}, false
	}
	if !e.deps.StoreReachable() {
		code, text, record := e.verdict(0, ReasonRoundStoreDown, boolPtr(true), armPtr(string(arm)), nil, "")
		return code, text, record, true
	}
	name := entryName(entry, e.sessionID)
	code, text, record := e.verdict(2, ReasonRoundAsk, boolPtr(true), armPtr(string(arm)), nil, RoundAskReason(name, found.Label))
	return code, text, record, true
}

func (e *evaluation) transcriptPath(entry map[string]any) string {
	hinted, _ := e.payload["transcript_path"].(string)
	if hinted != "" && e.deps.IsFile(hinted) {
		return hinted
	}
	return e.deps.TranscriptPath(entry)
}

func (e *evaluation) menuRule() (int, string, Record) {
	toolInput := e.payload["tool_input"]
	labels := OptionLabels(toolInput)
	reloadOffered, restartOffered, leadingVerb := scanLabels(labels)
	if !reloadOffered && !leadingVerb {
		var manager *bool
		var arm *string
		if e.knownSet {
			manager = boolPtr(e.knownManager)
			arm = armPtr(e.knownArm)
		}
		return e.verdict(0, ReasonNoAction, manager, arm, nil, "")
	}
	if e.sessionID == "" {
		return e.verdict(0, FailOpenNoSession, nil, nil, nil, "")
	}
	entry := e.deps.RegistryEntry(e.sessionID)
	if entry == nil {
		return e.verdict(0, FailOpenUnknownSession, nil, nil, nil, "")
	}
	topics, goals := e.deps.VaultPageNames()
	if len(topics) == 0 && len(goals) == 0 {
		return e.verdict(0, FailOpenNoVault, nil, nil, nil, "")
	}
	taskAtHead := LazyTaskTitleMatcher(e.deps.TaskPageTitles)
	verbs := ManagerOwnedActionsIn(toolInput, pageTitleList(topics, goals), taskAtHead)
	arm := e.deps.ManagerArm(entry, topics, goals)
	if reloadOffered && !restartOffered {
		if arm == "" {
			return e.verdict(0, ReasonNonManager, boolPtr(false), nil, nil, "")
		}
		return e.verdict(2, ReasonReloadRoute, boolPtr(true), armPtr(string(arm)), nil, ReloadRouteReason(entryName(entry, e.sessionID)))
	}
	if len(verbs) == 0 {
		return e.verdict(0, ReasonNoAction, boolPtr(arm != ""), armPtr(string(arm)), nil, "")
	}
	if arm == "" {
		return e.verdict(0, ReasonNonManager, boolPtr(false), nil, verbs, "")
	}
	return e.verdict(2, ReasonManagerOwned, boolPtr(true), armPtr(string(arm)), verbs, DenyReason(entryName(entry, e.sessionID), verbs))
}

func scanLabels(labels []string) (reload, restart, leading bool) {
	for _, label := range labels {
		if reloadRouteRe.MatchString(label) {
			reload = true
		}
		if restartRouteRe.MatchString(label) {
			restart = true
		}
		if _, _, ok := LeadingManagerVerb(label); ok {
			leading = true
		}
	}
	return reload, restart, leading
}

func pageTitleList(topics, goals map[string]string) []string {
	out := make([]string, 0, len(topics)+len(goals))
	for _, title := range topics {
		out = append(out, title)
	}
	for _, title := range goals {
		out = append(out, title)
	}
	return out
}

func entryName(entry map[string]any, fallback string) string {
	name := strings.TrimSpace(textOf(entry["name"]))
	if name == "" {
		return fallback
	}
	return name
}

// DenyReason is the stderr text for a manager-owned menu option.
func DenyReason(sessionName string, verbs []string) string {
	return fmt.Sprintf(
		"DENIED: '%s' is a manager session, and this AskUserQuestion offers a manager-owned action as a menu option: %s.\n"+
			"Manager-owned actions — opening or resuming an approved row, readying a row, filing a task, repairing a page box — are the manager's own work: execute them and report them as a table line, never as a menu.\n"+
			"Execute the action instead (e.g. /supervisor:open \"<name>\" for an approved row), then report the result. The modal is reserved for the operator-only decisions — a `phase: todo` approval, a production-touching or irreversible action, a TDR.\n"+
			"Manager-owned verbs: %s — adding to this list is an operator decision, not a manager one.\n"+
			"Rule: %s.\n"+
			"Kill switch: %s=off\n",
		sessionName, strings.Join(verbs, ", "), strings.Join(ManagerVerbs, " · "), ruleHomes, killSwitchEnv)
}

// RoundAskReason is the stderr text for a modal raised inside an unattended round.
func RoundAskReason(sessionName, label string) string {
	return fmt.Sprintf(
		"DENIED: '%s' is a manager session inside an unattended round (started by `%s`), and a round never asks the operator through a modal — nobody is at this pane, so the question would park here unseen.\n"+
			"Post it as a board card instead: attention-ask post --dedup-key <stable-key> --payload '<question>' --context '<what is blocked>' --option '<a>' --option '<b>' --recommend '<a>', then end the round; the answer arrives as an `Operator answer, via attention board:` line.\n"+
			"Rule: commands/steps/goal-gates.md § One batch per round; docs/attention-and-delegation.md § 5.\n"+
			"An operator-typed prompt (`/ask`, a typed question) keeps its modal.\n"+
			"Kill switch: %s=off\n",
		sessionName, label, killSwitchEnv)
}

// ReloadRouteReason is the deny text for a menu that offers the reload alone.
func ReloadRouteReason(sessionName string) string {
	return fmt.Sprintf(
		"%s: this menu offers `/reload-plugins`, which only the operator can run — it is a harness command with no tool, and the `--reload` lever is reserved to the operator because it types into live panes.\n"+
			"A manager has its own route: `/supervisor:restart <sid>` is a script you run yourself, and the restarted session loads the installed version. Run it, or put it on the menu beside the reload so the operator is choosing between two live routes rather than doing your step. Offering the reload alone is the route choice this guard exists to keep off the board. See `docs/fleet-surface.md` § A plugin install does not reach a running session.",
		sessionName)
}

// RecordPath returns the JSONL record path for one session.
func RecordPath(sessionID string, directory string) string {
	safe := sessionID
	if safe == "" {
		safe = unknownSession
	}
	safe = recordSanitizeRe.ReplaceAllString(safe, "_")
	if safe == "" {
		safe = unknownSession
	}
	return filepath.Join(directory, safe+".jsonl")
}

// WriteRecord appends one record; failures are swallowed.
func WriteRecord(record Record, directory string) string {
	if directory == "" {
		directory = defaultStateDir()
	}
	if err := os.MkdirAll(directory, 0o700); err != nil {
		return ""
	}
	sessionID := ""
	if record.SessionID != nil {
		sessionID = *record.SessionID
	}
	path := RecordPath(sessionID, directory)
	var buf strings.Builder
	encoder := json.NewEncoder(&buf)
	encoder.SetEscapeHTML(false)
	if err := encoder.Encode(record); err != nil {
		return ""
	}
	file, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return ""
	}
	_, writeErr := file.WriteString(buf.String())
	closeErr := file.Close()
	if writeErr != nil || closeErr != nil {
		return ""
	}
	trimRecords(path, recordCapBytes, recordKeep)
	return path
}

func trimRecords(path string, cap int, keep int) {
	info, err := os.Stat(path)
	if err != nil || info.Size() <= int64(cap) {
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
	if err := os.WriteFile(tmp, []byte(strings.Join(lines, "")), 0o600); err != nil {
		return
	}
	_ = os.Rename(tmp, path)
}

func bareRecord(reason string, deps Deps) Record {
	return Record{
		Decision:  DecisionAllow,
		Manager:   nil,
		Reason:    reason,
		SessionID: nil,
		TS:        deps.Now().UTC().Format(time.RFC3339Nano),
		Verbs:     []string{},
	}
}

// Main reads one JSON document on stdin, writes the record, and returns the hook exit code.
func Main(stdin io.Reader, stderr io.Writer, deps Deps) (code int) {
	defer func() {
		if recovered := recover(); recovered != nil {
			WriteRecord(bareRecord(FailOpenInternal, deps), deps.StateDir())
			code = 0
		}
	}()
	data, err := io.ReadAll(stdin)
	if err != nil {
		WriteRecord(bareRecord(FailOpenMalformedStdin, deps), deps.StateDir())
		return 0
	}
	var raw any
	if err := json.Unmarshal(data, &raw); err != nil {
		WriteRecord(bareRecord(FailOpenMalformedStdin, deps), deps.StateDir())
		return 0
	}
	payload, ok := raw.(map[string]any)
	if !ok {
		WriteRecord(bareRecord(FailOpenNonObject, deps), deps.StateDir())
		return 0
	}
	code, text, record := Evaluate(payload, deps)
	WriteRecord(record, deps.StateDir())
	if code == 0 {
		return 0
	}
	_, _ = io.WriteString(stderr, text)
	return code
}
