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
	"github.com/bborbe/claude-supervisor/pkg/goalsdeclaration"
	"github.com/bborbe/claude-supervisor/pkg/ownership"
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
		if ledger.Items == nil {
			_, _ = fmt.Fprintln(out, "REFUSED: the dedup ledger is unreadable")
			return ExitRefused
		}
		itemID := stripHST(opts.items[0])
		ledger.Forget(itemID)
		if closeErr := ledger.Close(); closeErr != nil {
			_, _ = fmt.Fprintf(out, "REFUSED: %v\n", closeErr)
			return ExitRefused
		}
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
		item, itemOK := readItem(loaded.storeBase, loaded.timeout, itemID)
		if itemOK && len(item) == 0 && sessionTokenRe.MatchString(itemID) {
			if opts.answer {
				if closeErr := ledger.Close(); closeErr != nil {
					_, _ = fmt.Fprintf(out, "REFUSED: %v\n", closeErr)
					return ExitRefused
				}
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
			if closeErr := ledger.Close(); closeErr != nil {
				_, _ = fmt.Fprintf(out, "REFUSED: %v\n", closeErr)
				return ExitRefused
			}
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
		if closeErr := ledger.Close(); closeErr != nil {
			_, _ = fmt.Fprintf(out, "REFUSED: %v\n", closeErr)
			return ExitRefused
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
	pages := walkPages(ctx)
	loaded := inputs{
		storeBase: storeBase, wrapperBase: wrapperBase, timeout: timeout,
		holds: readHolds(), sessions: readSessions(wrapperBase, timeout),
		taskIndex: taskIndexFromPages(pages), allowlist: loadAllowlist(),
		claims: pkg.LoadClaims(pkg.SessionOwnershipClaimsPath()),
		live:   pkg.LiveIDs(""),
		ledger: pkg.ReadSpawnLedger(storeBase, timeout, os.Stderr, nil),
	}
	scope := loadScopeModel(ctx, selfID, pages)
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
	real := filepath.Clean(resolveReal(expanded))
	home := homeDir()
	xdg := os.Getenv("XDG_STATE_HOME")
	if xdg == "" {
		xdg = filepath.Join(home, ".local", "state")
	}
	roots := []string{filepath.Clean(resolveReal(filepath.Join(home, ".claude", "state"))), filepath.Clean(resolveReal(filepath.Join(xdg, "claude-supervisor")))}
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

func readItem(storeBase string, timeout time.Duration, itemID string) (map[string]any, bool) {
	body, status, ok := httpGetJSON(storeBase+"/api/1.0/attention/"+itemID, timeout)
	if !ok {
		return nil, false
	}
	if status == http.StatusNotFound {
		return map[string]any{}, true
	}
	record, ok := body.(map[string]any)
	if !ok {
		return nil, false
	}
	return record, true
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
	if value := os.Getenv("SUPERVISOR_VAULTS_ROOT"); value != "" {
		return value
	}
	return filepath.Join(homeDir(), "Documents", "Obsidian")
}

var (
	claudeStampRe  = regexp.MustCompile(`(?m)^claude_session_id:\s*["']?([0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12})`)
	sessionEntryRe = regexp.MustCompile(`(?m)^\s*-\s+session_id:\s*["']?([0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12})`)
	tasksHeadingRe = regexp.MustCompile(`(?m)^# Tasks\s*$`)
	nextHeadingRe  = regexp.MustCompile(`(?m)^# `)
	firstLinkRe    = regexp.MustCompile(`\[\[([^\]|#]+)`)
)

type pageFile struct {
	Path  string
	Dir   string
	Title string
	Text  string
	Front string
}

func frontmatter(text string) string {
	if !strings.HasPrefix(text, "---") {
		return ""
	}
	end := strings.Index(text[3:], "\n---")
	if end < 0 {
		return ""
	}
	return text[3 : 3+end]
}

type pageDir struct {
	Dir  string
	Kind string
}

func walkPages(ctx context.Context) []pageFile {
	var pages []pageFile
	for _, pageDirectory := range pageDirectories(ctx) {
		if ctx.Err() != nil {
			return nil
		}
		files, err := os.ReadDir(pageDirectory.Dir)
		if err != nil {
			continue
		}
		for _, file := range files {
			if ctx.Err() != nil {
				return nil
			}
			if file.IsDir() || !strings.HasSuffix(file.Name(), ".md") {
				continue
			}
			path := filepath.Join(pageDirectory.Dir, file.Name())
			raw, err := os.ReadFile(path)
			if err != nil {
				continue
			}
			text := string(raw)
			pages = append(pages, pageFile{
				Path: path, Dir: pageDirectory.Kind, Title: strings.TrimSuffix(file.Name(), ".md"),
				Text: text, Front: frontmatter(text),
			})
		}
	}
	return pages
}

func pageDirectories(ctx context.Context) []pageDir {
	if os.Getenv("OBSIDIAN_DIR") != "" || os.Getenv("SUPERVISOR_VAULTS_ROOT") != "" {
		return probeVaultRoot(obsidianRoot())
	}
	configCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	output, err := exec.CommandContext(configCtx, "vault-cli", "--output", "json", "config", "list").Output()
	if err == nil {
		var vaults []struct {
			Path      string `json:"path"`
			TasksDir  string `json:"tasks_dir"`
			GoalsDir  string `json:"goals_dir"`
			TopicsDir string `json:"topics_dir"`
		}
		if json.Unmarshal(output, &vaults) == nil && len(vaults) > 0 {
			var dirs []pageDir
			seen := map[string]bool{}
			add := func(dir, kind string) {
				if dir == "" {
					return
				}
				expanded := expandHome(dir, homeDir())
				if info, statErr := os.Stat(expanded); statErr != nil || !info.IsDir() {
					return
				}
				real := resolveReal(expanded)
				if seen[real] {
					return
				}
				seen[real] = true
				dirs = append(dirs, pageDir{Dir: expanded, Kind: kind})
			}
			for _, vault := range vaults {
				root := expandHome(vault.Path, homeDir())
				if root == "" {
					continue
				}
				if vault.TasksDir != "" {
					add(filepath.Join(root, vault.TasksDir), "task")
				}
				if vault.GoalsDir != "" {
					add(filepath.Join(root, vault.GoalsDir), "goal")
				}
				if vault.TopicsDir != "" {
					add(filepath.Join(root, vault.TopicsDir), "topic")
				}
				for _, sub := range []string{"25 Tasks", "24 Tasks", "tasks"} {
					add(filepath.Join(root, sub), "task")
				}
				for _, sub := range []string{"24 Goals", "23 Goals", "goals"} {
					add(filepath.Join(root, sub), "goal")
				}
				for _, sub := range []string{"23 Topics", "topics"} {
					add(filepath.Join(root, sub), "topic")
				}
			}
			if len(dirs) > 0 {
				return dirs
			}
		}
	}
	return probeVaultRoot(obsidianRoot())
}

func probeVaultRoot(root string) []pageDir {
	entries, err := os.ReadDir(root)
	if err != nil {
		return nil
	}
	var dirs []pageDir
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		for _, spec := range []struct {
			subs []string
			kind string
		}{
			{[]string{"25 Tasks", "24 Tasks", "tasks"}, "task"},
			{[]string{"24 Goals", "23 Goals", "goals"}, "goal"},
			{[]string{"23 Topics", "topics"}, "topic"},
		} {
			for _, sub := range spec.subs {
				dir := filepath.Join(root, entry.Name(), sub)
				if info, statErr := os.Stat(dir); statErr == nil && info.IsDir() {
					dirs = append(dirs, pageDir{Dir: dir, Kind: spec.kind})
				}
			}
		}
	}
	return dirs
}

func taskLinks(text string) []string {
	match := tasksHeadingRe.FindStringIndex(text)
	if match == nil {
		return nil
	}
	rest := text[match[1]:]
	if next := nextHeadingRe.FindStringIndex(rest); next != nil {
		rest = rest[:next[0]]
	}
	var out []string
	for _, line := range strings.Split(rest, "\n") {
		if !strings.HasPrefix(strings.TrimLeft(line, " \t"), "-") {
			continue
		}
		if links := firstLinkRe.FindAllStringSubmatch(line, -1); len(links) > 0 {
			out = append(out, strings.TrimSpace(links[0][1]))
		}
	}
	return out
}

func declaredGoals(text string) []string {
	var out []string
	for _, line := range ownership.GoalsSection(text) {
		trimmed := strings.TrimLeft(line, " \t")
		if !strings.HasPrefix(trimmed, "- ") && !strings.HasPrefix(trimmed, "* ") {
			continue
		}
		start := strings.Index(line, "[[")
		if start == -1 {
			continue
		}
		end := -1
		for _, sep := range []string{"]]", "|", "#"} {
			if idx := strings.Index(line[start:], sep); idx != -1 {
				if abs := start + idx; end == -1 || abs < end {
					end = abs
				}
			}
		}
		if end == -1 {
			continue
		}
		if target := strings.TrimSpace(line[start+2 : end]); target != "" {
			out = append(out, target)
		}
	}
	return out
}

func taskIndexFromPages(pages []pageFile) map[string][]string {
	if pages == nil {
		return nil
	}
	index := map[string][]string{}
	for _, page := range pages {
		if page.Front == "" || isTopicDir(page.Dir) {
			continue
		}
		ids := map[string]bool{}
		for _, match := range claudeStampRe.FindAllStringSubmatch(page.Front, -1) {
			ids[match[1]] = true
		}
		for id := range ids {
			index[id] = append(index[id], page.Path)
		}
	}
	return index
}

func isTaskDir(kind string) bool  { return kind == "task" }
func isGoalDir(kind string) bool  { return kind == "goal" }
func isTopicDir(kind string) bool { return kind == "topic" }

type pageEntry struct {
	Title string
	Kind  string
	Goals []string
}

type scopeModel struct {
	selfID    string
	goals     []string
	topics    []string
	ownTitles map[string]bool
	pages     map[string][]pageEntry
	isFleet   bool
	manager   bool
	reason    string
}

func addSessionEntry(sessions map[string][]pageEntry, sid string, entry pageEntry) {
	for _, existing := range sessions[sid] {
		if existing.Title == entry.Title {
			return
		}
	}
	sessions[sid] = append(sessions[sid], entry)
}

func ownerCheck(ctx context.Context, selfID string) (bool, string) {
	ownershipVerdict := pkg.OfSession(ctx, pkg.DefaultOwnershipProbes(), selfID, "", "")
	if ownershipVerdict.Verdict == pkg.OwnershipNotOwner {
		return false, ownershipVerdict.Reason
	}
	return true, ""
}

func loadScopeModel(ctx context.Context, selfID string, pages []pageFile) *scopeModel {
	model := &scopeModel{selfID: selfID, ownTitles: map[string]bool{}, pages: map[string][]pageEntry{}}
	if pages == nil {
		return model
	}
	sessions := map[string][]pageEntry{}
	goalTasks := map[string]map[string]bool{}
	declaring := map[string]map[string]bool{}
	managers := map[string][]string{}
	topics := map[string]map[string]bool{}
	topicManagers := map[string][]string{}
	allGoalsSet := map[string]bool{}
	for _, page := range pages {
		if ctx.Err() != nil {
			return model
		}
		switch {
		case isTaskDir(page.Dir):
			if page.Front == "" {
				continue
			}
			declared := goalsdeclaration.GoalNames(page.Front)
			entry := pageEntry{Title: page.Title, Kind: "task", Goals: declared}
			for _, goal := range declared {
				if declaring[goal] == nil {
					declaring[goal] = map[string]bool{}
				}
				declaring[goal][page.Title] = true
			}
			if match := claudeStampRe.FindStringSubmatch(page.Front); match != nil {
				addSessionEntry(sessions, match[1], entry)
			}
			for _, match := range sessionEntryRe.FindAllStringSubmatch(page.Front, -1) {
				addSessionEntry(sessions, match[1], entry)
			}
		case isGoalDir(page.Dir):
			allGoalsSet[page.Title] = true
			if goalTasks[page.Title] == nil {
				goalTasks[page.Title] = map[string]bool{}
			}
			for _, task := range taskLinks(page.Text) {
				goalTasks[page.Title][task] = true
			}
			if match := claudeStampRe.FindStringSubmatch(page.Front); match != nil {
				managers[match[1]] = append(managers[match[1]], page.Title)
			}
		case isTopicDir(page.Dir):
			if topics[page.Title] == nil {
				topics[page.Title] = map[string]bool{}
			}
			for _, goal := range declaredGoals(page.Text) {
				topics[page.Title][goal] = true
			}
			if match := claudeStampRe.FindStringSubmatch(page.Front); match != nil {
				topicManagers[match[1]] = append(topicManagers[match[1]], page.Title)
			}
		}
	}
	allGoals := make([]string, 0, len(allGoalsSet))
	for goal := range allGoalsSet {
		allGoals = append(allGoals, goal)
	}
	sort.Strings(allGoals)
	canon := map[string]string{}
	for _, goal := range allGoals {
		canon[strings.ToLower(goal)] = goal
	}
	model.pages = sessions

	if titles, ok := managers[selfID]; ok {
		stamped := unique(titles)
		if owned, reason := ownerCheck(ctx, selfID); !owned {
			model.reason = fmt.Sprintf("session %s is stamped as the manager of %s but is not an owner (%s)", shortID(selfID), strings.Join(stamped, ", "), reason)
		} else {
			model.goals = stamped
			model.manager = true
		}
	} else if titles, ok := topicManagers[selfID]; ok {
		stamped := unique(titles)
		if owned, reason := ownerCheck(ctx, selfID); !owned {
			model.reason = fmt.Sprintf("session %s is stamped as the manager of topic %s but is not an owner (%s)", shortID(selfID), strings.Join(stamped, ", "), reason)
		} else {
			model.topics = stamped
			var memberGoals []string
			for _, topic := range stamped {
				for goal := range topics[topic] {
					if canonical, ok := canon[strings.ToLower(goal)]; ok {
						memberGoals = append(memberGoals, canonical)
					} else {
						memberGoals = append(memberGoals, goal)
					}
				}
			}
			model.goals = unique(memberGoals)
			model.manager = true
		}
	} else if isFleetManager(selfID) {
		model.goals = allGoals
		model.manager = true
		model.isFleet = true
	} else {
		entries := sessions[selfID]
		titles := map[string]bool{}
		for _, entry := range entries {
			titles[entry.Title] = true
		}
		switch {
		case len(titles) == 0:
			model.reason = fmt.Sprintf("session %s is stamped on no task or goal page", shortID(selfID))
		case len(titles) > 1:
			model.reason = fmt.Sprintf("session %s is stamped on %d pages", shortID(selfID), len(titles))
		case entries[0].Kind == "goal":
			model.goals = []string{entries[0].Title}
		default:
			model.ownTitles[entries[0].Title] = true
			model.goals = append(model.goals, entries[0].Goals...)
		}
	}
	model.goals = unique(model.goals)
	model.topics = unique(model.topics)
	if model.reason == "" {
		for _, topic := range model.topics {
			model.ownTitles[topic] = true
		}
		for _, goal := range model.goals {
			model.ownTitles[goal] = true
			for task := range goalTasks[goal] {
				model.ownTitles[task] = true
			}
			for task := range declaring[goal] {
				model.ownTitles[task] = true
			}
		}
		if len(model.ownTitles) == 0 {
			model.reason = fmt.Sprintf("session %s resolves to a page with no tasks", shortID(selfID))
		}
	}
	if model.reason != "" {
		model.manager = false
	}
	return model
}

func (m *scopeModel) admit(producer, target string) (bool, string) {
	if m.reason != "" {
		return false, "scope unresolved: " + m.reason
	}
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
