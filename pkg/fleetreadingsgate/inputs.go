// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package fleetreadingsgate

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode/utf8"
)

const (
	nextFocusTimeout    = 120 * time.Second
	flagProvTimeout     = 60 * time.Second
	livenessTimeout     = 60 * time.Second
	pluginCensusTimeout = 30 * time.Second
	serviceGuardTimeout = 180 * time.Second
	managerStateTimeout = 30 * time.Second
	collectWorkers      = 16
)

// wrapperBinary mirrors `_claude_wrapper`: the wrapper binary, as `flagged-rows.py`
// resolves it. CI has no installed wrapper: the suite runs against a binary built from
// this tree and points every script at it through `CLAUDE_WRAPPER_BIN`.
func wrapperBinary() string {
	if value := os.Getenv("CLAUDE_WRAPPER_BIN"); value != "" {
		return value
	}
	return "/opt/homebrew/bin/claude-wrapper"
}

// commandResult is one finished `subprocess.run` call.
type commandResult struct {
	stdout string
	stderr string
	exit   int
	err    error
}

// runCapture runs one child command, capturing stdout/stderr and its exit code.
func runCapture(
	ctx context.Context,
	timeout time.Duration,
	stdin string,
	binary string,
	args ...string,
) commandResult {
	runCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	cmd := exec.CommandContext(runCtx, binary, args...) //nolint:gosec // fixed wrapper binary
	if stdin != "" {
		cmd.Stdin = strings.NewReader(stdin)
	}
	var outBuf, errBuf bytes.Buffer
	cmd.Stdout = &outBuf
	cmd.Stderr = &errBuf
	err := cmd.Run()
	result := commandResult{
		stdout: outBuf.String(),
		stderr: errBuf.String(),
		exit:   0,
	}
	if err != nil {
		var exitErr *exec.ExitError
		if asExitError(err, &exitErr) {
			result.exit = exitErr.ExitCode()
		} else {
			result.err = err
			result.exit = -1
		}
	}
	return result
}

func asExitError(err error, target **exec.ExitError) bool {
	if exitErr, ok := err.(*exec.ExitError); ok { //nolint:errorlint // direct type check matches exec.Command
		*target = exitErr
		return true
	}
	return false
}

// pythonStripLines mirrors `text.strip().splitlines()`: strip outer whitespace, then
// split into lines (empty slice for an empty string).
func pythonStripLines(text string) []string {
	trimmed := strings.TrimSpace(text)
	if trimmed == "" {
		return nil
	}
	return pythonSplitLines(trimmed)
}

// nextFocusJSON mirrors `_next_focus_json`: run `claude-wrapper next-focus --gate-*`
// and decode its JSON. A failed call raises: the gate fails open, never suppresses.
func nextFocusJSON(ctx context.Context, args ...string) (map[string]any, error) {
	result := runCapture(ctx, nextFocusTimeout, "", wrapperBinary(), append([]string{"next-focus"}, args...)...)
	label := strings.Join(args, " ")
	if result.err != nil {
		return nil, runtimeError("next-focus %s: %s", label, result.err.Error())
	}
	if result.exit != 0 {
		source := result.stderr
		if source == "" {
			source = result.stdout
		}
		detail := pythonStripLines(source)
		last := fmt.Sprintf("exit %d", result.exit)
		if len(detail) > 0 {
			last = detail[len(detail)-1]
		}
		return nil, runtimeError("next-focus %s: %s", label, last)
	}
	var payload map[string]any
	decoder := json.NewDecoder(strings.NewReader(result.stdout))
	decoder.UseNumber()
	if err := decoder.Decode(&payload); err != nil {
		return nil, runtimeError("next-focus %s: unreadable JSON: %s", label, err.Error())
	}
	return payload, nil
}

type provEntry struct {
	approved        bool
	approvalInstant string
}

// flagProvenanceBatch mirrors `_flag_provenance_batch`: one process for every row.
func flagProvenanceBatch(ctx context.Context, blocks []string) ([]provEntry, error) {
	if len(blocks) == 0 {
		return []provEntry{}, nil
	}
	var payload strings.Builder
	for _, block := range blocks {
		encoded, err := encodeCompactJSON(map[string]any{"block": block, "kind": "task"})
		if err != nil {
			return nil, err
		}
		payload.WriteString(encoded)
		payload.WriteString("\n")
	}
	result := runCapture(
		ctx, flagProvTimeout, payload.String(), wrapperBinary(),
		"flag-provenance", "--batch",
	)
	if result.err != nil {
		return nil, runtimeError("flag-provenance --batch exited %d: %s", -1, result.err.Error())
	}
	if result.exit != 0 {
		return nil, runtimeError(
			"flag-provenance --batch exited %d: %s", result.exit, firstRunes(strings.TrimSpace(result.stderr), 200),
		)
	}
	out := make([]provEntry, 0)
	for _, line := range pythonSplitLines(result.stdout) {
		if strings.TrimSpace(line) == "" {
			continue
		}
		var raw map[string]any
		if err := json.Unmarshal([]byte(line), &raw); err != nil {
			return nil, &pyError{Class: "JSONDecodeError", Msg: err.Error()}
		}
		entry := provEntry{}
		if truthy(raw["approved"]) {
			entry.approved = true
		}
		if instant, ok := raw["approval_instant"].(string); ok {
			entry.approvalInstant = instant
		}
		out = append(out, entry)
	}
	if len(out) != len(blocks) {
		return nil, runtimeError(
			"flag-provenance returned %d results for %d blocks", len(out), len(blocks),
		)
	}
	return out, nil
}

func firstRunes(text string, count int) string {
	runes := []rune(text)
	if len(runes) <= count {
		return text
	}
	return string(runes[:count])
}

// fmTermsItem is one `frontmatter_terms` answer: the session-id set and the three
// scalars the gate hashes.
type fmTermsItem struct {
	IDs     []string `json:"ids"`
	Status  string   `json:"status"`
	Session string   `json:"claude_session_id"`
	Created string   `json:"created_date"`
}

// predispatchClient is the long-lived `claude-wrapper manager-predispatch --api` child,
// kept at IPC cost rather than one process start per page.
type predispatchClient struct {
	cmd     *exec.Cmd
	stdin   io.WriteCloser
	stdout  *bufio.Reader
	stderr  io.ReadCloser
	done    chan struct{}
	binary  string
	started bool
}

func newPredispatchClient() *predispatchClient {
	return &predispatchClient{}
}

func (c *predispatchClient) alive() bool {
	if !c.started || c.cmd == nil || c.cmd.Process == nil {
		return false
	}
	select {
	case <-c.done:
		return false
	default:
		return true
	}
}

func (c *predispatchClient) close() {
	if c.stdin != nil {
		_ = c.stdin.Close()
	}
	if c.cmd != nil && c.cmd.Process != nil {
		select {
		case <-c.done:
		case <-time.After(time.Second):
			_ = c.cmd.Process.Kill()
			<-c.done
		}
	}
	if c.stderr != nil {
		_ = c.stderr.Close()
	}
	c.cmd = nil
	c.stdin = nil
	c.stdout = nil
	c.stderr = nil
	c.done = nil
	c.started = false
	c.binary = ""
}

func (c *predispatchClient) ensureChild() (*exec.Cmd, error) {
	binary := wrapperBinary()
	if c.alive() && c.binary == binary {
		return c.cmd, nil
	}
	c.close()
	cmd := exec.Command(binary, "manager-predispatch", "--api") //nolint:gosec // fixed wrapper binary
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, runtimeError("manager-predispatch api: %s", err.Error())
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, runtimeError("manager-predispatch api: %s", err.Error())
	}
	stderr, err := cmd.StderrPipe()
	if err != nil {
		return nil, runtimeError("manager-predispatch api: %s", err.Error())
	}
	if err := cmd.Start(); err != nil {
		return nil, runtimeError("manager-predispatch api: %s", err.Error())
	}
	c.cmd = cmd
	c.stdin = stdin
	c.stdout = bufio.NewReader(stdout)
	c.stderr = stderr
	c.binary = binary
	c.started = true
	c.done = make(chan struct{})
	go func(done chan struct{}, process *exec.Cmd) {
		_ = process.Wait()
		close(done)
	}(c.done, cmd)
	return cmd, nil
}

func (c *predispatchClient) call(op string, fields map[string]any) (map[string]any, error) {
	if _, err := c.ensureChild(); err != nil {
		return nil, err
	}
	request := map[string]any{"op": op}
	maps.Copy(request, fields)
	encoded, err := encodeCompactJSON(request)
	if err != nil {
		c.close()
		return nil, runtimeError("manager-predispatch api: %s", err.Error())
	}
	if _, err := c.stdin.Write([]byte(encoded + "\n")); err != nil {
		c.close()
		return nil, runtimeError("manager-predispatch api: %s", err.Error())
	}
	line, readErr := c.stdout.ReadString('\n')
	if readErr != nil && line == "" {
		return nil, c.noResponse()
	}
	var response map[string]any
	if err := json.Unmarshal([]byte(line), &response); err != nil {
		return nil, &pyError{Class: "JSONDecodeError", Msg: err.Error()}
	}
	return response, nil
}

// noResponse is `_call`'s empty-line branch: read whatever the child wrote on stderr
// and report it with the failure.
func (c *predispatchClient) noResponse() error {
	detail := ""
	if c.stderr != nil {
		if raw, err := io.ReadAll(c.stderr); err == nil {
			detail = strings.TrimSpace(string(raw))
		}
	}
	c.close()
	if detail != "" {
		return runtimeError("manager-predispatch api: no response: %s", detail)
	}
	return runtimeError("manager-predispatch api: no response")
}

func (c *predispatchClient) fmTerms(fms []string) ([]fmTermsItem, error) {
	response, err := c.call("frontmatter_terms", map[string]any{"fms": fms})
	if err != nil {
		return nil, err
	}
	rawItems, _ := response["items"].([]any)
	items := make([]fmTermsItem, 0, len(rawItems))
	for _, raw := range rawItems {
		encoded, err := json.Marshal(raw)
		if err != nil {
			return nil, err
		}
		var item fmTermsItem
		if err := json.Unmarshal(encoded, &item); err != nil {
			return nil, err
		}
		items = append(items, item)
	}
	return items, nil
}

// liveRecords mirrors `_live_records`: the live sessions from
// `claude-wrapper liveness-oracle --list --json` — heartbeat-inclusive.
func liveRecords(ctx context.Context) ([]map[string]any, error) {
	result := runCapture(
		ctx, livenessTimeout, "", wrapperBinary(),
		"liveness-oracle", "--list", "--json",
	)
	if result.err != nil {
		return nil, runtimeError("could not run liveness-oracle: %s", result.err.Error())
	}
	if result.exit != 0 {
		return nil, runtimeError("liveness-oracle exited %d: %s", result.exit, strings.TrimSpace(result.stderr))
	}
	var records []map[string]any
	if err := json.Unmarshal([]byte(result.stdout), &records); err != nil {
		return nil, runtimeError("liveness-oracle emitted unparseable JSON: %s", err.Error())
	}
	return records, nil
}

// pluginTerms mirrors `_plugin_terms`: the installed plugin version and each live
// session's loaded version.
func pluginTerms(ctx context.Context, records []map[string]any) ([]string, error) {
	handle, err := os.CreateTemp("", "*.json")
	if err != nil {
		return nil, pyOSError(err, "")
	}
	sessionsPath := handle.Name()
	encoder := json.NewEncoder(handle)
	encoder.SetEscapeHTML(false)
	if err := encoder.Encode(records); err != nil {
		_ = handle.Close()
		_ = os.Remove(sessionsPath)
		return nil, err
	}
	_ = handle.Close()
	defer func() { _ = os.Remove(sessionsPath) }()
	result := runCapture(
		ctx, pluginCensusTimeout, "", wrapperBinary(),
		"plugin-version-census", "--json", "--no-panes",
		"--marketplace", marketplaceName, "--plugin", pluginName,
		"--cache-dir", defaultCache(), "--installed-json", defaultInstalled(),
		"--sessions-json", sessionsPath,
	)
	if result.err != nil {
		return nil, runtimeError("plugin-version-census failed: %s", result.err.Error())
	}
	if result.exit != 0 {
		return nil, runtimeError("plugin-version-census failed: %s", strings.TrimSpace(result.stderr))
	}
	var payload map[string]any
	if err := json.Unmarshal([]byte(result.stdout), &payload); err != nil {
		return nil, runtimeError("plugin-version-census emitted unparseable JSON: %s", err.Error())
	}
	installed := ""
	if value, ok := payload["installed"].(string); ok {
		installed = value
	}
	label := installed
	if label == "" {
		label = "unknown"
	}
	terms := []string{"plugin-installed|" + label}
	rows, _ := payload["rows"].([]any)
	for _, rawRow := range rows {
		row, _ := rawRow.(map[string]any)
		loaded := "-"
		if value, ok := row["loaded"].(string); ok && value != "" {
			loaded = value
		}
		name := ""
		if value, ok := row["name"].(string); ok {
			name = value
		}
		terms = append(terms, fmt.Sprintf(
			"plugin|%s|%s|%s|%s",
			pythonStr(row["session_id"]), loaded, pythonStr(row["state"]), name,
		))
	}
	return terms, nil
}

// managerStateTerms mirrors `_manager_state_terms`: the derived manager-liveness loop
// state `keeper-census` renders, per page, one `manager-liveness --state` call each
// fanned out across workers. Only the state token is hashed.
func managerStateTerms(ctx context.Context, vault string) ([]string, error) {
	type subject struct {
		branch string
		name   string
	}
	subjects := make([]subject, 0)
	for _, group := range []struct {
		dirs   []string
		branch string
	}{
		{goalDirs(), "goal"},
		{topicDirs(), "topic"},
	} {
		directory := firstExistingDir(vault, group.dirs)
		if directory == "" {
			continue
		}
		entries, err := os.ReadDir(directory)
		if err != nil {
			return nil, pyOSError(err, directory)
		}
		names := make([]string, 0, len(entries))
		for _, entry := range entries {
			if strings.HasSuffix(entry.Name(), ".md") {
				names = append(names, entry.Name())
			}
		}
		sortStrings(names)
		for _, name := range names {
			subjects = append(subjects, subject{branch: group.branch, name: strings.TrimSuffix(name, ".md")})
		}
	}
	terms := make([]string, len(subjects))
	semaphore := make(chan struct{}, collectWorkers)
	var wait sync.WaitGroup
	var firstErr error
	var errOnce sync.Once
	for index, item := range subjects {
		wait.Add(1)
		go func(index int, item subject) {
			defer wait.Done()
			semaphore <- struct{}{}
			defer func() { <-semaphore }()
			result := runCapture(
				ctx, managerStateTimeout, "", wrapperBinary(),
				"manager-liveness", "--state",
				"--subject", item.name, "--branch", item.branch, "--vault", vault,
			)
			if result.err != nil {
				errOnce.Do(func() { firstErr = runtimeError("manager-liveness --state: %s", result.err.Error()) })
			}
			token := "UNREADABLE"
			first, _, _ := strings.Cut(result.stdout, "\t")
			if trimmed := strings.TrimSpace(first); trimmed != "" {
				token = trimmed
			}
			terms[index] = fmt.Sprintf("mgr-state|%s|%s|%s", item.branch, item.name, token)
		}(index, item)
	}
	wait.Wait()
	if firstErr != nil {
		return nil, firstErr
	}
	return terms, nil
}

func firstExistingDir(vault string, dirs []string) string {
	for _, dir := range dirs {
		candidate := filepath.Join(vault, dir)
		if info, err := os.Stat(candidate); err == nil && info.IsDir() {
			return candidate
		}
	}
	return ""
}

func sortStrings(values []string) {
	sort.Strings(values)
}

// serviceTerms mirrors `_service_terms`: per-service `OK`/`BREACH`/`UNKNOWN` — the
// action the reading takes is the breach.
func serviceTerms(ctx context.Context) ([]string, error) {
	configPath := serviceConfigPath()
	if _, err := os.Stat(configPath); err != nil {
		return []string{"service|no-config"}, nil
	}
	result := runCapture(
		ctx, serviceGuardTimeout, "", wrapperBinary(),
		"service-guard", "--json", "--config", configPath,
	)
	if result.err != nil {
		return nil, runtimeError("service-guard --json: %s", result.err.Error())
	}
	rawStdout := result.stdout
	if rawStdout == "" {
		rawStdout = "{}"
	}
	var payload map[string]any
	if err := json.Unmarshal([]byte(rawStdout), &payload); err != nil {
		return nil, runtimeError("service-guard --json unparseable: %s", err.Error())
	}
	if truthy(payload["error"]) {
		return nil, runtimeError("service-guard config refused: %s", pythonStr(payload["error"]))
	}
	readings, ok := payload["readings"].([]any)
	if !ok {
		return nil, runtimeError(
			"service-guard --json produced no readings (exit %d): %s",
			result.exit, firstRunes(strings.TrimSpace(result.stderr), 200),
		)
	}
	owners := serviceOwners(configPath)
	terms := make([]string, 0, len(readings)+1)
	for _, rawReading := range readings {
		reading, _ := rawReading.(map[string]any)
		label := "?"
		if value, ok := reading["label"]; ok {
			label = pythonStr(value)
		}
		owner := owners[label]
		terms = append(terms, fmt.Sprintf(
			"service|%s|%s|%s|%s", label, pythonStr(reading["state"]), owner[0], owner[1],
		))
	}
	outcomes := make([]string, 0)
	if rawOutcomes, ok := payload["outcomes"].([]any); ok {
		for _, raw := range rawOutcomes {
			outcomes = append(outcomes, pythonStr(raw))
		}
	}
	sortStrings(outcomes)
	terms = append(terms, "service-outcomes|"+sha256Hex(strings.Join(outcomes, "\n")))
	return terms, nil
}

func serviceOwners(configPath string) map[string][2]string {
	owners := map[string][2]string{}
	raw, err := os.ReadFile(configPath)
	if err != nil {
		return owners
	}
	var parsed any
	if err := json.Unmarshal(raw, &parsed); err != nil {
		return owners
	}
	services, ok := parsed.([]any)
	if !ok {
		return owners
	}
	for _, rawService := range services {
		service, ok := rawService.(map[string]any)
		if !ok {
			continue
		}
		label := "?"
		if truthy(service["label"]) {
			label = pythonStr(service["label"])
		} else if truthy(service["name"]) {
			label = pythonStr(service["name"])
		}
		vault := ""
		if truthy(service["vault"]) {
			vault = pythonStr(service["vault"])
		}
		task := ""
		if truthy(service["task"]) {
			task = pythonStr(service["task"])
		}
		owners[label] = [2]string{vault, task}
	}
	return owners
}

func runtimeError(format string, args ...any) *pyError {
	return &pyError{Class: "RuntimeError", Msg: fmt.Sprintf(format, args...)}
}

// readText reads a file whole, mirroring Python's `open(path, encoding="utf-8",
// errors="replace")`: invalid UTF-8 is replaced (one U+FFFD per maximal ill-formed
// subpart), and text mode's universal newlines turn \r\n and \r into \n.
func readText(path string) (string, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return "", pyOSError(err, path)
	}
	decoded := decodeUTF8Replace(raw)
	decoded = strings.ReplaceAll(decoded, "\r\n", "\n")
	decoded = strings.ReplaceAll(decoded, "\r", "\n")
	return decoded, nil
}

// decodeUTF8Replace mirrors Python's UTF-8 decoder with errors="replace": each maximal
// ill-formed subpart becomes one U+FFFD (so a truncated lead sequence is one replacement,
// while independent stray bytes are one each).
func decodeUTF8Replace(raw []byte) string {
	if utf8.Valid(raw) {
		return string(raw)
	}
	var out strings.Builder
	for i := 0; i < len(raw); {
		r, size := utf8.DecodeRune(raw[i:])
		if r != utf8.RuneError || size > 1 {
			out.WriteRune(r)
			i += size
			continue
		}
		out.WriteRune(utf8.RuneError)
		i += invalidSubpartLen(raw[i:])
	}
	return out.String()
}

func invalidSubpartLen(b []byte) int {
	c := b[0]
	switch {
	case c >= 0xC2 && c <= 0xDF:
		return 1
	case c >= 0xE0 && c <= 0xEF:
		if len(b) < 2 || !utf8Continuation(b[1]) || !validSecondByte3(c, b[1]) {
			return 1
		}
		if len(b) < 3 || !utf8Continuation(b[2]) {
			return 2
		}
		return 3
	case c >= 0xF0 && c <= 0xF4:
		if len(b) < 2 || !utf8Continuation(b[1]) || !validSecondByte4(c, b[1]) {
			return 1
		}
		if len(b) < 3 || !utf8Continuation(b[2]) {
			return 2
		}
		if len(b) < 4 || !utf8Continuation(b[3]) {
			return 3
		}
		return 4
	default:
		return 1
	}
}

func utf8Continuation(b byte) bool { return b >= 0x80 && b <= 0xBF }

func validSecondByte3(lead, second byte) bool {
	switch lead {
	case 0xE0:
		return second >= 0xA0
	case 0xED:
		return second <= 0x9F
	default:
		return true
	}
}

func validSecondByte4(lead, second byte) bool {
	switch lead {
	case 0xF0:
		return second >= 0x90
	case 0xF4:
		return second <= 0x8F
	default:
		return true
	}
}

// fileSHAOrAbsent mirrors `_file_sha_or_absent`: `absent` when the path does not exist
// (os.path.exists swallows stat errors), else the sha256 of its text.
func fileSHAOrAbsent(path string) (string, error) {
	if _, err := os.Stat(path); err != nil {
		return "absent", nil
	}
	text, err := readText(path)
	if err != nil {
		return "", err
	}
	return sha256Hex(text), nil
}

// pythonSeconds renders a duration as Python's `timedelta.total_seconds()` float.
func pythonSeconds(d time.Duration) float64 {
	return float64(d) / float64(time.Second)
}

// truthy mirrors Python truthiness for decoded JSON values.
func truthy(value any) bool {
	switch typed := value.(type) {
	case nil:
		return false
	case bool:
		return typed
	case string:
		return typed != ""
	case float64:
		return typed != 0
	case json.Number:
		parsed, err := typed.Float64()
		return err == nil && parsed != 0
	case int:
		return typed != 0
	case []any:
		return len(typed) > 0
	case map[string]any:
		return len(typed) > 0
	default:
		return true
	}
}

func defaultCache() string {
	return expandUser("~/.claude/plugins/cache")
}

func defaultInstalled() string {
	return expandUser("~/.claude/plugins/installed_plugins.json")
}

func serviceConfigPath() string {
	return expandUser("~/.claude/state/service-guard.json")
}

func managerStateDir() string {
	if value := os.Getenv("MANAGER_LIVENESS_STATE_DIR"); value != "" {
		return expandUser(value)
	}
	return filepath.Join(xdgStateHome(), "claude-supervisor", "sweep-gate")
}

func legacyManagerStateDir() string {
	if os.Getenv("MANAGER_LIVENESS_STATE_DIR") != "" {
		return ""
	}
	return expandUser("~/.claude/state/sweep-gate")
}

func dismissedDir() string {
	return expandUser("~/.claude/state/next-focus-dismissed")
}

func keeperCensusDir() string {
	if value := os.Getenv("KEEPER_CENSUS_DIR"); value != "" {
		return expandUser(value)
	}
	return filepath.Join(xdgStateHome(), "claude-supervisor", "keeper-census")
}

func keeperEpisodesPath() string {
	return filepath.Join(keeperCensusDir(), "episodes.json")
}

func legacyKeeperEpisodesPath() string {
	if os.Getenv("KEEPER_CENSUS_DIR") != "" {
		return ""
	}
	return expandUser("~/.claude/state/keeper-census/episodes.json")
}

func sessionsDir() string {
	if value := os.Getenv("SUPERVISOR_SESSIONS_DIR"); value != "" {
		return expandUser(value)
	}
	return expandUser("~/.claude/sessions")
}

func goalDirs() []string  { return []string{"24 Goals", "23 Goals"} }
func topicDirs() []string { return []string{"23 Topics", "22 Topics"} }
func objectiveDirs() []string {
	return []string{"22 Objectives"}
}
