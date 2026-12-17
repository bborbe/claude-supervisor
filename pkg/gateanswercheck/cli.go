// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package gateanswercheck

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/bborbe/claude-supervisor/pkg"
	"github.com/bborbe/claude-supervisor/pkg/permissiontier"
)

var sessionTokenRe = regexp.MustCompile(`^(?:[0-9a-fA-F]{8}|[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12})$`)
var stampRe = regexp.MustCompile(`claude_session_id:\s*["']?([0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12})`)
var wikilinkRe = regexp.MustCompile(`\[\[([^\]|#]+)`)

type inputs struct {
	storeBase   string
	wrapperBase string
	timeout     time.Duration
	holds       map[string]bool
	sessions    []map[string]any
	taskIndex   map[string][]string
	allowlist   []permissiontier.AllowlistEntry
	claims      map[string]string
	live        map[string]bool
	ledger      pkg.SpawnLedger
	goalTitles  []string
	topicTitles []string
	isFleet     bool
	scopeAdmit  func(producer, target string) (bool, string)
}

// Main is `claude-wrapper gate-answer-check`: the Python's main(argv).
func Main(ctx context.Context, argv []string, out, errOut io.Writer) int {
	opts, err := parseArgs(argv)
	if err != "" {
		writeUsageError(errOut, err)
		return ExitRefused
	}
	environ := map[string]string{}
	for _, entry := range os.Environ() {
		if key, value, ok := strings.Cut(entry, "="); ok {
			environ[key] = value
		}
	}
	selfID, refusal := ResolveSelf(opts.selfID, environ)
	if refusal != "" {
		_, _ = fmt.Fprintf(out, "REFUSED: %s\n", refusal)
		return ExitRefused
	}
	path, pathErr := LedgerPath(selfID, "")
	if pathErr != nil {
		_, _ = fmt.Fprintf(out, "REFUSED: %v\n", pathErr)
		return ExitRefused
	}
	ledger, ledgerErr := OpenLedger(path)
	if ledgerErr != nil {
		_, _ = fmt.Fprintf(out, "REFUSED: %v\n", ledgerErr)
		return ExitRefused
	}
	defer func() { _ = ledger.Close() }()

	if opts.release {
		itemID := stripHST(opts.items[0])
		ledger.Forget(itemID)
		_, _ = fmt.Fprintln(out, mustJSON(map[string]any{"item_id": itemID, "released": true}))
		return ExitOK
	}

	loaded := loadInputs(ctx, selfID)
	seen := ledger.Items
	seenUnreadable := seen == nil
	if seen == nil {
		seen = map[string]Entry{}
	}
	spawnEdge := func(self, producer string) (bool, string) {
		return pkg.OwnParkVerdict(self, producer, loaded.ledger)
	}
	judge := func(realID string, record map[string]any, answering bool, expect string) map[string]any {
		producer, _ := record["producer_id"].(string)
		var pages []string
		if loaded.taskIndex != nil {
			pages = loaded.taskIndex[producer]
			if pages == nil {
				pages = []string{}
			}
		}
		roleHuman := pkg.IsHuman(producer, loaded.ledger)
		verdict := Decide(DecideInput{
			ItemID: realID, Item: record, SelfID: selfID, Ledger: loaded.ledger,
			Claims: loaded.claims, Holds: loaded.holds, Sessions: loaded.sessions,
			TaskFiles: pages, GoalTitles: loaded.goalTitles, TopicTitles: loaded.topicTitles,
			IsFleetManager: loaded.isFleet, Allowlist: loaded.allowlist, Live: loaded.live,
			Seen: seen, SeenUnreadable: seenUnreadable, Answering: answering,
			Expect: expect, MaxTier: opts.maxTier, RoleHuman: roleHuman, SpawnEdge: spawnEdge,
			ScopeAdmission: loaded.scopeAdmit,
		})
		_, _ = fmt.Fprintln(out, mustJSON(verdict))
		return verdict
	}

	for _, raw := range opts.items {
		itemID := stripHST(raw)
		item := readItem(loaded.storeBase, loaded.timeout, itemID)
		if len(item) == 0 && sessionTokenRe.MatchString(itemID) {
			if opts.answer {
				_, _ = fmt.Fprintf(out, "NOT_ANSWERED: %s is a session token, not an item id — re-run the check to list its open items\n", itemID)
				return ExitNotAnswered
			}
			resolved := ExpandSessionToken(itemID, readOpenItems(loaded.storeBase, loaded.timeout))
			if len(resolved) > 0 {
				for _, sub := range resolved {
					subID, _ := sub["item_id"].(string)
					if subID == "" {
						continue
					}
					verdict := judge(subID, sub, false, "")
					if !opts.dry {
						recordIfChecked(ledger, subID, verdict)
					}
				}
				continue
			}
		}
		verdict := judge(itemID, item, opts.answer, opts.expect)
		if !opts.answer {
			if !opts.dry {
				recordIfChecked(ledger, itemID, verdict)
			}
			continue
		}
		answerArgv := AnswerArgv(verdict, opts.by)
		if answerArgv == nil {
			_, _ = fmt.Fprintf(out, "NOT_ANSWERED: re-check reads %v — %v\n", verdict["verdict"], verdict["why"])
			return ExitNotAnswered
		}
		expect, _ := verdict["expect"].(string)
		ledger.Record(itemID, Entry{State: "answering", Verdict: Answerable, Expect: expect})
		if saveErr := ledger.Save(); saveErr != nil {
			_, _ = fmt.Fprintf(out, "REFUSED: %v\n", saveErr)
			return ExitRefused
		}
		rc := runAnswer(answerArgv)
		state, delivery := LedgerStateForExit(rc)
		ledger.Record(itemID, Entry{State: state, Verdict: Answerable, Expect: expect, RC: &rc, Delivery: delivery})
		if state == "failed" {
			_, _ = fmt.Fprintf(out, "ARM_FAILED: exit %d — the card is still open; the ledger records `failed` so this item stays answerable\n", rc)
		} else if delivery == "unconfirmed" {
			_, _ = fmt.Fprintln(out, "ARM_RECORDED: exit 3 — the store accepted the answer; delivery is unconfirmed, so the ledger records `answered` (delivery unconfirmed)")
		}
		return rc
	}
	if err := ledger.Close(); err != nil {
		_, _ = fmt.Fprintf(out, "REFUSED: %v\n", err)
		return ExitRefused
	}
	return ExitOK
}

func recordIfChecked(ledger *Ledger, itemID string, verdict map[string]any) {
	state, _ := verdict["verdict"].(string)
	if state != Answerable && state != Escalate {
		return
	}
	expect, _ := verdict["expect"].(string)
	why, _ := verdict["why"].(string)
	ledger.Record(itemID, Entry{State: "checked", Verdict: state, Expect: expect, Why: why})
}

func runAnswer(argv []string) int {
	if len(argv) == 0 {
		return 1
	}
	cmd := exec.Command(argv[0], argv[1:]...) // #nosec G204 -- argv is built by AnswerArgv.
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	if err := cmd.Run(); err != nil {
		if exitErr, ok := err.(*exec.ExitError); ok {
			return exitErr.ExitCode()
		}
		return 1
	}
	return 0
}

func loadInputs(ctx context.Context, selfID string) inputs {
	storeBase := strings.TrimRight(envOr("ATTENTION_STORE_URL", "http://localhost:18080"), "/")
	wrapperBase := strings.TrimRight(envOr("CLAUDE_WRAPPER_URL", "http://localhost:18090"), "/")
	timeout := 3 * time.Second
	if raw := os.Getenv("ATTENTION_STORE_TIMEOUT"); raw != "" {
		if parsed, err := time.ParseDuration(raw + "s"); err == nil {
			timeout = parsed
		}
	}
	loaded := inputs{
		storeBase: storeBase, wrapperBase: wrapperBase, timeout: timeout,
		holds: readHolds(), sessions: readSessions(wrapperBase, timeout),
		taskIndex: taskIndex(), allowlist: loadAllowlist(),
		claims: pkg.LoadClaims(pkg.SessionOwnershipClaimsPath()),
		live:   pkg.LiveIDs(""),
		ledger: pkg.ReadSpawnLedger(storeBase, timeout, os.Stderr, nil),
	}
	scope := loadScopeModel(selfID)
	loaded.goalTitles, loaded.topicTitles, loaded.isFleet = scope.goals, scope.topics, scope.isFleet
	loaded.scopeAdmit = scope.admit
	return loaded
}

func envOr(key, fallback string) string {
	if value := os.Getenv(key); value != "" {
		return value
	}
	return fallback
}

func readHolds() map[string]bool {
	path := confinedPath("SUPERVISOR_SESSION_HOLDS", filepath.Join(homeDir(), ".claude", "state", "session-holds.json"))
	raw, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return map[string]bool{}
		}
		return nil
	}
	var document struct {
		Holds map[string]any `json:"holds"`
	}
	if json.Unmarshal(raw, &document) != nil || document.Holds == nil {
		return nil
	}
	out := map[string]bool{}
	for key := range document.Holds {
		out[key] = true
	}
	return out
}

func confinedPath(envName, fallback string) string {
	value := os.Getenv(envName)
	if value == "" {
		return fallback
	}
	expanded := expandHome(value, homeDir())
	real := realOrSelf(expanded)
	home := homeDir()
	roots := []string{realOrSelf(filepath.Join(home, ".claude", "state")), realOrSelf(filepath.Join(home, ".local", "state", "claude-supervisor"))}
	for _, root := range roots {
		if real == root || strings.HasPrefix(real, root+string(os.PathSeparator)) {
			return real
		}
	}
	return fallback
}

func homeDir() string {
	home, _ := os.UserHomeDir()
	return home
}

func httpGetJSON(url string, timeout time.Duration) (any, int, bool) {
	client := &http.Client{Timeout: timeout}
	resp, err := client.Get(url)
	if err != nil {
		return nil, 0, false
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNotFound {
		return map[string]any{}, 404, true
	}
	if resp.StatusCode != http.StatusOK {
		return nil, resp.StatusCode, false
	}
	var body any
	decoder := json.NewDecoder(resp.Body)
	decoder.UseNumber()
	if err := decoder.Decode(&body); err != nil {
		return nil, resp.StatusCode, false
	}
	return body, resp.StatusCode, true
}

func readItem(storeBase string, timeout time.Duration, itemID string) map[string]any {
	body, _, ok := httpGetJSON(storeBase+"/api/1.0/attention/"+itemID, timeout)
	if !ok {
		return nil
	}
	record, ok := body.(map[string]any)
	if !ok {
		return nil
	}
	return record
}

func readSessions(wrapperBase string, timeout time.Duration) []map[string]any {
	body, _, ok := httpGetJSON(wrapperBase+"/api/1.0/sessions", timeout)
	if !ok {
		return nil
	}
	if asMap, ok := body.(map[string]any); ok {
		raw, _ := asMap["sessions"].([]any)
		return mapsFromAny(raw)
	}
	if raw, ok := body.([]any); ok {
		return mapsFromAny(raw)
	}
	return nil
}

func mapsFromAny(raw []any) []map[string]any {
	out := make([]map[string]any, 0, len(raw))
	for _, entry := range raw {
		if asMap, ok := entry.(map[string]any); ok {
			out = append(out, asMap)
		}
	}
	return out
}

func readOpenItems(storeBase string, timeout time.Duration) []map[string]any {
	body, _, ok := httpGetJSON(storeBase+"/api/1.0/attention", timeout)
	if !ok {
		return nil
	}
	raw, ok := body.([]any)
	if !ok {
		return nil
	}
	out := make([]map[string]any, 0, len(raw))
	for _, entry := range raw {
		asMap, ok := entry.(map[string]any)
		if !ok {
			continue
		}
		if state, _ := asMap["state"].(string); state == "open" {
			out = append(out, asMap)
		}
	}
	return out
}

func obsidianRoot() string {
	if value := os.Getenv("OBSIDIAN_DIR"); value != "" {
		return value
	}
	return filepath.Join(homeDir(), "Documents", "Obsidian")
}

func walkStampedPages() (map[string][]string, map[string]string) {
	root := obsidianRoot()
	entries, err := os.ReadDir(root)
	if err != nil {
		return nil, nil
	}
	index := map[string][]string{}
	texts := map[string]string{}
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		for _, sub := range []string{"25 Tasks", "24 Goals", "23 Topics"} {
			dir := filepath.Join(root, entry.Name(), sub)
			files, err := os.ReadDir(dir)
			if err != nil {
				continue
			}
			for _, file := range files {
				if file.IsDir() || !strings.HasSuffix(file.Name(), ".md") {
					continue
				}
				path := filepath.Join(dir, file.Name())
				raw, err := os.ReadFile(path)
				if err != nil {
					continue
				}
				match := stampRe.FindStringSubmatch(string(raw))
				if match == nil {
					continue
				}
				index[match[1]] = append(index[match[1]], path)
				texts[path] = string(raw)
			}
		}
	}
	return index, texts
}

func taskIndex() map[string][]string {
	index, _ := walkStampedPages()
	return index
}

type pageInfo struct {
	Title string
	Dir   string
	Goals []string
	Tasks []string
}

type scopeModel struct {
	selfID    string
	goals     []string
	topics    []string
	ownTitles map[string]bool
	pages     map[string][]pageInfo
	isFleet   bool
	manager   bool
}

func loadScopeModel(selfID string) *scopeModel {
	index, texts := walkStampedPages()
	model := &scopeModel{selfID: selfID, ownTitles: map[string]bool{}, pages: map[string][]pageInfo{}}
	if index == nil {
		return model
	}
	var allGoals []string
	for sid, paths := range index {
		for _, path := range paths {
			dir := filepath.Base(filepath.Dir(path))
			title := strings.TrimSuffix(filepath.Base(path), ".md")
			text := texts[path]
			info := pageInfo{Title: title, Dir: dir}
			switch dir {
			case "24 Goals":
				allGoals = append(allGoals, title)
				info.Tasks = wikilinksInSection(text, "## Tasks")
			case "23 Topics":
				info.Goals = wikilinksInSection(text, "## Goals")
			case "25 Tasks":
				info.Goals = wikilinksInLine(text, "goals:")
			}
			model.pages[sid] = append(model.pages[sid], info)
		}
	}
	entries := model.pages[selfID]
	var goalPages, topicPages []pageInfo
	for _, entry := range entries {
		if entry.Dir == "24 Goals" {
			goalPages = append(goalPages, entry)
		} else if entry.Dir == "23 Topics" {
			topicPages = append(topicPages, entry)
		}
	}
	switch {
	case len(goalPages) > 0:
		for _, entry := range goalPages {
			model.goals = append(model.goals, entry.Title)
		}
		model.manager = true
	case len(topicPages) > 0:
		for _, entry := range topicPages {
			model.topics = append(model.topics, entry.Title)
			model.goals = append(model.goals, entry.Goals...)
		}
		model.manager = true
	case isFleetManager(selfID):
		model.isFleet = true
		model.manager = true
		model.goals = allGoals
	case len(entries) > 0:
		model.ownTitles[entries[0].Title] = true
		model.goals = append(model.goals, entries[0].Goals...)
	}
	model.goals = unique(model.goals)
	model.topics = unique(model.topics)
	for _, goal := range model.goals {
		model.ownTitles[goal] = true
	}
	for _, topic := range model.topics {
		model.ownTitles[topic] = true
	}
	for _, entries := range model.pages {
		for _, entry := range entries {
			if entry.Dir != "25 Tasks" {
				continue
			}
			for _, goal := range entry.Goals {
				if contains(model.goals, goal) {
					model.ownTitles[entry.Title] = true
				}
			}
			for _, goal := range model.goals {
				for _, goalEntry := range model.pages[selfID] {
					if goalEntry.Dir == "24 Goals" && goalEntry.Title == goal && contains(goalEntry.Tasks, entry.Title) {
						model.ownTitles[entry.Title] = true
					}
				}
			}
		}
	}
	return model
}

func (m *scopeModel) admit(producer, target string) (bool, string) {
	if !m.manager {
		return false, "not a manager session — no goal or topic page names " + shortID(m.selfID)
	}
	if producer == "" {
		return false, "card names no producing session"
	}
	if producer == m.selfID {
		return false, "this session's own card — self-approval"
	}
	if m.isFleet {
		if target == "fleet" {
			return true, "fleet tier: card is targeted " + pyRepr(target)
		}
		return false, "fleet manager answers only fleet-targeted cards (target " + pyRepr(target) + ")"
	}
	if strings.HasPrefix(target, "goal:") {
		name := strings.TrimPrefix(target, "goal:")
		if name != "" && contains(m.goals, name) {
			return true, "climbed tier: card is targeted " + pyRepr(target)
		}
	}
	if strings.HasPrefix(target, "topic:") {
		name := strings.TrimPrefix(target, "topic:")
		if name != "" && contains(m.topics, name) {
			return true, "climbed tier: card is targeted " + pyRepr(target)
		}
	}
	entries := m.pages[producer]
	if len(entries) == 0 {
		return false, "no vault page stamps " + shortID(producer)
	}
	titles := map[string]bool{}
	for _, entry := range entries {
		titles[entry.Title] = true
	}
	if len(titles) != 1 {
		return false, fmt.Sprintf("%d vault pages stamp %s", len(titles), shortID(producer))
	}
	entry := entries[0]
	if m.ownTitles[entry.Title] {
		return true, "in this manager's subject: " + entry.Title
	}
	if len(entry.Goals) > 0 {
		return false, "foreign-goal:" + entry.Goals[0]
	}
	return false, "owner-unknown"
}

func contains(values []string, want string) bool {
	for _, value := range values {
		if value == want {
			return true
		}
	}
	return false
}

func wikilinksInSection(text, heading string) []string {
	lines := strings.Split(text, "\n")
	collecting := false
	var collected []string
	for _, line := range lines {
		if strings.TrimSpace(line) == heading {
			collecting = true
			continue
		}
		if collecting {
			if strings.HasPrefix(strings.TrimSpace(line), "#") {
				break
			}
			collected = append(collected, line)
		}
	}
	if len(collected) == 0 {
		return nil
	}
	return allWikilinks(strings.Join(collected, "\n"))
}
func wikilinksInLine(text, prefix string) []string {
	for _, line := range strings.Split(text, "\n") {
		if strings.HasPrefix(line, prefix) {
			return allWikilinks(line)
		}
	}
	return nil
}

func allWikilinks(text string) []string {
	var out []string
	for _, match := range wikilinkRe.FindAllStringSubmatch(text, -1) {
		if len(match) > 1 {
			out = append(out, strings.TrimSpace(match[1]))
		}
	}
	return out
}

func unique(values []string) []string {
	seen := map[string]bool{}
	out := make([]string, 0, len(values))
	for _, value := range values {
		if value == "" || seen[value] {
			continue
		}
		seen[value] = true
		out = append(out, value)
	}
	sort.Strings(out)
	return out
}

func isFleetManager(selfID string) bool {
	dir := os.Getenv("SUPERVISOR_WORKER_MANAGER_DIR")
	if dir == "" {
		dir = os.Getenv("WORKER_MANAGER_STATE_DIR")
	}
	if dir == "" {
		dir = filepath.Join(homeDir(), ".claude", "state", "worker-manager")
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return false
	}
	bestID := ""
	bestTime := ""
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".json") {
			continue
		}
		raw, err := os.ReadFile(filepath.Join(dir, entry.Name()))
		if err != nil {
			continue
		}
		var record map[string]any
		if json.Unmarshal(raw, &record) != nil {
			continue
		}
		if branch, _ := record["branch"].(string); branch != "fleet" {
			continue
		}
		resolved, _ := record["resolved_at"].(string)
		if resolved >= bestTime {
			bestTime = resolved
			if sid, _ := record["session_id"].(string); sid != "" {
				bestID = sid
			} else {
				bestID = strings.TrimSuffix(entry.Name(), ".json")
			}
		}
	}
	return bestID == selfID && selfID != ""
}

func loadAllowlist() []permissiontier.AllowlistEntry {
	candidates := []string{}
	if root := os.Getenv("CLAUDE_PLUGIN_ROOT"); root != "" {
		candidates = append(candidates, filepath.Join(root, "server", "manager-allowlist.json"))
	}
	if executable, err := os.Executable(); err == nil {
		binDir := filepath.Dir(executable)
		candidates = append(candidates,
			filepath.Join(binDir, "server", "manager-allowlist.json"),
			filepath.Join(binDir, "..", "server", "manager-allowlist.json"))
	}
	home := homeDir()
	candidates = append(candidates, filepath.Join(home, ".claude", "plugins", "marketplaces", "claude-supervisor", "server", "manager-allowlist.json"))
	candidates = append(candidates, filepath.Join("server", "manager-allowlist.json"))
	for _, candidate := range candidates {
		raw, err := os.ReadFile(candidate)
		if err != nil {
			continue
		}
		var document struct {
			Entries []permissiontier.AllowlistEntry `json:"entries"`
		}
		if json.Unmarshal(raw, &document) != nil {
			return nil
		}
		return document.Entries
	}
	return nil
}
