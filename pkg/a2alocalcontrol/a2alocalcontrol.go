// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

// Package a2alocalcontrol drives the a2a-worker-controller's CONTROL call against the
// LOCAL backend (`create`, `list`, `stop`), mirroring `server/a2a-client.mjs`: one-shot
// `{"data": ...}` part, one operation field. Exit codes: 0 OK, 1 TRANSPORT, 2 CONTROLLER_FAILED
// (TASK_STATE_FAILED — UNKNOWN, reconcile via `list`), 3 UNREADABLE, 4 NO_TOKEN.
// ⚠️ THE TOKEN IS RESOLVED AT RUN TIME AND NEVER PRINTED; reply token keys are redacted.
package a2alocalcontrol

import (
	"bytes"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
)

const (
	// EndpointDefault, EndpointEnv and TokenEnv name the local backend's endpoint and token.
	EndpointDefault = "http://localhost:8092/a2a"
	EndpointEnv     = "SUPERVISOR_A2A_URL_LOCAL"
	TokenEnv        = "A2A_AUTH_TOKEN" //nolint:gosec // an env var NAME, not a credential
	// TokenKey is the TeamVault key the control token is resolved from. The VALUE is never logged.
	TokenKey = "pLv8Mw"
)

const (
	OK                = 0
	TRANSPORT         = 1
	CONTROLLER_FAILED = 2
	UNREADABLE        = 3
	NO_TOKEN          = 4
)

const (
	sendMethod  = "SendMessage"
	userRole    = "ROLE_USER"
	stateFailed = "TASK_STATE_FAILED"
	timeoutSecs = 30
)

var (
	sseFrame  = regexp.MustCompile(`(?m)^\s*data:`)
	secretKey = regexp.MustCompile(`(?i)token|secret|password`)
)

func endpointFor(explicit string) string {
	if explicit != "" {
		return strings.TrimRight(explicit, "/")
	}
	if env := os.Getenv(EndpointEnv); env != "" {
		return strings.TrimRight(env, "/")
	}
	return EndpointDefault
}

func teamvaultConfig() string {
	if explicit := os.Getenv("SUPERVISOR_TEAMVAULT_CONFIG"); explicit != "" {
		return explicit
	}
	if explicit := os.Getenv("TEAMVAULT_CONFIG"); explicit != "" {
		return explicit
	}
	home := os.Getenv("HOME")
	if home == "" {
		if resolved, err := os.UserHomeDir(); err == nil {
			home = resolved
		}
	}
	return filepath.Join(home, ".config", "teamvault-cli", "config.json")
}

func teamvaultPassword(key string, errOut io.Writer) (string, bool) {
	cli := os.Getenv("SUPERVISOR_TEAMVAULT_CLI")
	if cli == "" {
		cli = "teamvault-cli"
	}
	argv := []string{
		"password",
		"--teamvault-config=" + teamvaultConfig(),
		"--teamvault-key=" + key,
	}
	cmd := exec.Command(cli, argv...) //nolint:gosec // G702: cli is the operator's teamvault-cli path
	var out, errBuf bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &errBuf
	if err := cmd.Run(); err != nil {
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) {
			fmt.Fprintf(errOut, "a2a-local-control: teamvault-cli failed for key %s: %s\n",
				key, strings.TrimSpace(errBuf.String()))
			return "", false
		}
		fmt.Fprintf(errOut, "a2a-local-control: cannot run %s for key %s: %s\n", cli, key, err.Error())
		return "", false
	}
	value := strings.TrimSpace(out.String())
	if value == "" {
		fmt.Fprintf(errOut, "a2a-local-control: teamvault-cli returned an empty value for key %s\n", key)
		return "", false
	}
	return value, true
}

func resolveToken(errOut io.Writer) (string, bool) {
	if explicit := os.Getenv(TokenEnv); explicit != "" {
		return explicit, true
	}
	return teamvaultPassword(TokenKey, errOut)
}

func controlRequest(operation, task, vault, firstStep, workerID string) map[string]any {
	switch operation {
	case "list":
		return map[string]any{"operation": "list"}
	case "stop":
		if workerID != "" {
			return map[string]any{"operation": "stop", "stop": map[string]any{"worker_id": workerID}}
		}
	case "create":
		if task != "" {
			create := map[string]any{"task": task}
			if vault != "" {
				create["vault"] = vault
			}
			if firstStep != "" {
				create["first_step"] = firstStep
			}
			return map[string]any{"operation": "create", "create": create}
		}
	}
	return nil
}

func sendRequestFor(endpoint, token string, request map[string]any) (string, map[string]string, map[string]any) {
	headers := map[string]string{
		"content-type":  "application/json",
		"authorization": "Bearer " + token,
	}
	body := map[string]any{
		"jsonrpc": "2.0",
		"id":      1,
		"method":  sendMethod,
		"params": map[string]any{
			"message": map[string]any{
				"messageId": newUUID(),
				"role":      userRole,
				"parts":     []any{map[string]any{"data": request}},
				"contextId": newUUID(),
			},
		},
	}
	return endpoint, headers, body
}

type httpResult struct {
	status  int
	text    string
	reached bool
	reason  string
}

func post(url string, headers map[string]string, body map[string]any) httpResult {
	payload, err := json.Marshal(body)
	if err != nil {
		return httpResult{reason: err.Error()}
	}
	req, err := http.NewRequest("POST", url, bytes.NewReader(payload))
	if err != nil {
		return httpResult{reason: err.Error()}
	}
	for key, value := range headers {
		req.Header.Set(key, value)
	}
	client := &http.Client{Timeout: timeoutSecs * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		return httpResult{reason: err.Error()}
	}
	defer resp.Body.Close()
	data, _ := io.ReadAll(resp.Body)
	return httpResult{status: resp.StatusCode, text: string(data), reached: true}
}

func eventState(update any) string {
	m, ok := update.(*obj)
	if !ok {
		return ""
	}
	if status, ok := m.value("status").(*obj); ok {
		if state, ok := truthyString(status.value("state")); ok {
			return state
		}
	}
	if state, ok := truthyString(m.value("state")); ok {
		return state
	}
	return ""
}

func controlReply(text string) (any, []any, string) {
	if sseFrame.MatchString(text) {
		return controlReplySSE(text)
	}
	payload, ok := decodeJSON(text)
	if !ok {
		return nil, nil, "the control reply is neither SSE nor JSON: " + truncateChars(text, 200)
	}
	if refusal := refusalError(payload); refusal != "" {
		return nil, nil, refusal
	}
	result := resultOf(payload)
	task := result
	if m, ok := result.(*obj); ok {
		if truthy(m.value("task")) {
			task = m.value("task")
		} else if truthy(m.value("message")) {
			task = m.value("message")
		}
	}
	return task, []any{task}, ""
}

func controlReplySSE(text string) (any, []any, string) {
	frames := []any{}
	for _, line := range splitLines(text) {
		if !strings.HasPrefix(line, "data:") {
			continue
		}
		raw := strings.TrimSpace(line[len("data:"):])
		if raw == "" || raw == "[DONE]" {
			continue
		}
		payload, ok := decodeJSON(raw)
		if !ok {
			return nil, nil, "an SSE frame is not JSON: " + truncateChars(raw, 200)
		}
		if refusal := refusalError(payload); refusal != "" {
			return nil, nil, refusal
		}
		frames = append(frames, resultOf(payload))
	}
	var task any = &obj{vals: map[string]any{}}
	for _, one := range frames {
		candidate := one
		if m, ok := one.(*obj); ok {
			if t, exists := m.get("task"); exists {
				candidate = t
			}
		}
		if m, ok := candidate.(*obj); ok && truthy(m.value("id")) {
			task = candidate
			break
		}
	}
	return task, frames, ""
}

func refusalError(payload any) string {
	if m, ok := payload.(*obj); ok && truthy(m.value("error")) {
		return "the controller refused the control call: " + pyJSON(m.value("error"))
	}
	return ""
}

func resultOf(payload any) any {
	if m, ok := payload.(*obj); ok {
		if result, exists := m.get("result"); exists {
			return result
		}
	}
	return payload
}

func controlResponse(task any, frames []any, sentOperation string) (any, string, bool) {
	state := replyState(task, frames)
	if state == stateFailed {
		return nil, "the controller reported the control call FAILED and returns no detail on this path. " +
			"⚠️ It does NOT mean the operation did not happen — the failure can land in the " +
			"controller's task store AFTER the executor ran — so treat the outcome as UNKNOWN and " +
			"reconcile against `list`.", true
	}
	response, found := pickDataPart(replyDataParts(task, frames))
	if !found {
		stateText := "with no status"
		if state != "" {
			stateText = pyJSON(state)
		}
		return nil, "the control call ended " + stateText + " but carried " +
			"no data part, so there is no ControlResponse to read. ⚠️ A text part here is not a near " +
			"miss: the controller answers with a data part.", false
	}
	if m, ok := response.(*obj); ok {
		if operation, _ := truthyString(m.value("operation")); operation != sentOperation {
			return nil, "the control call asked for " + pyJSON(sentOperation) + " but the reply names " +
				pyJSON(m.value("operation")) + " — the answer does not belong to this call.", false
		}
	}
	return response, "", false
}

func replyState(task any, frames []any) string {
	state := ""
	for _, one := range frames {
		if m, ok := one.(*obj); ok {
			if update := eventState(m.value("statusUpdate")); update != "" {
				state = update
			}
		}
	}
	if state != "" {
		return state
	}
	if taskMap, ok := task.(*obj); ok {
		if taskStatus, ok := taskMap.value("status").(*obj); ok {
			if s, ok := truthyString(taskStatus.value("state")); ok {
				return s
			}
		}
	}
	return ""
}

func replyDataParts(task any, frames []any) []any {
	parts := []any{}
	if taskMap, ok := task.(*obj); ok {
		if artifacts, ok := taskMap.value("artifacts").([]any); ok {
			parts = append(parts, artifacts...)
		}
	}
	for _, one := range frames {
		if m, ok := one.(*obj); ok {
			if artifact := frameArtifact(m); artifact != nil {
				parts = append(parts, artifact)
			}
		}
	}
	return artifactDataParts(parts)
}

func frameArtifact(m *obj) any {
	artifact := m.value("artifact")
	if update, ok := m.value("artifactUpdate").(*obj); ok {
		if updated := update.value("artifact"); truthy(updated) {
			artifact = updated
		}
	}
	if _, ok := artifact.(*obj); ok {
		return artifact
	}
	return nil
}

func artifactDataParts(parts []any) []any {
	dataParts := []any{}
	for _, artifact := range parts {
		am, ok := artifact.(*obj)
		if !ok {
			continue
		}
		artifactParts, _ := am.value("parts").([]any)
		for _, part := range artifactParts {
			if pm, ok := part.(*obj); ok {
				if data, exists := pm.get("data"); exists {
					dataParts = append(dataParts, data)
				}
			}
		}
	}
	return dataParts
}

func pickDataPart(dataParts []any) (any, bool) {
	for _, one := range dataParts {
		if one != nil {
			return one, true
		}
	}
	return nil, false
}

func redact(value any) any {
	switch v := value.(type) {
	case *obj:
		out := &obj{vals: map[string]any{}}
		for _, key := range v.keys {
			out.keys = append(out.keys, key)
			if secretKey.MatchString(key) {
				out.vals[key] = "<redacted>"
			} else {
				out.vals[key] = redact(v.vals[key])
			}
		}
		return out
	case map[string]any:
		out := map[string]any{}
		for key, item := range v {
			if secretKey.MatchString(key) {
				out[key] = "<redacted>"
			} else {
				out[key] = redact(item)
			}
		}
		return out
	case []any:
		out := make([]any, 0, len(v))
		for _, item := range v {
			out = append(out, redact(item))
		}
		return out
	default:
		return value
	}
}

func bindLine(bind any) string {
	m, ok := bind.(*obj)
	if !ok {
		return "bind: none"
	}
	if truthy(m.value("error")) {
		return "bind: error " + pyStr(m.value("error"))
	}
	if action, ok := truthyString(m.value("action")); ok && (action == "stamped" || action == "appended") {
		return "bind: " + action
	}
	return "bind: unreadable " + pyJSON(redact(m))
}

func printCreated(response any, out, errOut io.Writer) bool {
	responseMap, _ := response.(*obj)
	var created *obj
	var worker *obj
	if responseMap != nil {
		created, _ = responseMap.value("create").(*obj)
	}
	if created != nil {
		worker, _ = created.value("worker").(*obj)
	}
	workerID, _ := truthyString(worker.value("worker_id"))
	if workerID == "" {
		fmt.Fprintf(errOut, "the create reply carried no worker_id: %s\n", pyJSON(redact(response)))
		return false
	}
	fmt.Fprintf(out, "worker_id: %s\n", workerID)
	if sessionID, ok := truthyString(worker.value("session_id")); ok {
		fmt.Fprintf(out, "session_id: %s\n", sessionID)
	}
	fmt.Fprintln(out, bindLine(created.value("bind")))
	fmt.Fprintln(out, pyJSONIndent(redact(response)))
	return true
}

func printWorkers(response any, out, errOut io.Writer) bool {
	responseMap, _ := response.(*obj)
	var listing *obj
	if responseMap != nil {
		listing, _ = responseMap.value("list").(*obj)
	}
	var workers any
	if listing != nil {
		workers = listing.value("workers")
	}
	if workers == nil {
		workers = []any{}
	}
	workerList, ok := workers.([]any)
	if !ok {
		fmt.Fprintf(errOut, "`list.workers` must be an array or null, got %s\n", pyJSON(workers))
		return false
	}
	for _, worker := range workerList {
		workerMap, _ := worker.(*obj)
		var workerID any
		var sessionID any
		if workerMap != nil {
			workerID = workerMap.value("worker_id")
			sessionID = workerMap.value("session_id")
		}
		line := pyStr(workerID)
		if sid, ok := truthyString(sessionID); ok {
			line = line + "  session_id=" + sid
		}
		fmt.Fprintln(out, line)
	}
	return true
}

type options struct {
	endpoint  string
	command   string
	task      string
	vault     string
	firstStep string
	workerID  string
}

func parseArgs(argv []string, out, errOut io.Writer) (options, int, bool) {
	var opts options
	index := 0
	for index < len(argv) {
		token := argv[index]
		if token == "-h" || token == "--help" {
			printHelp(out)
			return opts, OK, false
		}
		if name, inline, inlineSet := strings.Cut(token, "="); name == "--endpoint" {
			value, consumed, ok := endpointValue(argv, index, inline, inlineSet)
			if !ok {
				return opts, usageError(errOut, "", "argument --endpoint: expected one argument"), false
			}
			opts.endpoint = value
			index += consumed
			continue
		}
		if strings.HasPrefix(token, "-") {
			return opts, usageError(errOut, "", "unrecognized arguments: "+strings.Join(argv[index:], " ")), false
		}
		opts.command = token
		index++
		break
	}
	if opts.command == "" {
		return opts, usageError(errOut, "", "the following arguments are required: command"), false
	}
	if opts.command != "create" && opts.command != "list" && opts.command != "stop" {
		return opts, usageError(errOut, "", "argument command: invalid choice: '"+opts.command+"' (choose from 'create', 'list', 'stop')"), false
	}
	return parseSubcommand(opts, argv[index:], out, errOut)
}

func endpointValue(argv []string, index int, inline string, inlineSet bool) (string, int, bool) {
	if inlineSet {
		return inline, 1, true
	}
	if index+1 < len(argv) && !strings.HasPrefix(argv[index+1], "-") {
		return argv[index+1], 2, true
	}
	return "", 0, false
}

func parseSubcommand(opts options, rest []string, out, errOut io.Writer) (options, int, bool) {
	taskSet, workerIDSet := false, false
	values := map[string]*string{"--endpoint": &opts.endpoint}
	sets := map[string]*bool{}
	switch opts.command {
	case "create":
		values["--task"], values["--vault"], values["--first-step"] = &opts.task, &opts.vault, &opts.firstStep
		sets["--task"] = &taskSet
	case "stop":
		values["--worker-id"] = &opts.workerID
		sets["--worker-id"] = &workerIDSet
	}
	for i := 0; i < len(rest); i++ {
		token := rest[i]
		if token == "-h" || token == "--help" {
			printHelp(out)
			return opts, OK, false
		}
		name, inline, inlineSet := strings.Cut(token, "=")
		target, ok := values[name]
		if !ok {
			return opts, usageError(errOut, "", "unrecognized arguments: "+strings.Join(rest[i:], " ")), false
		}
		if inlineSet {
			*target = inline
		} else if i+1 >= len(rest) || strings.HasPrefix(rest[i+1], "-") {
			return opts, usageError(errOut, opts.command, "argument "+name+": expected one argument"), false
		} else {
			i++
			*target = rest[i]
		}
		if set, ok := sets[name]; ok {
			*set = true
		}
	}
	if opts.command == "create" && !taskSet {
		return opts, usageError(errOut, opts.command, "the following arguments are required: --task"), false
	}
	if opts.command == "stop" && !workerIDSet {
		return opts, usageError(errOut, opts.command, "the following arguments are required: --worker-id"), false
	}
	return opts, OK, true
}

func Run(argv []string, out, errOut io.Writer) int {
	opts, exit, ok := parseArgs(argv, out, errOut)
	if !ok {
		return exit
	}
	request := controlRequest(opts.command, opts.task, opts.vault, opts.firstStep, opts.workerID)
	if request == nil {
		required := "--task"
		if opts.command == "stop" {
			required = "--worker-id"
		}
		return usageError(errOut, "", fmt.Sprintf("`%s` requires a non-empty %s", opts.command, required))
	}
	token, ok := resolveToken(errOut)
	if !ok {
		fmt.Fprintf(errOut,
			"a2a-local-control: no control token — set $%s, or make TeamVault key %s readable\n",
			TokenEnv, TokenKey)
		return NO_TOKEN
	}
	url, headers, body := sendRequestFor(endpointFor(opts.endpoint), token, request)
	result := post(url, headers, body)
	if !result.reached {
		fmt.Fprintf(errOut, "a2a-local-control: the controller could not be reached: %s\n", result.reason)
		return TRANSPORT
	}
	if result.status != 200 {
		fmt.Fprintf(errOut, "a2a-local-control: the controller answered HTTP %d: %s\n",
			result.status, truncateChars(result.text, 200))
		return TRANSPORT
	}
	taskValue, frames, parseErr := controlReply(result.text)
	if parseErr != "" {
		fmt.Fprintf(errOut, "a2a-local-control: %s\n", parseErr)
		return UNREADABLE
	}
	response, responseErr, controllerFailed := controlResponse(taskValue, frames, opts.command)
	if controllerFailed {
		fmt.Fprintf(errOut, "a2a-local-control: %s\n", responseErr)
		return CONTROLLER_FAILED
	}
	if responseErr != "" {
		fmt.Fprintf(errOut, "a2a-local-control: %s\n", responseErr)
		return UNREADABLE
	}
	printer := printWorkers
	if opts.command == "create" {
		printer = printCreated
	}
	if !printer(response, out, errOut) {
		return UNREADABLE
	}
	return OK
}

func usageLine(command string) string {
	switch command {
	case "create":
		return "usage: a2a-local-control create [-h] --task NAME [--vault NAME] [--first-step TEXT] [--endpoint ENDPOINT]"
	case "stop":
		return "usage: a2a-local-control stop [-h] --worker-id ID [--endpoint ENDPOINT]"
	default:
		return "usage: a2a-local-control [-h] [--endpoint ENDPOINT] {create,list,stop} ..."
	}
}

func usageError(errOut io.Writer, command, message string) int {
	fmt.Fprintln(errOut, usageLine(command))
	prefix := "a2a-local-control"
	if command != "" {
		prefix = "a2a-local-control " + command
	}
	fmt.Fprintf(errOut, "%s: error: %s\n", prefix, message)
	return 2
}

func printHelp(out io.Writer) {
	fmt.Fprintln(out, "usage: a2a-local-control [-h] [--endpoint ENDPOINT] {create,list,stop} ...")
	fmt.Fprintln(out, "Drive the a2a-worker-controller's CONTROL call against the LOCAL backend, from a slash command.")
}

func newUUID() string {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "00000000-0000-4000-8000-000000000000"
	}
	b[6] = (b[6] & 0x0f) | 0x40
	b[8] = (b[8] & 0x3f) | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:16])
}

func truthy(value any) bool {
	switch v := value.(type) {
	case nil:
		return false
	case bool:
		return v
	case string:
		return v != ""
	case json.Number:
		f, err := v.Float64()
		return err == nil && f != 0
	case *obj:
		return len(v.keys) > 0
	case []any:
		return len(v) > 0
	default:
		return true
	}
}

func truthyString(value any) (string, bool) {
	s, ok := value.(string)
	return s, ok && s != ""
}

func pyStr(value any) string {
	switch v := value.(type) {
	case nil:
		return "None"
	case string:
		return v
	case json.Number:
		return v.String()
	default:
		return pyJSON(v)
	}
}

func truncateChars(text string, limit int) string {
	runes := []rune(text)
	if len(runes) <= limit {
		return text
	}
	return string(runes[:limit])
}

func splitLines(text string) []string {
	text = strings.ReplaceAll(strings.ReplaceAll(text, "\r\n", "\n"), "\r", "\n")
	return strings.Split(strings.TrimSuffix(text, "\n"), "\n")
}

type obj struct {
	keys []string
	vals map[string]any
}

func (o *obj) get(key string) (any, bool) {
	if o == nil {
		return nil, false
	}
	value, ok := o.vals[key]
	return value, ok
}

func (o *obj) value(key string) any {
	if o == nil {
		return nil
	}
	return o.vals[key]
}

func decodeJSON(text string) (any, bool) {
	decoder := json.NewDecoder(strings.NewReader(text))
	decoder.UseNumber()
	value, err := decodeValue(decoder)
	if err != nil {
		return nil, false
	}
	if _, err := decoder.Token(); err != io.EOF {
		return nil, false
	}
	return value, true
}

func decodeValue(decoder *json.Decoder) (any, error) {
	token, err := decoder.Token()
	if err != nil {
		return nil, err
	}
	delim, ok := token.(json.Delim)
	if !ok {
		return token, nil
	}
	if delim == '{' {
		return decodeObject(decoder)
	}
	if delim == '[' {
		return decodeArray(decoder)
	}
	return nil, fmt.Errorf("unexpected delimiter %v", delim)
}

func decodeObject(decoder *json.Decoder) (any, error) {
	object := &obj{vals: map[string]any{}}
	for decoder.More() {
		keyToken, err := decoder.Token()
		if err != nil {
			return nil, err
		}
		key, _ := keyToken.(string)
		value, err := decodeValue(decoder)
		if err != nil {
			return nil, err
		}
		if _, exists := object.vals[key]; !exists {
			object.keys = append(object.keys, key)
		}
		object.vals[key] = value
	}
	if _, err := decoder.Token(); err != nil {
		return nil, err
	}
	return object, nil
}

func decodeArray(decoder *json.Decoder) (any, error) {
	list := []any{}
	for decoder.More() {
		value, err := decodeValue(decoder)
		if err != nil {
			return nil, err
		}
		list = append(list, value)
	}
	if _, err := decoder.Token(); err != nil {
		return nil, err
	}
	return list, nil
}

func pyString(s string) string {
	quoted := strconv.QuoteToASCII(s)
	quoted = strings.ReplaceAll(quoted, `\a`, `\u0007`)
	quoted = strings.ReplaceAll(quoted, `\v`, `\u000b`)
	quoted = regexp.MustCompile(`\\x([0-9a-f]{2})`).ReplaceAllString(quoted, `\u00$1`)
	return regexp.MustCompile(`\\U([0-9a-f]{8})`).ReplaceAllStringFunc(quoted, func(match string) string {
		value, err := strconv.ParseInt(match[2:], 16, 32)
		if err != nil {
			return match
		}
		value -= 0x10000
		return fmt.Sprintf(`\u%04x\u%04x`, 0xd800+(value>>10), 0xdc00+(value&0x3ff))
	})
}

func pyJSON(value any) string {
	return pyEncode(value, false, 0)
}

func pyJSONIndent(value any) string {
	return pyEncode(value, true, 0)
}

func pyEncode(value any, indent bool, level int) string {
	switch v := value.(type) {
	case nil:
		return "null"
	case bool:
		if v {
			return "true"
		}
		return "false"
	case string:
		return pyString(v)
	case json.Number:
		return v.String()
	case float64:
		return strconv.FormatFloat(v, 'g', -1, 64)
	case int:
		return strconv.Itoa(v)
	case int64:
		return strconv.FormatInt(v, 10)
	case *obj:
		keys := append([]string{}, v.keys...)
		if indent {
			sort.Strings(keys)
		}
		return encodeObject(keys, func(key string) any { return v.vals[key] }, indent, level)
	case map[string]any:
		keys := make([]string, 0, len(v))
		for key := range v {
			keys = append(keys, key)
		}
		sort.Strings(keys)
		return encodeObject(keys, func(key string) any { return v[key] }, indent, level)
	case []any:
		return encodeArray(v, indent, level)
	default:
		return pyString(fmt.Sprint(v))
	}
}

func encodeObject(keys []string, lookup func(string) any, indent bool, level int) string {
	if len(keys) == 0 {
		return "{}"
	}
	var b strings.Builder
	if indent {
		b.WriteString("{\n")
		for i, key := range keys {
			b.WriteString(strings.Repeat("  ", level+1))
			b.WriteString(pyString(key))
			b.WriteString(": ")
			b.WriteString(pyEncode(lookup(key), true, level+1))
			if i < len(keys)-1 {
				b.WriteByte(',')
			}
			b.WriteByte('\n')
		}
		b.WriteString(strings.Repeat("  ", level))
		b.WriteByte('}')
		return b.String()
	}
	b.WriteByte('{')
	for i, key := range keys {
		if i > 0 {
			b.WriteString(", ")
		}
		b.WriteString(pyString(key))
		b.WriteString(": ")
		b.WriteString(pyEncode(lookup(key), false, level+1))
	}
	b.WriteByte('}')
	return b.String()
}

func encodeArray(items []any, indent bool, level int) string {
	if len(items) == 0 {
		return "[]"
	}
	var b strings.Builder
	if indent {
		b.WriteString("[\n")
		for i, item := range items {
			b.WriteString(strings.Repeat("  ", level+1))
			b.WriteString(pyEncode(item, true, level+1))
			if i < len(items)-1 {
				b.WriteByte(',')
			}
			b.WriteByte('\n')
		}
		b.WriteString(strings.Repeat("  ", level))
		b.WriteByte(']')
		return b.String()
	}
	b.WriteByte('[')
	for i, item := range items {
		if i > 0 {
			b.WriteString(", ")
		}
		b.WriteString(pyEncode(item, false, level+1))
	}
	b.WriteByte(']')
	return b.String()
}
