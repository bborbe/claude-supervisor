// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

// Package delivermessage is the Go port of `scripts/deliver-message.py`: deliver one
// message or one gate answer to a live session, addressed by session id.
package delivermessage

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"time"

	"github.com/bborbe/claude-supervisor/pkg"
	"github.com/bborbe/claude-supervisor/pkg/paneclient"
	"github.com/bborbe/claude-supervisor/pkg/sessionidentity"
)

const wrapperDefault = "http://127.0.0.1:18090"

const (
	paneAttempts      = 4
	paneRetryDelay    = 2 * time.Second
	paneReadyTimeout  = 8 * time.Second
	paneConfirmTimout = 8 * time.Second
	panePollInterval  = 250 * time.Millisecond
	paneSendAttempts  = 2
	paneSubmitDelay   = time.Second
)

var verdicts = map[string]bool{
	"LIVE": true, "ABSENT": true, "UNKNOWN": true, "AMBIGUOUS": true, "MALFORMED": true,
}

// Deps are the injected collaborators, for tests.
type Deps struct {
	BaseURL      string
	Liveness     func(ctx context.Context, sessionID string) (verdict, detail string, ok bool)
	RosterRow    func(ctx context.Context, sessionID string) (row map[string]any, why string, failed bool)
	Post         func(ctx context.Context, path string, payload map[string]any) (status int, body any, transportFailed bool)
	MCPCall      func(ctx context.Context, name string, arguments map[string]any) (result any, errVal any, unknown bool)
	ResolveAgent func(ctx context.Context, sessionID string) (handle, why string)
	PaneFor      func(sessionID string) (paneID, reason string)
	PaneDeliver  func(paneID, text string) (verdict, detail string)
}

// DefaultDeps wires the production implementations.
func DefaultDeps() Deps {
	base := wrapperBase()
	client := &http.Client{
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
	deps := Deps{BaseURL: base}
	deps.Liveness = func(ctx context.Context, sid string) (string, string, bool) {
		return realLiveness(ctx, sid)
	}
	deps.RosterRow = func(ctx context.Context, sid string) (map[string]any, string, bool) {
		return realRosterRow(ctx, client, base, sid)
	}
	deps.Post = func(ctx context.Context, path string, payload map[string]any) (int, any, bool) {
		return realPost(ctx, client, base, path, payload)
	}
	deps.MCPCall = func(ctx context.Context, name string, args map[string]any) (any, any, bool) {
		return realMCPCall(ctx, client, base, name, args)
	}
	deps.ResolveAgent = func(ctx context.Context, sid string) (string, string) {
		return realResolveAgent(ctx, deps, sid)
	}
	deps.PaneFor = realPaneForSession
	deps.PaneDeliver = realPaneDeliver
	return deps
}
func resolveAgent(ctx context.Context, deps Deps, sid string) (string, string) {
	if deps.ResolveAgent != nil {
		return deps.ResolveAgent(ctx, sid)
	}
	return realResolveAgent(ctx, deps, sid)
}
func paneFor(deps Deps, sid string) (string, string) {
	if deps.PaneFor != nil {
		return deps.PaneFor(sid)
	}
	return realPaneForSession(sid)
}
func paneDeliver(deps Deps, paneID, text string) (string, string) {
	if deps.PaneDeliver != nil {
		return deps.PaneDeliver(paneID, text)
	}
	return realPaneDeliver(paneID, text)
}
func mcpCall(ctx context.Context, deps Deps, name string, args map[string]any) (any, any, bool) {
	if deps.MCPCall != nil {
		return deps.MCPCall(ctx, name, args)
	}
	return realMCPCall(ctx, &http.Client{}, deps.BaseURL, name, args)
}
func realLiveness(ctx context.Context, sessionID string) (string, string, bool) {
	wrapper := os.Getenv("CLAUDE_WRAPPER_BIN")
	if wrapper == "" {
		wrapper = "claude-wrapper"
	}
	runCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	cmd := exec.CommandContext(runCtx, wrapper, "liveness-oracle", "--check", sessionID) //nolint:gosec // G702: wrapper is the operator-configured binary; the session id is an argv element
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	err := cmd.Run()
	rc := 0
	if err != nil {
		if exitErr, ok := err.(*exec.ExitError); ok {
			rc = exitErr.ExitCode()
		} else {
			return "", "liveness check failed: " + err.Error(), false
		}
	}
	for _, stream := range []string{stdout.String(), stderr.String()} {
		for _, line := range strings.Split(stream, "\n") {
			tokens := strings.Fields(line)
			if len(tokens) == 0 || !verdicts[tokens[0]] {
				continue
			}
			verdict := tokens[0]
			agrees := (rc == 0) == (verdict == "LIVE")
			if !agrees {
				return "", fmt.Sprintf(
					"liveness verdict %s disagrees with exit %d; refusing to act on either",
					verdict, rc), false
			}
			return verdict, strings.TrimSpace(line), true
		}
	}
	return "", "the liveness reader printed no recognisable verdict", false
}
func decodeBody(raw []byte) any {
	var parsed any
	if err := json.Unmarshal(raw, &parsed); err != nil {
		return string(raw)
	}
	return parsed
}
func realRosterRow(ctx context.Context, client *http.Client, base, sessionID string) (map[string]any, string, bool) {
	runCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(runCtx, http.MethodGet, base+"/api/1.0/sessions", nil)
	if err != nil {
		return nil, "roster read failed: " + err.Error(), true
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, "roster read failed: " + err.Error(), true
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, "roster read failed: " + err.Error(), true
	}
	var rows any
	if err := json.Unmarshal(raw, &rows); err != nil {
		return nil, "roster read failed: " + err.Error(), true
	}
	list, ok := rows.([]any)
	if !ok {
		return nil, "roster answered a non-list, not a list of sessions", true
	}
	for _, item := range list {
		row, ok := item.(map[string]any)
		if ok && row["id"] == sessionID {
			return row, "", false
		}
	}
	return nil, "", false
}
func realPost(ctx context.Context, client *http.Client, base, path string, payload map[string]any) (int, any, bool) {
	raw, _ := json.Marshal(payload)
	runCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(runCtx, http.MethodPost, base+path, bytes.NewReader(raw))
	if err != nil {
		return 0, err.Error(), true
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := client.Do(req)
	if err != nil {
		return 0, err.Error(), true
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, decodeBody(body), false
}
func realMCPCall(ctx context.Context, client *http.Client, base, name string, arguments map[string]any) (any, any, bool) {
	body := map[string]any{
		"jsonrpc": "2.0", "id": 1, "method": "tools/call",
		"params": map[string]any{"name": name, "arguments": arguments},
	}
	raw, _ := json.Marshal(body)
	runCtx, cancel := context.WithTimeout(ctx, 120*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(runCtx, http.MethodPost, base+"/supervisor/mcp", bytes.NewReader(raw))
	if err != nil {
		return nil, err.Error(), true
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	resp, err := client.Do(req)
	if err != nil {
		return nil, err.Error(), true
	}
	defer resp.Body.Close()
	respBody, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, err.Error(), true
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Sprintf("HTTP %d: %s", resp.StatusCode, string(respBody)), false
	}
	var reply map[string]any
	if err := json.Unmarshal(respBody, &reply); err != nil {
		return nil, err.Error(), true
	}
	if errVal, ok := reply["error"]; ok {
		return nil, errVal, false
	}
	result := reply["result"]
	if resMap, ok := result.(map[string]any); ok {
		if isErr, _ := resMap["isError"].(bool); isErr {
			return nil, resMap, false
		}
	}
	return result, nil, false
}
func mcpText(result any) string {
	resMap, ok := result.(map[string]any)
	if !ok {
		return ""
	}
	blocks, ok := resMap["content"].([]any)
	if !ok || len(blocks) == 0 {
		return ""
	}
	first, ok := blocks[0].(map[string]any)
	if !ok {
		return ""
	}
	text, _ := first["text"].(string)
	return text
}
func mcpErrorUncertain(errVal any) bool {
	text := ""
	if m, ok := errVal.(map[string]any); ok {
		text = mcpText(m)
		if text == "" {
			raw, _ := json.Marshal(m)
			text = string(raw)
		}
	} else if errVal != nil {
		text = fmt.Sprint(errVal)
	}
	low := strings.ToLower(text)
	return strings.Contains(low, "never showed the message as submitted") ||
		strings.Contains(low, "keystrokes reached the pty")
}
func mcpDeliveryVerdict(result any) string {
	raw := mcpText(result)
	var payload any
	if raw != "" {
		if json.Unmarshal([]byte(raw), &payload) != nil {
			payload = nil
		}
	}
	payloadMap, ok := payload.(map[string]any)
	if !ok {
		return "unknown"
	}
	for _, key := range []string{"delivered", "sent"} {
		value, ok := payloadMap[key]
		if !ok {
			continue
		}
		switch v := value.(type) {
		case bool:
			if v {
				return "delivered"
			}
			return "refused"
		case string:
			normalized := strings.ToLower(strings.TrimSpace(v))
			if normalized == "true" || normalized == "delivered" {
				return "delivered"
			}
			if normalized == "false" || normalized == "refused" {
				return "refused"
			}
		}
		return "unknown"
	}
	return "unknown"
}
func realResolveAgent(ctx context.Context, deps Deps, sessionID string) (string, string) {
	result, errVal, unknown := mcpCall(ctx, deps, "list_agents", map[string]any{})
	if unknown {
		return "", "no response from the wrapper while resolving the agent handle"
	}
	if errVal != nil {
		return "", fmt.Sprintf("list_agents failed: %v", errVal)
	}
	raw := mcpText(result)
	var rows any
	if raw != "" {
		if json.Unmarshal([]byte(raw), &rows) != nil {
			rows = nil
		}
	}
	list, ok := rows.([]any)
	if !ok {
		return "", "list_agents returned an unreadable roster"
	}
	for _, item := range list {
		row, ok := item.(map[string]any)
		if !ok {
			continue
		}
		if row["session_id"] == sessionID || row["agent_id"] == sessionID {
			if handle, ok := row["agent_id"].(string); ok && handle != "" {
				return handle, ""
			}
		}
	}
	return "", "the roster holds no row for " + sessionID
}
func accepted(status int, body any, isAnswer bool) bool {
	if isAnswer {
		return status >= 200 && status < 300
	}
	if status != 202 {
		return false
	}
	m, ok := body.(map[string]any)
	return ok && m["status"] == "sent"
}
func sessionPids(sessionID string) []int {
	target := strings.ToLower(strings.TrimSpace(sessionID))
	if target == "" {
		return nil
	}
	entries, ok := sessionidentity.NewRegistry(os.Getenv("SUPERVISOR_SESSIONS_DIR")).ReadEntries()
	if !ok {
		return nil
	}
	var pids []int
	for _, rec := range entries {
		sid, _ := rec.Data["sessionId"].(string)
		if strings.ToLower(strings.TrimSpace(sid)) != target {
			continue
		}
		if pid, ok := rec.Data["pid"].(float64); ok {
			pids = append(pids, int(pid))
		}
	}
	return pids
}
func wrapperBase() string {
	base := os.Getenv("SUPERVISOR_WRAPPER_URL")
	if base == "" {
		base = wrapperDefault
	}
	return strings.TrimRight(base, "/")
}

// dtachTargetPrefix marks a paneFor answer that is a dtach socket rather than a
// WezTerm pane id: a detached dtach-wrapped session has no pane, and its socket
// is the terminal the text routes address.
const dtachTargetPrefix = "dtach:"

func dtachSocketOf(target string) (string, bool) {
	if !strings.HasPrefix(target, dtachTargetPrefix) {
		return "", false
	}
	socket := strings.TrimPrefix(target, dtachTargetPrefix)
	return socket, socket != ""
}

// realDtachSocketForSession resolves the dtach socket hosting the session's
// claude process: registry pid → parent dtach server argv → socket. "" when the
// session is not dtach-wrapped.
func realDtachSocketForSession(sessionID string) string {
	snap, err := pkg.ReadDtachSnapshot(context.Background())
	if err != nil {
		return ""
	}
	for _, pid := range sessionPids(sessionID) {
		if socket := snap.SocketForPID(pid); socket != "" {
			return socket
		}
	}
	return ""
}

func realPaneForSession(sessionID string) (string, string) {
	pane, reason := pkg.ResolvePane(context.Background(), sessionID, pkg.PaneLookupEffects{
		PaneList: func(ctx context.Context) []pkg.PaneInfo {
			list, err := paneclient.FromEnv().List(ctx)
			if err != nil {
				return nil
			}
			out := make([]pkg.PaneInfo, 0, len(list))
			for _, item := range list {
				out = append(out, pkg.PaneInfo{PaneID: strconv.Itoa(item.PaneID), TTYName: item.TTYName})
			}
			return out
		},
		RegistryRecords: func(_ context.Context, sid string) []int { return sessionPids(sid) },
		PIDTTY: func(ctx context.Context, pid int) (string, bool) {
			out, err := exec.CommandContext(ctx, "ps", "-o", "tty=", "-p", strconv.Itoa(pid)).Output() //nolint:gosec // G204: argv is fixed; pid is an integer from the session registry
			if err != nil {
				return "", false
			}
			return strings.TrimSpace(string(out)), true
		},
	})
	if pane != "" {
		return pane, string(reason)
	}
	// A dtach-wrapped session's claude runs on the dtach server's pty, not on a
	// pane tty, so the pid → tty → pane join misses it (and a detached session
	// has no pane at all). Its dtach socket is the addressable terminal.
	if socket := realDtachSocketForSession(sessionID); socket != "" {
		return dtachTargetPrefix + socket, ""
	}
	return pane, string(reason)
}
func paneRead(paneID string) (string, bool) {
	if socket, ok := dtachSocketOf(paneID); ok {
		out, err := paneclient.FromEnv().DtachReadText(context.Background(), socket)
		if err != nil {
			return "", false
		}
		return out, true
	}
	id, err := strconv.Atoi(paneID)
	if err != nil {
		return "", false
	}
	out, err := paneclient.FromEnv().ReadText(context.Background(), id, true)
	if err != nil {
		return "", false
	}
	return out, true
}
func paneSendText(paneID, payload string) (bool, string) {
	if socket, ok := dtachSocketOf(paneID); ok {
		if err := paneclient.FromEnv().DtachSend(context.Background(), socket, payload); err != nil {
			return false, "send-text failed: " + err.Error()
		}
		return true, ""
	}
	id, err := strconv.Atoi(paneID)
	if err != nil {
		return false, "send-text failed: " + err.Error()
	}
	if err := paneclient.FromEnv().TypeText(context.Background(), id, payload); err != nil {
		return false, "send-text failed: " + err.Error()
	}
	return true, ""
}
func splitLines(text string) []string {
	return strings.Split(strings.ReplaceAll(strings.ReplaceAll(text, "\r\n", "\n"), "\r", "\n"), "\n")
}
func submissionHead(message string) string {
	for _, line := range splitLines(message) {
		stripped := strings.TrimSpace(line)
		if stripped != "" {
			runes := []rune(stripped)
			if len(runes) > 40 {
				return string(runes[:40])
			}
			return stripped
		}
	}
	return ""
}
func submissionConfirmed(screen string, ok bool, message string) bool {
	head := submissionHead(message)
	if head == "" || !ok {
		return false
	}
	seen := false
	for _, line := range splitLines(screen) {
		plain := pkg.StripANSI(line)
		if !seen {
			if strings.Contains(plain, head) {
				seen = true
			}
			continue
		}
		if strings.HasPrefix(strings.TrimSpace(plain), "❯") {
			return true
		}
	}
	return false
}

// dtachSubmissionConfirmed reports whether the session text carries the
// message's first line. The dtach read is the transcript tail, which has no
// prompt glyph, so the marker itself is the confirmation.
func dtachSubmissionConfirmed(screen string, ok bool, message string) bool {
	head := submissionHead(message)
	if head == "" || !ok {
		return false
	}
	for _, line := range splitLines(screen) {
		if strings.Contains(pkg.StripANSI(line), head) {
			return true
		}
	}
	return false
}

// realDtachDeliver delivers one message to a dtach-wrapped session through its
// socket: `dtach -p` writes the text and a carriage return, and the transcript
// tail confirms the turn started. There is no composer glyph to wait for — a
// detached session has no pane rendering one.
func realDtachDeliver(socket, text string) (string, string) {
	target := dtachTargetPrefix + socket
	if ok, why := paneSendText(target, text); !ok {
		return "refused", why
	}
	time.Sleep(paneSubmitDelay)
	if ok, why := paneSendText(target, "\r"); !ok {
		return "unknown", why
	}
	sends := 1
	for {
		deadline := time.Now().Add(paneConfirmTimout)
		for time.Now().Before(deadline) {
			screen, ok := paneRead(target)
			if dtachSubmissionConfirmed(screen, ok, text) {
				return "delivered", ""
			}
			time.Sleep(panePollInterval)
		}
		if sends >= paneSendAttempts {
			break
		}
		if ok, why := paneSendText(target, "\r"); !ok {
			return "unknown", why
		}
		sends++
	}
	return "unknown", fmt.Sprintf(
		"dtach session %s never showed the message as submitted after %d send attempts", socket, sends)
}

func realPaneDeliver(paneID, text string) (string, string) {
	if socket, ok := dtachSocketOf(paneID); ok {
		return realDtachDeliver(socket, text)
	}
	deadline := time.Now().Add(paneReadyTimeout)
	for {
		screen, ok := paneRead(paneID)
		if ok && pkg.PaneIsReady(screen) {
			break
		}
		if !time.Now().Before(deadline) {
			return "refused", "composer not empty — pane not idle at a prompt"
		}
		time.Sleep(panePollInterval)
	}
	if ok, why := paneSendText(paneID, text); !ok {
		return "refused", why
	}
	time.Sleep(paneSubmitDelay)
	if ok, why := paneSendText(paneID, "\r"); !ok {
		return "unknown", why
	}
	sends := 1
	for {
		deadline := time.Now().Add(paneConfirmTimout)
		for time.Now().Before(deadline) {
			screen, ok := paneRead(paneID)
			if submissionConfirmed(screen, ok, text) {
				return "delivered", ""
			}
			time.Sleep(panePollInterval)
		}
		if sends >= paneSendAttempts {
			break
		}
		if ok, why := paneSendText(paneID, "\r"); !ok {
			return "unknown", why
		}
		sends++
	}
	return "unknown", fmt.Sprintf(
		"pane %s never showed the message as submitted after %d send attempts", paneID, sends)
}
func deliverViaPane(deps Deps, sessionID, text, verdict string, controls []any, out io.Writer) (string, string, string) {
	paneID, _ := paneFor(deps, sessionID)
	if paneID == "" {
		return "", "", ""
	}
	paneVerdict, paneDetail := paneDeliver(deps, paneID, text)
	if paneVerdict != "delivered" {
		return paneVerdict, paneID, paneDetail
	}
	writeJSON(out,
		kv{"session_id", sessionID}, kv{"liveness", verdict}, kv{"controls", controls},
		kv{"channel", "pane"}, kv{"pane_id", paneID}, kv{"delivered", true},
		kv{"delivery", "delivered"})
	return "delivered", paneID, ""
}

// Run executes the deliver-message CLI.
func Run(argv []string, out, errOut io.Writer) int {
	return RunWithDeps(context.Background(), argv, out, errOut, DefaultDeps())
}

// RunWithDeps executes the CLI with injected dependencies.
//
//nolint:gocognit,gocyclo,funlen,maintidx // mirrors the Python main's branch flow.
func RunWithDeps(ctx context.Context, argv []string, out, errOut io.Writer, deps Deps) int {
	if deps.BaseURL == "" {
		deps.BaseURL = wrapperBase()
	}
	args, errMsg := parseArgs(argv)
	if errMsg != "" {
		fmt.Fprint(errOut, usageLine)
		fmt.Fprintf(errOut, "deliver-message.py: error: %s\n", errMsg)
		return 2
	}
	if args.help {
		fmt.Fprint(out, helpText)
		return 0
	}
	isAnswer := args.answerSet
	if !isAnswer && args.text == "" {
		fmt.Fprintln(errOut, "REFUSED: --text must not be empty")
		return 1
	}
	if isAnswer && args.answer == "" {
		fmt.Fprintln(errOut, "REFUSED: --answer must not be empty")
		return 1
	}
	if isAnswer && args.behavior == "" {
		fmt.Fprintln(errOut, "REFUSED: --answer requires --behavior allow|deny")
		return 1
	}
	if !isAnswer && (args.behavior != "" || args.message != "") {
		fmt.Fprintln(errOut, "REFUSED: --behavior and --message only apply with --answer")
		return 1
	}
	var verdict, detail string
	var ok bool
	if deps.Liveness != nil {
		verdict, detail, ok = deps.Liveness(ctx, args.sessionID)
	} else {
		verdict, detail, ok = realLiveness(ctx, args.sessionID)
	}
	if !ok {
		fmt.Fprintf(errOut, "REFUSED: %s; nothing sent\n", detail)
		return 2
	}
	if verdict != "LIVE" {
		fmt.Fprintf(errOut, "REFUSED: %s\n", detail)
		return 1
	}
	var row map[string]any
	var why string
	var failed bool
	if deps.RosterRow != nil {
		row, why, failed = deps.RosterRow(ctx, args.sessionID)
	} else {
		row, why, failed = realRosterRow(ctx, &http.Client{}, deps.BaseURL, args.sessionID)
	}
	if failed {
		fmt.Fprintf(errOut, "REFUSED: %s; nothing sent\n", why)
		return 2
	}
	if row == nil && (isAnswer || args.nudge) {
		fmt.Fprintf(errOut, "REFUSED: the wrapper holds no row for %s; nothing sent\n", args.sessionID)
		return 1
	}
	controls := []any{}
	if row != nil {
		if c, ok := row["controls"].([]any); ok {
			controls = c
		}
	}
	if !isAnswer && row != nil && !containsString(controls, "message") {
		fmt.Fprintf(errOut, "REFUSED: %s is live but offers no message control (controls=%s); nothing sent\n", args.sessionID, pyReprList(controls))
		return 1
	}
	quoted := quote(args.sessionID)
	var path string
	var payload map[string]any
	if !isAnswer {
		path = "/api/1.0/sessions/" + quoted + "/message"
		payload = map[string]any{"text": args.text}
	} else {
		path = "/api/1.0/sessions/" + quoted + "/answer"
		payload = map[string]any{"request_id": args.answer, "behavior": args.behavior}
		if args.message != "" {
			payload["message"] = args.message
		}
	}
	useMCP := !isAnswer && !args.nudge
	channel := "rest"
	if useMCP {
		channel = "send_agent_message"
	}
	if args.dryRun {
		doc := []kv{
			{"session_id", args.sessionID}, {"liveness", verdict}, {"controls", controls},
			{"path", path}, {"channel", channel}, {"delivered", false}, {"dry_run", true},
		}
		if useMCP && row == nil {
			handle, why := resolveAgent(ctx, deps, args.sessionID)
			if handle == "" {
				doc = append(doc, kv{"error", why})
				writeJSON(out, doc...)
				fmt.Fprintf(errOut, "REFUSED: %s\n", why)
				return 1
			}
			doc = append(doc, kv{"agent_id", handle})
		}
		writeJSON(out, doc...)
		return 0
	}
	if useMCP { //nolint:nestif // mirrors the Python branch flow
		handle, why := resolveAgent(ctx, deps, args.sessionID)
		if handle == "" {
			paneVerdict, paneID, paneDetail := deliverViaPane(deps, args.sessionID, args.text, verdict, controls, out)
			if paneVerdict == "delivered" {
				return 0
			}
			if paneVerdict == "unknown" {
				writeJSON(out,
					kv{"session_id", args.sessionID}, kv{"liveness", verdict}, kv{"controls", controls},
					kv{"channel", "pane"}, kv{"pane_id", paneID}, kv{"delivered", nil},
					kv{"delivery", "unknown"})
				fmt.Fprintf(errOut, "REFUSED: pane %s fallback delivery unknown: %s\n", paneID, paneDetail)
				return 2
			}
			writeJSON(out,
				kv{"session_id", args.sessionID}, kv{"channel", channel},
				kv{"delivered", false}, kv{"error", why})
			if paneID != "" {
				fmt.Fprintf(errOut, "REFUSED: pane %s fallback did not deliver: %s\n", paneID, paneDetail)
			}
			fmt.Fprintf(errOut, "REFUSED: %s\n", why)
			return 1
		}
		result, errVal, unknown := mcpCall(ctx, deps, "send_agent_message", map[string]any{"agent_id": handle, "text": args.text})
		if unknown {
			writeJSON(out,
				kv{"session_id", args.sessionID}, kv{"channel", channel},
				kv{"delivered", nil}, kv{"delivery", "unknown"}, kv{"error", errVal})
			fmt.Fprintln(errOut, "REFUSED: no response from the wrapper; delivery unknown")
			return 2
		}
		delivery := "unknown"
		if errVal == nil {
			delivery = mcpDeliveryVerdict(result)
		} else if !mcpErrorUncertain(errVal) {
			delivery = "refused"
		}
		var delivered any
		switch delivery {
		case "delivered":
			delivered = true
		case "refused":
			delivered = false
		}
		res := result
		if errVal != nil {
			res = errVal
		}
		writeJSON(out,
			kv{"session_id", args.sessionID}, kv{"liveness", verdict}, kv{"controls", controls},
			kv{"channel", channel}, kv{"delivered", delivered}, kv{"delivery", delivery},
			kv{"result", res})
		if delivery == "delivered" {
			return 0
		}
		if delivery == "unknown" {
			fmt.Fprintln(errOut, "REFUSED: the wrapper answered without a delivery signal; delivery unknown")
			return 2
		}
		paneVerdict, paneID, paneDetail := deliverViaPane(deps, args.sessionID, args.text, verdict, controls, out)
		if paneVerdict == "delivered" {
			return 0
		}
		if paneVerdict == "unknown" {
			writeJSON(out,
				kv{"session_id", args.sessionID}, kv{"liveness", verdict}, kv{"controls", controls},
				kv{"channel", "pane"}, kv{"pane_id", paneID}, kv{"delivered", nil},
				kv{"delivery", "unknown"})
			fmt.Fprintf(errOut, "REFUSED: pane %s fallback delivery unknown: %s\n", paneID, paneDetail)
			return 2
		}
		if paneID != "" {
			fmt.Fprintf(errOut, "REFUSED: pane %s fallback did not deliver: %s\n", paneID, paneDetail)
		}
		msg := ""
		if errVal != nil {
			msg = fmt.Sprint(errVal)
		} else {
			msg = mcpText(result)
		}
		fmt.Fprintf(errOut, "REFUSED: send_agent_message did not deliver: %s\n", msg)
		return 1
	}
	var status int
	var body any
	var transportFailed bool
	if deps.Post != nil {
		status, body, transportFailed = deps.Post(ctx, path, payload)
	} else {
		status, body, transportFailed = realPost(ctx, &http.Client{}, deps.BaseURL, path, payload)
	}
	if transportFailed {
		writeJSON(out,
			kv{"session_id", args.sessionID}, kv{"path", path}, kv{"delivered", nil},
			kv{"delivery", "unknown"}, kv{"error", body})
		fmt.Fprintln(errOut, "REFUSED: no response from the wrapper; delivery unknown")
		return 2
	}
	okDelivered := accepted(status, body, isAnswer)
	writeJSON(out,
		kv{"session_id", args.sessionID}, kv{"liveness", verdict}, kv{"controls", controls},
		kv{"path", path}, kv{"http_status", status}, kv{"delivered", okDelivered},
		kv{"body", body})
	if !okDelivered {
		fmt.Fprintf(errOut, "REFUSED: the wrapper answered %d; nothing delivered\n", status)
		return 1
	}
	return 0
}
func quote(value string) string {
	const unreserved = "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789-_.~"
	var b strings.Builder
	for i := 0; i < len(value); i++ {
		c := value[i]
		if strings.IndexByte(unreserved, c) >= 0 {
			b.WriteByte(c)
		} else {
			fmt.Fprintf(&b, "%%%02X", c)
		}
	}
	return b.String()
}
func containsString(items []any, want string) bool {
	for _, item := range items {
		if s, ok := item.(string); ok && s == want {
			return true
		}
	}
	return false
}
func pyReprList(items []any) string {
	parts := make([]string, 0, len(items))
	for _, item := range items {
		parts = append(parts, "'"+fmt.Sprint(item)+"'")
	}
	return "[" + strings.Join(parts, ", ") + "]"
}

// kv is one key/value pair of a Python-ordered JSON object.
type kv struct {
	key   string
	value any
}

// orderedObject is a JSON object whose key order is preserved.
type orderedObject []kv

func (o orderedObject) MarshalJSON() ([]byte, error) {
	parts := make([]string, 0, len(o))
	for _, pair := range o {
		key, _ := json.Marshal(pair.key)
		value, err := json.Marshal(pair.value)
		if err != nil {
			return nil, err
		}
		parts = append(parts, string(key)+":"+string(value))
	}
	return []byte("{" + strings.Join(parts, ",") + "}"), nil
}
func writeJSON(out io.Writer, pairs ...kv) {
	raw, err := pkg.PyJSONDumps(orderedObject(pairs))
	if err != nil {
		return
	}
	text := string(raw)
	text = strings.ReplaceAll(text, `\u0008`, `\b`)
	text = strings.ReplaceAll(text, `\u000c`, `\f`)
	var b strings.Builder
	for _, r := range text {
		switch {
		case r > 0xFFFF:
			v := r - 0x10000
			fmt.Fprintf(&b, `\u%04x\u%04x`, 0xD800+(v>>10), 0xDC00+(v&0x3FF))
		case r > 0x7f:
			fmt.Fprintf(&b, `\u%04x`, r)
		default:
			b.WriteRune(r)
		}
	}
	fmt.Fprintln(out, b.String())
}
