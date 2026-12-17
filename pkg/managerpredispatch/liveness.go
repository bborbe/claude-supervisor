// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package managerpredispatch

import (
	"context"
	"encoding/json"
	stderrors "errors"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/bborbe/claude-supervisor/pkg/declaredwait"
	"github.com/bborbe/claude-supervisor/pkg/sessionidentity"
	"github.com/bborbe/claude-supervisor/pkg/statehome"
	"golang.org/x/text/cases"
	"golang.org/x/text/unicode/norm"
)

const (
	heartbeatTTLSeconds = 60
	truncationMinPrefix = 20
)

var (
	entityRe = regexp.MustCompile(`(?i)&(?:nbsp|#160|#xa0);`)
)

type registryRecord struct {
	PID    int
	Status string
	Name   string
	Alive  *bool
}

// gateEnv carries the per-run caches and resolved paths the Python module kept
// as module-level globals.
type gateEnv struct {
	ctx  context.Context
	now  time.Time
	home string

	feedDir            string
	heartbeatDir       string
	registryDir        string
	openItemsDir       string
	legacyOpenItemsDir string
	holdsPath          string
	legacyHoldsPath    string
	roleMapPath        string
	stateDir           string
	loopBaseDir        string

	panesLoaded bool
	panesList   []map[string]any
	panesOK     bool

	declaredLoaded bool
	declaredIDs    []string
}

func newGateEnv(ctx context.Context) *gateEnv {
	home, _ := os.UserHomeDir()
	env := &gateEnv{
		ctx:                ctx,
		now:                time.Now(),
		home:               home,
		registryDir:        expandUser("~/.claude/sessions"),
		feedDir:            envOrEmpty("ATTENTION_STATE_DIR", expandUser("~/.claude/state/attention")),
		heartbeatDir:       heartbeatDir(),
		openItemsDir:       defaultOpenItemsDir(),
		legacyOpenItemsDir: legacyOpenItemsDir(),
		holdsPath:          defaultHoldsPath(),
		legacyHoldsPath:    legacyHoldsPath(),
		roleMapPath:        envOrEmpty("SUPERVISOR_ROLE_MAP", expandUser("~/.cache/wezterm-role-map.json")),
		stateDir:           stateDir(),
		loopBaseDir:        expandUser(envOr("SWEEP_GATE_BASE", "~/Library/Application Support/attention-controller/sweep-gate-loop")),
	}
	return env
}

func defaultOpenItemsDir() string {
	if value := os.Getenv("SUPERVISOR_OPEN_ITEMS_DIR"); value != "" {
		return expandUser(value)
	}
	if dir := statehome.ServiceStateDir("open-items"); dir != "" {
		return dir
	}
	return expandUser("~/.claude/state/open-items")
}

func legacyOpenItemsDir() string {
	if os.Getenv("SUPERVISOR_OPEN_ITEMS_DIR") != "" {
		return ""
	}
	return expandUser("~/.claude/state/open-items")
}

func defaultHoldsPath() string {
	if value := os.Getenv("SUPERVISOR_SESSION_HOLDS"); value != "" {
		return expandUser(value)
	}
	if dir := statehome.ServiceStateDir("session-holds.json"); dir != "" {
		return dir
	}
	return expandUser("~/.claude/state/session-holds.json")
}

func legacyHoldsPath() string {
	if os.Getenv("SUPERVISOR_SESSION_HOLDS") != "" {
		return ""
	}
	return expandUser("~/.claude/state/session-holds.json")
}

// readFirstExisting reads primary, falling back to legacy only when primary is
// missing and legacy is set.
func readFirstExisting(primary, legacy string) ([]byte, error) {
	raw, err := os.ReadFile(primary)
	if err == nil || !os.IsNotExist(err) || legacy == "" || legacy == primary {
		return raw, err
	}
	return os.ReadFile(legacy)
}

func envOr(name, fallback string) string {
	if value, ok := os.LookupEnv(name); ok {
		return value
	}
	return fallback
}

// envOrEmpty falls back on an unset OR empty variable (Python's `or` form).
func envOrEmpty(name, fallback string) string {
	if value := os.Getenv(name); value != "" {
		return value
	}
	return fallback
}

func heartbeatDir() string {
	if value, ok := os.LookupEnv("SUPERVISOR_HEARTBEAT_DIR"); ok && value != "" {
		return value
	}
	base := envOr("XDG_STATE_HOME", "")
	if base == "" {
		base = filepath.Join(expandUser("~"), ".local", "state")
	}
	return filepath.Join(base, "claude-supervisor", "live")
}

func (e *gateEnv) statePath(subject string) string {
	return filepath.Join(e.stateDir, slug(subject)+".json")
}

func (e *gateEnv) trackedPath(subject string) string {
	return filepath.Join(e.stateDir, slug(subject)+".tracked.txt")
}

func (e *gateEnv) bucketsPath(subject string) string {
	return filepath.Join(e.stateDir, slug(subject)+".buckets.json")
}

func (e *gateEnv) verdictsPath(subject string) string {
	return filepath.Join(e.stateDir, slug(subject)+".verdicts.json")
}

func (e *gateEnv) payloadPath(subject string) string {
	return filepath.Join(e.stateDir, slug(subject)+".table")
}

func (e *gateEnv) loopSnapshotPath(vault, subject string) string {
	vaultName := strings.ToLower(filepath.Base(filepath.Clean(vault)))
	return filepath.Join(e.loopBaseDir, vaultName, slug(subject)+".snapshot.json")
}

// readRegistry mirrors Python `read_registry()` — the session registry through
// the shared sessionidentity reader, flattened to {} when unreadable.
func (e *gateEnv) readRegistry() map[string]registryRecord {
	entries, ok := sessionidentity.NewRegistry(e.registryDir).Read()
	if !ok || entries == nil {
		return map[string]registryRecord{}
	}
	out := make(map[string]registryRecord, len(entries))
	for sid, entry := range entries {
		alive := entry.Alive
		if alive == nil && entry.PID == 0 {
			dead := false
			alive = &dead
		}
		out[sid] = registryRecord{
			PID:    entry.PID,
			Status: entry.Status,
			Name:   entry.Name,
			Alive:  alive,
		}
	}
	return out
}

// readFeed mirrors Python `read_feed()`.
func (e *gateEnv) readFeed() map[string]*jsonObject {
	out := map[string]*jsonObject{}
	paths, err := filepath.Glob(filepath.Join(e.feedDir, "*.needs.json"))
	if err != nil {
		return out
	}
	sort.Strings(paths)
	for _, path := range paths {
		data, err := os.ReadFile(path)
		if err != nil {
			continue
		}
		parsed, err := parseJSONValue(e.ctx, data)
		if err != nil {
			continue
		}
		object, ok := parsed.(*jsonObject)
		if !ok {
			continue
		}
		sid := jsonStringField(object, "session_id")
		if sid != "" {
			out[sid] = object
		}
	}
	return out
}

func jsonStringField(object *jsonObject, key string) string {
	if object == nil {
		return ""
	}
	value, ok := object.get(key)
	if !ok || value == nil {
		return ""
	}
	text, ok := value.(string)
	if !ok {
		return ""
	}
	return text
}

// isOpenGate mirrors Python `is_open_gate(rec)`.
func isOpenGate(rec *jsonObject) bool {
	if rec == nil {
		return false
	}
	if jsonStringField(rec, "state") == "answered" {
		return false
	}
	kind := jsonStringField(rec, "kind")
	if kind != "permission" && kind != "question" {
		return false
	}
	detail := entityRe.ReplaceAllString(jsonStringField(rec, "detail"), " ")
	detail = strings.Join(strings.Fields(detail), " ")
	return !strings.HasPrefix(detail, "later (on ")
}

// heartbeatLive mirrors Python `heartbeat_live` — nil is "could not read".
func (e *gateEnv) heartbeatLive(sid string) *bool {
	info, err := os.Stat(filepath.Join(e.heartbeatDir, sid+".json"))
	if err != nil {
		if os.IsNotExist(err) {
			dead := false
			return &dead
		}
		return nil
	}
	age := time.Since(info.ModTime()).Seconds()
	live := age < heartbeatTTLSeconds
	return &live
}

// declaredWaitIDs mirrors Python `declared_wait_ids()`, memoised per run.
func (e *gateEnv) declaredWaitIDs() []string {
	if e.declaredLoaded {
		return e.declaredIDs
	}
	e.declaredLoaded = true
	e.declaredIDs = declaredwait.DeclaredWaitIDs(declaredwait.Config{StateDir: e.feedDir})
	return e.declaredIDs
}

func containsString(values []string, target string) bool {
	for _, value := range values {
		if value == target {
			return true
		}
	}
	return false
}

// livenessOfSid mirrors Python `liveness_of_sid`.
func (e *gateEnv) livenessOfSid(sid string, registry map[string]registryRecord, feed map[string]*jsonObject) string {
	if sid == "" {
		return livenessNone
	}
	rec, ok := registry[sid]
	if !ok || (rec.Alive != nil && !*rec.Alive) {
		beat := e.heartbeatLive(sid)
		if beat == nil || !*beat {
			return livenessNone
		}
		if isOpenGate(feed[sid]) || containsString(e.declaredWaitIDs(), sid) {
			return livenessParked
		}
		return livenessLive
	}
	if isOpenGate(feed[sid]) || containsString(e.declaredWaitIDs(), sid) || rec.Status == "waiting" {
		return livenessParked
	}
	return livenessLive
}

// normSessionName mirrors Python `_norm_session_name`.
func normSessionName(name string) string {
	text := strings.TrimSpace(norm.NFKC.String(name))
	runes := []rune(text)
	index := 0
	for index < len(runes) && !(unicode.IsLetter(runes[index]) || unicode.IsDigit(runes[index]) || runes[index] == '_' || runes[index] == '(') {
		index++
	}
	text = string(runes[index:])
	text = strings.Join(strings.Fields(text), " ")
	return cases.Fold().String(strings.TrimSpace(text))
}

// stripGlyph removes the leading activity glyph the way Python's
// `^[^\w\s]{1,2}\s+` does, treating Unicode letters/digits as word chars.
func stripGlyph(title string) string {
	runes := []rune(title)
	count := 0
	for count < len(runes) && count < 2 {
		r := runes[count]
		if unicode.IsLetter(r) || unicode.IsDigit(r) || r == '_' || unicode.IsSpace(r) {
			break
		}
		count++
	}
	if count == 0 || count >= len(runes) {
		return title
	}
	spaces := 0
	for count+spaces < len(runes) && unicode.IsSpace(runes[count+spaces]) {
		spaces++
	}
	if spaces == 0 {
		return title
	}
	return string(runes[count+spaces:])
}

// namesTheSameSession mirrors Python `_names_the_same_session`.
func namesTheSameSession(wanted, held string) bool {
	wanted = normSessionName(wanted)
	held = normSessionName(held)
	if wanted == "" || held == "" {
		return false
	}
	if held == wanted {
		return true
	}
	return len([]rune(held)) >= truncationMinPrefix && strings.HasPrefix(wanted, held)
}

// rosterOwner mirrors Python `roster_owner`.
func (e *gateEnv) rosterOwner(name string, registry map[string]registryRecord, feed map[string]*jsonObject) string {
	wanted := normSessionName(name)
	if wanted == "" {
		return livenessNone
	}
	sids := make([]string, 0, len(registry))
	for sid := range registry {
		sids = append(sids, sid)
	}
	sort.Strings(sids)
	for _, sid := range sids {
		rec := registry[sid]
		if rec.Alive != nil && !*rec.Alive {
			continue
		}
		if !namesTheSameSession(wanted, rec.Name) {
			continue
		}
		if isOpenGate(feed[sid]) || containsString(e.declaredWaitIDs(), sid) {
			return livenessParked
		}
		return livenessLive
	}
	return livenessNone
}

// livenessOf mirrors Python `liveness_of`.
func (e *gateEnv) livenessOf(
	sid string,
	registry map[string]registryRecord,
	feed map[string]*jsonObject,
	sessions []string,
	name string,
) string {
	ids := []string{}
	if len(sessions) > 0 {
		ids = append(ids, sessions...)
	} else if sid != "" {
		ids = append(ids, sid)
	}
	for _, one := range ids {
		verdict := e.livenessOfSid(one, registry, feed)
		if verdict != livenessNone {
			return verdict
		}
	}
	if len(ids) > 0 {
		return livenessNone
	}
	return e.rosterOwner(name, registry, feed)
}

func (e *gateEnv) enrichLiveness(
	tracked []*task,
	registry map[string]registryRecord,
	feed map[string]*jsonObject,
) {
	for _, item := range tracked {
		item.Liveness = e.livenessOf(item.Session, registry, feed, item.Sessions, item.Name)
	}
}

func openBoxCount(met string) int {
	if !strings.Contains(met, "/") {
		return 0
	}
	parts := strings.SplitN(met, "/", 2)
	done, err1 := strconv.Atoi(parts[0])
	total, err2 := strconv.Atoi(parts[1])
	if err1 != nil || err2 != nil {
		return 0
	}
	return total - done
}

func (e *gateEnv) idleStuck(item *task, nowTS float64) bool {
	if item.Liveness == livenessParked {
		return false
	}
	if item.Phase != "execution" {
		return false
	}
	if openBoxCount(item.Met) < 1 {
		return false
	}
	return (nowTS - item.Mtime) >= stuckSeconds
}

type busyStamp struct {
	Since    float64 `json:"since"`
	Progress string  `json:"progress"`
}

func (e *gateEnv) applyStuck(
	tracked []*task,
	registry map[string]registryRecord,
	prevBusy map[string]busyStamp,
	nowTS float64,
) map[string]busyStamp {
	newBusy := map[string]busyStamp{}
	for _, item := range tracked {
		var rec *registryRecord
		if item.Session != "" {
			if found, ok := registry[item.Session]; ok {
				copied := found
				rec = &copied
			}
		}
		busy := rec != nil && (rec.Alive == nil || *rec.Alive) && rec.Status == "busy"
		if !busy {
			item.Stuck = e.idleStuck(item, nowTS)
			continue
		}
		prev, hasPrev := prevBusy[item.Name]
		if hasPrev && prev.Progress == item.ProgressHash {
			since := prev.Since
			if since == 0 {
				since = nowTS
			}
			item.Stuck = (nowTS - since) >= stuckSeconds
			newBusy[item.Name] = busyStamp{Since: since, Progress: item.ProgressHash}
		} else {
			item.Stuck = false
			newBusy[item.Name] = busyStamp{Since: nowTS, Progress: item.ProgressHash}
		}
	}
	return newBusy
}

// readHolds mirrors Python `read_holds`.
func (e *gateEnv) readHolds() map[string]*jsonObject {
	data, err := readFirstExisting(e.holdsPath, e.legacyHoldsPath)
	if err != nil {
		return map[string]*jsonObject{}
	}
	parsed, err := parseJSONValue(e.ctx, data)
	if err != nil {
		return map[string]*jsonObject{}
	}
	object, ok := parsed.(*jsonObject)
	if !ok {
		return map[string]*jsonObject{}
	}
	holdsValue, ok := object.get("holds")
	if !ok || holdsValue == nil {
		return map[string]*jsonObject{}
	}
	holds, ok := holdsValue.(*jsonObject)
	if !ok {
		return map[string]*jsonObject{}
	}
	out := map[string]*jsonObject{}
	for _, key := range holds.keys {
		if entry, ok := holds.vals[key].(*jsonObject); ok {
			out[key] = entry
		}
	}
	return out
}

// panes mirrors Python `panes()` — nil means the query failed, an empty
// non-nil slice means the transport answered with nothing (or is absent).
func (e *gateEnv) panes() ([]map[string]any, bool) {
	if e.panesLoaded {
		return e.panesList, e.panesOK
	}
	e.panesLoaded = true
	ctx, cancel := context.WithTimeout(e.ctx, 10*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "wezterm", "cli", "list", "--format", "json")
	output, err := cmd.Output()
	if err != nil {
		if isCommandNotFound(err) {
			e.panesList = []map[string]any{}
			e.panesOK = true
			return e.panesList, true
		}
		e.panesList = nil
		e.panesOK = false
		return nil, false
	}
	parsed, err := parseJSONValue(e.ctx, output)
	if err != nil {
		e.panesList = nil
		e.panesOK = false
		return nil, false
	}
	items, ok := parsed.([]any)
	if !ok {
		e.panesList = nil
		e.panesOK = false
		return nil, false
	}
	listing := make([]map[string]any, 0, len(items))
	for _, item := range items {
		object, ok := item.(*jsonObject)
		if !ok {
			continue
		}
		entry := map[string]any{}
		for _, key := range object.keys {
			entry[key] = object.vals[key]
		}
		listing = append(listing, entry)
	}
	e.panesList = listing
	e.panesOK = true
	return listing, true
}

func isCommandNotFound(err error) bool {
	if err == nil {
		return false
	}
	var exitErr *exec.ExitError
	if stderrors.As(err, &exitErr) {
		return false
	}
	if stderrors.Is(err, context.DeadlineExceeded) || stderrors.Is(err, context.Canceled) {
		return false
	}
	return stderrors.Is(err, exec.ErrNotFound) || os.IsNotExist(err)
}

// registryNames mirrors Python `registry_names`.
func (e *gateEnv) registryNames() map[string]string {
	names := map[string]string{}
	paths, err := filepath.Glob(filepath.Join(e.registryDir, "*.json"))
	if err != nil {
		return names
	}
	sort.Strings(paths)
	for _, path := range paths {
		data, err := os.ReadFile(path)
		if err != nil {
			continue
		}
		parsed, err := parseJSONValue(e.ctx, data)
		if err != nil {
			continue
		}
		object, ok := parsed.(*jsonObject)
		if !ok {
			continue
		}
		sid := jsonStringField(object, "sessionId")
		if sid == "" {
			sid = jsonStringField(object, "session_id")
		}
		name := jsonStringField(object, "name")
		if sid != "" && name != "" {
			names[name] = sid
		}
	}
	return names
}

// sessionPane mirrors Python `session_pane`.
func (e *gateEnv) sessionPane(sessionID string, listing []map[string]any) (any, bool) {
	names := e.registryNames()
	for _, pane := range listing {
		title := pyString(pane["title"])
		name := title
		if _, ok := names[title]; !ok {
			name = stripGlyph(title)
		}
		if names[name] == sessionID {
			return pane["pane_id"], true
		}
	}
	return nil, false
}

// paneWindow mirrors Python `pane_window`.
func paneWindow(paneID any, listing []map[string]any) (*int, bool) {
	want := pyString(paneID)
	for _, pane := range listing {
		if pyString(pane["pane_id"]) != want {
			continue
		}
		window, ok := jsonInt(pane["window_id"])
		if !ok {
			return nil, false
		}
		return &window, true
	}
	return nil, false
}

func jsonInt(value any) (int, bool) {
	switch typed := value.(type) {
	case json.Number:
		text := typed.String()
		if strings.ContainsAny(text, ".eE") {
			return 0, false
		}
		number, err := strconv.Atoi(text)
		if err != nil {
			return 0, false
		}
		return number, true
	case int:
		return typed, true
	case int64:
		return int(typed), true
	case float64:
		if typed != float64(int(typed)) {
			return 0, false
		}
		return int(typed), true
	default:
		return 0, false
	}
}

// holdWindowID mirrors Python `hold_window_id`.
func (e *gateEnv) holdWindowID() *int {
	data, err := os.ReadFile(e.roleMapPath)
	if err != nil {
		return nil
	}
	parsed, err := parseJSONValue(e.ctx, data)
	if err != nil {
		return nil
	}
	object, ok := parsed.(*jsonObject)
	if !ok {
		return nil
	}
	entryValue, ok := object.get("Hold")
	if !ok || entryValue == nil {
		return nil
	}
	entry, ok := entryValue.(*jsonObject)
	if !ok {
		return nil
	}
	windowValue, ok := entry.get("window_id")
	if !ok {
		return nil
	}
	window, ok := jsonInt(windowValue)
	if !ok {
		return nil
	}
	return &window
}

func allDigits(value string) bool {
	if value == "" {
		return false
	}
	for _, r := range value {
		if !unicode.IsDigit(r) {
			return false
		}
	}
	return true
}

// inHoldWindow mirrors Python `in_hold_window` — nil is "unanswered".
func (e *gateEnv) inHoldWindow(target string) *bool {
	window := e.holdWindowID()
	if window == nil {
		falseValue := false
		return &falseValue
	}
	listing, ok := e.panes()
	if !ok {
		return nil
	}
	var paneID any
	if allDigits(target) {
		paneID = target
	} else {
		found, ok := e.sessionPane(target, listing)
		if !ok {
			falseValue := false
			return &falseValue
		}
		paneID = found
	}
	paneWin, ok := paneWindow(paneID, listing)
	if !ok || paneWin == nil {
		falseValue := false
		return &falseValue
	}
	result := *paneWin == *window
	return &result
}

// isHeld mirrors Python `is_held`.
func (e *gateEnv) isHeld(sessionID string) bool {
	if sessionID == "" {
		return false
	}
	if _, ok := e.readHolds()[sessionID]; ok {
		return true
	}
	result := e.inHoldWindow(sessionID)
	return result != nil && *result
}
