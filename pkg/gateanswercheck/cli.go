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
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/bborbe/claude-supervisor/pkg"
	"github.com/bborbe/claude-supervisor/pkg/permissiontier"
	"github.com/bborbe/claude-supervisor/pkg/sessionscope"
	"github.com/bborbe/claude-supervisor/pkg/statehome"
)

var sessionTokenRe = regexp.MustCompile(`^(?:[0-9a-fA-F]{8}|[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12})$`)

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
			ParkByRequestID: func(producer, requestID string) *BoundPark {
				return readBoundPark(loaded.wrapperBase, loaded.timeout, producer, requestID)
			},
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
		if parsed, err := time.ParseDuration(raw + "s"); err == nil && parsed > 0 {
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
		ledger: pkg.ReadSpawnLedger(storeBase, pkg.SpawnLedgerDefaultTimeout, os.Stderr, nil),
	}
	scope := loadScope(ctx, selfID)
	loaded.goalTitles, loaded.topicTitles, loaded.isFleet = scope.SelfGoals, scope.SelfTopics, scope.IsFleetManager
	loaded.scopeAdmit = func(producer, target string) (bool, string) {
		return scope.Admission(producer, selfID, target)
	}
	return loaded
}

func loadScope(ctx context.Context, selfID string) *sessionscope.Scope {
	return sessionscope.Load(ctx, selfID, nil, sessionscope.LoadOptions{VaultsRoot: obsidianRoot()})
}

func envOr(key, fallback string) string {
	if value := os.Getenv(key); value != "" {
		return value
	}
	return fallback
}

// defaultSessionHoldsPath resolves the hold store the reader opens: the moved
// `$XDG_STATE_HOME/claude-supervisor/session-holds.json` when it exists, else
// the pre-move `~/.claude/state/session-holds.json`, else the moved path.
func defaultSessionHoldsPath() string {
	current := statehome.ServiceStateDir("session-holds.json")
	if current == "" {
		return filepath.Join(homeDir(), ".claude", "state", "session-holds.json")
	}
	if _, err := os.Stat(current); err == nil {
		return current
	}
	legacy := filepath.Join(homeDir(), ".claude", "state", "session-holds.json")
	if _, err := os.Stat(legacy); err == nil {
		return legacy
	}
	return current
}

func readHolds() map[string]bool {
	path := confinedPath("SUPERVISOR_SESSION_HOLDS", defaultSessionHoldsPath())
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
	resolved, ok := resolveRealStrict(expanded)
	if !ok {
		return fallback
	}
	real := filepath.Clean(resolved)
	home := homeDir()
	xdg := os.Getenv("XDG_STATE_HOME")
	if xdg == "" {
		xdg = filepath.Join(home, ".local", "state")
	}
	roots := []string{}
	for _, rootPath := range []string{filepath.Join(home, ".claude", "state"), filepath.Join(xdg, "claude-supervisor")} {
		resolvedRoot, ok := resolveRealStrict(rootPath)
		if !ok {
			return fallback
		}
		roots = append(roots, filepath.Clean(resolvedRoot))
	}
	for _, root := range roots {
		if real == root || strings.HasPrefix(real, root+string(os.PathSeparator)) {
			return real
		}
	}
	return fallback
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

// readBoundPark reads the wrapper's own record for one pending request id.
//
// ⚠️ The session list reports only the question the child registered LAST; a
// worker can hold more than one pending permission request (its own park plus a
// helper's), so the park a card is BOUND to is not always `row["question"]`.
// The wrapper keeps every pending request keyed by its request id and exposes
// it at `/api/1.0/sessions/{id}/question/{request_id}`. A request the wrapper
// does not hold reads back as a zero question, so a mismatched id returns nil
// and the caller falls back to the current question.
func readBoundPark(wrapperBase string, timeout time.Duration, producer, requestID string) *BoundPark {
	body, status, ok := httpGetJSON(
		wrapperBase+"/api/1.0/sessions/"+url.PathEscape(producer)+"/question/"+url.PathEscape(requestID), timeout,
	)
	if !ok || status != http.StatusOK {
		return nil
	}
	payload, ok := body.(map[string]any)
	if !ok {
		return nil
	}
	question, _ := payload["question"].(map[string]any)
	if question == nil {
		return nil
	}
	if id, _ := question["request_id"].(string); id != requestID {
		return nil
	}
	answered, _ := payload["answered"].(bool)
	return &BoundPark{Question: question, Answered: answered}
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
		return expandHome(value, homeDir())
	}
	if value := os.Getenv("SUPERVISOR_VAULTS_ROOT"); value != "" {
		return expandHome(value, homeDir())
	}
	return filepath.Join(homeDir(), "vaults")
}

var claudeStampRe = regexp.MustCompile(`claude_session_id:\s*["']?([0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12})`)

type pageFile struct {
	Path   string
	Dir    string
	Stamps []string
}

type pageDir struct {
	Dir  string
	Kind string
}

func walkPages(ctx context.Context) []pageFile {
	directories := pageDirectories(ctx)
	if len(directories) == 0 {
		return nil
	}
	pages := make([]pageFile, 0)
	for _, pageDirectory := range directories {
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
			head, err := readHead(path, 600)
			if err != nil {
				continue
			}
			match := claudeStampRe.FindStringSubmatch(head)
			if match == nil {
				continue
			}
			pages = append(pages, pageFile{Path: path, Dir: pageDirectory.Kind, Stamps: []string{match[1]}})
		}
	}
	return pages
}

func readHead(path string, limit int) (string, error) {
	file, err := os.Open(path) // #nosec G304 -- read-only vault page probe.
	if err != nil {
		return "", err
	}
	defer file.Close()
	buf := make([]byte, limit)
	n, err := io.ReadFull(file, buf)
	if err != nil && err != io.EOF && err != io.ErrUnexpectedEOF {
		return "", err
	}
	return string(buf[:n]), nil
}

func pageDirectories(ctx context.Context) []pageDir {
	root := obsidianRoot()
	known := configuredVaultDirs(ctx)
	entries, err := os.ReadDir(root)
	if err != nil {
		return nil
	}
	var dirs []pageDir
	seen := map[string]bool{}
	add := func(dir, kind string) {
		info, statErr := os.Stat(dir)
		if statErr != nil || !info.IsDir() {
			return
		}
		resolved, ok := resolveRealStrict(dir)
		if !ok {
			resolved = filepath.Clean(dir)
		}
		real := resolved
		if seen[real] {
			return
		}
		seen[real] = true
		dirs = append(dirs, pageDir{Dir: dir, Kind: kind})
	}
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		vault := filepath.Join(root, entry.Name())
		vaultKey, ok := resolveRealStrict(vault)
		if !ok {
			vaultKey = filepath.Clean(vault)
		}
		subs := known[vaultKey]
		if len(subs) == 0 {
			for _, sub := range []string{"25 Tasks", "24 Tasks", "24 Goals", "23 Goals", "tasks"} {
				kind := "task"
				if strings.Contains(sub, "Goal") || strings.Contains(sub, "goals") {
					kind = "goal"
				}
				subs = append(subs, configuredSub{sub: sub, kind: kind})
			}
		}
		for _, sub := range subs {
			add(filepath.Join(vault, sub.sub), sub.kind)
		}
	}
	return dirs
}

type configuredSub struct {
	sub  string
	kind string
}

// configuredVaultDirs mirrors fleet-sessions.py's vault_dirs_from_cli: the configured
// tasks_dir/goals_dir per vault realpath, so vaults absent from vault-cli's config still
// fall back to the probe list rather than disappearing from the brief index.
func configuredVaultDirs(ctx context.Context) map[string][]configuredSub {
	configCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	output, err := exec.CommandContext(configCtx, "vault-cli", "--output", "json", "config", "list").Output()
	if err != nil {
		return nil
	}
	var vaults []struct {
		Path      string `json:"path"`
		TasksDir  string `json:"tasks_dir"`
		GoalsDir  string `json:"goals_dir"`
		TopicsDir string `json:"topics_dir"`
	}
	if json.Unmarshal(output, &vaults) != nil {
		return nil
	}
	known := map[string][]configuredSub{}
	for _, vault := range vaults {
		path := expandHome(vault.Path, homeDir())
		if path == "" {
			continue
		}
		var subs []configuredSub
		if vault.TasksDir != "" {
			subs = append(subs, configuredSub{sub: vault.TasksDir, kind: "task"})
		}
		if vault.GoalsDir != "" {
			subs = append(subs, configuredSub{sub: vault.GoalsDir, kind: "goal"})
		}
		if len(subs) > 0 {
			key, ok := resolveRealStrict(path)
			if !ok {
				key = filepath.Clean(path)
			}
			known[key] = subs
		}
	}
	return known
}

func taskIndexFromPages(pages []pageFile) map[string][]string {
	if pages == nil {
		return nil
	}
	index := map[string][]string{}
	for _, page := range pages {
		if isTopicDir(page.Dir) {
			continue
		}
		for _, id := range page.Stamps {
			index[id] = append(index[id], page.Path)
		}
	}
	return index
}

func isTopicDir(kind string) bool { return kind == "topic" }

func isFleetManager(selfID string) bool {
	dir := os.Getenv("SUPERVISOR_WORKER_MANAGER_DIR")
	if dir == "" {
		dir = os.Getenv("WORKER_MANAGER_STATE_DIR")
	}
	if dir == "" {
		dir = filepath.Join(homeDir(), ".claude", "state", "worker-manager")
	}
	dir = expandHome(dir, homeDir())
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
