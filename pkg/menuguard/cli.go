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
	storeURLEnv    = "ATTENTION_STORE_URL"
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
	home, err := os.UserHomeDir()
	if err != nil {
		return filepath.Join(".claude", "state", stateSubdir)
	}
	return filepath.Join(home, ".claude", "state", stateSubdir)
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

func boolPtr(value bool) *bool       { return &value }
func stringPtr(value string) *string { return &value }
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
	sessionID := sessionIDFrom(payload, deps.Getenv)
	var prompt *PromptInfo
	knownSet := false
	knownManager := false
	knownArm := ""

	verdict := func(code int, reason string, manager *bool, arm *string, verbs []string, text string) (int, string, Record) {
		if verbs == nil {
			verbs = []string{}
		}
		return code, text, Record{
			Decision: func() string {
				if code != 0 {
					return DecisionDeny
				}
				return DecisionAllow
			}(),
			Manager:    manager,
			ManagerArm: arm,
			Prompt:     prompt,
			Reason:     reason,
			SessionID:  optionalString(sessionID),
			TS:         deps.Now().UTC().Format(time.RFC3339Nano),
			Verbs:      verbs,
		}
	}

	if strings.ToLower(strings.TrimSpace(deps.Getenv(killSwitchEnv))) == "off" {
		return verdict(0, ReasonKillSwitch, nil, nil, nil, "")
	}
	toolInput := payload["tool_input"]
	if sessionID != "" {
		roundEntry := deps.RegistryEntry(sessionID)
		if roundEntry != nil {
			roundTopics, roundGoals := deps.VaultPageNames()
			if len(roundTopics) > 0 || len(roundGoals) > 0 {
				roundArm := deps.ManagerArm(roundEntry, roundTopics, roundGoals)
				knownSet = true
				knownManager = roundArm != ""
				knownArm = string(roundArm)
				if roundArm != "" {
					hinted, _ := payload["transcript_path"].(string)
					path := ""
					if hinted != "" && deps.IsFile(hinted) {
						path = hinted
					} else {
						path = deps.TranscriptPath(roundEntry)
					}
					found := deps.TurnPrompt(path)
					if found != nil {
						prompt = found
					}
					if found != nil && found.Kind == promptKindRound {
						if !deps.StoreReachable() {
							return verdict(0, ReasonRoundStoreDown, boolPtr(true), armPtr(string(roundArm)), nil, "")
						}
						name := strings.TrimSpace(textOf(roundEntry["name"]))
						if name == "" {
							name = sessionID
						}
						return verdict(2, ReasonRoundAsk, boolPtr(true), armPtr(string(roundArm)), nil, RoundAskReason(name, found.Label))
					}
				}
			}
		}
	}
	labels := OptionLabels(toolInput)
	reloadOffered := false
	restartOffered := false
	leadingVerb := false
	for _, label := range labels {
		if reloadRouteRe.MatchString(label) {
			reloadOffered = true
		}
		if restartRouteRe.MatchString(label) {
			restartOffered = true
		}
		if _, _, ok := LeadingManagerVerb(label); ok {
			leadingVerb = true
		}
	}
	if !reloadOffered && !leadingVerb {
		var manager *bool
		var arm *string
		if knownSet {
			manager = boolPtr(knownManager)
			arm = armPtr(knownArm)
		}
		return verdict(0, ReasonNoAction, manager, arm, nil, "")
	}
	if sessionID == "" {
		return verdict(0, FailOpenNoSession, nil, nil, nil, "")
	}
	entry := deps.RegistryEntry(sessionID)
	if entry == nil {
		return verdict(0, FailOpenUnknownSession, nil, nil, nil, "")
	}
	topics, goals := deps.VaultPageNames()
	if len(topics) == 0 && len(goals) == 0 {
		return verdict(0, FailOpenNoVault, nil, nil, nil, "")
	}
	pageTitles := make([]string, 0, len(topics)+len(goals))
	for _, title := range topics {
		pageTitles = append(pageTitles, title)
	}
	for _, title := range goals {
		pageTitles = append(pageTitles, title)
	}
	var taskIndex map[string][]string
	taskAtHead := func(head string) bool {
		if taskIndex == nil {
			taskIndex = map[string][]string{}
			for lowered := range deps.TaskPageTitles() {
				fields := strings.Fields(lowered)
				first := ""
				if len(fields) > 0 {
					first = fields[0]
				}
				taskIndex[first] = append(taskIndex[first], lowered)
			}
		}
		if head == "" {
			return false
		}
		lowered := strings.ToLower(head)
		fields := strings.Fields(lowered)
		if len(fields) == 0 {
			return false
		}
		for _, title := range taskIndex[fields[0]] {
			if strings.HasPrefix(lowered, title) {
				return true
			}
		}
		return false
	}
	verbs := ManagerOwnedActionsIn(toolInput, pageTitles, taskAtHead)
	arm := deps.ManagerArm(entry, topics, goals)
	if reloadOffered && !restartOffered {
		if arm == "" {
			return verdict(0, ReasonNonManager, boolPtr(false), nil, nil, "")
		}
		name := strings.TrimSpace(textOf(entry["name"]))
		if name == "" {
			name = sessionID
		}
		return verdict(2, ReasonReloadRoute, boolPtr(true), armPtr(string(arm)), nil, ReloadRouteReason(name))
	}
	if len(verbs) == 0 {
		return verdict(0, ReasonNoAction, boolPtr(arm != ""), armPtr(string(arm)), nil, "")
	}
	if arm == "" {
		return verdict(0, ReasonNonManager, boolPtr(false), nil, verbs, "")
	}
	name := strings.TrimSpace(textOf(entry["name"]))
	if name == "" {
		name = sessionID
	}
	return verdict(2, ReasonManagerOwned, boolPtr(true), armPtr(string(arm)), verbs, DenyReason(name, verbs))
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
			"Post it as a board card instead: python3 \"${CLAUDE_PLUGIN_ROOT}/scripts/attention-ask.py\" post --dedup-key <stable-key> --payload '<question>' --context '<what is blocked>' --option '<a>' --option '<b>' --recommend '<a>', then end the round; the answer arrives as an `Operator answer, via attention board:` line.\n"+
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
	if err := os.MkdirAll(directory, 0o755); err != nil {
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
	file, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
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
	if err := os.WriteFile(tmp, []byte(strings.Join(lines, "")), 0o644); err != nil {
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
