// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

// Package sessionscope ports `scripts/session-scope.py`: which goal a session
// belongs to, read from the vault — the ownership input the spawn edge cannot
// give. The Python script stays (Class B) for its Python consumers.
package sessionscope

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/bborbe/claude-supervisor/pkg"
	"github.com/bborbe/claude-supervisor/pkg/goalsdeclaration"
	"github.com/bborbe/claude-supervisor/pkg/ownership"
)

const (
	fleetBranch        = "fleet"
	keeperTTL          = 60 * time.Second
	probeTasksFolder   = "25 Tasks"
	probeGoalsFolder   = "24 Goals"
	probeTopicsFolder  = "23 Topics"
	noSelfReason       = "no --self session id supplied"
	noPagesReason      = "no task, goal or topic page found in any configured vault"
	probeTasksLegacy   = "24 Tasks"
	probeGoalsLegacy   = "23 Goals"
	probeTopicsLegacy  = "topics"
	probeTasksShort    = "tasks"
	probeGoalsShort    = "goals"
	ownerUnknownReason = "owner-unknown"
)

var (
	probeTasks  = []string{probeTasksFolder, probeTasksLegacy, probeTasksShort}
	probeGoals  = []string{probeGoalsFolder, probeGoalsLegacy, probeGoalsShort}
	probeTopics = []string{probeTopicsFolder, probeTopicsLegacy}

	wikilink     = regexp.MustCompile(`\[\[([^\]|#]+)`)
	tasksHeading = regexp.MustCompile(`(?m)^# Tasks\s*$`)
	nextHeading  = regexp.MustCompile(`(?m)^# `)
)

// Entry is one page a session id is stamped on.
type Entry struct {
	Title string
	Kind  string
	Goals []string
	Root  string
}

type keeperAnswer struct {
	expires time.Time
	tier    string
	own     *pkg.Ownership
}

// Scope is the asking manager's tracked set, and what a session's page says about it.
type Scope struct {
	Sessions       map[string][]Entry
	Goals          map[string]map[string]bool
	OwnTitles      map[string]bool
	SelfGoals      []string
	SelfTopics     []string
	Reason         string
	ManagerScope   bool
	IsFleetManager bool
	Managers       map[string][]string
	Roots          []string
	GoalFolders    map[string][]string
	GoalHomes      map[string][]string
	SelfOwnership  *pkg.Ownership
	keepers        map[string]keeperAnswer
	keepersMu      sync.Mutex
	declaring      map[string]map[string]bool
}

// Resolved reports whether the asking session has a page this module could scope.
func (s *Scope) Resolved() bool { return len(s.OwnTitles) > 0 }

func (s *Scope) attributed(sessionID string) *Entry {
	entries := s.Sessions[sessionID]
	titles := map[string]bool{}
	for _, entry := range entries {
		titles[entry.Title] = true
	}
	if len(titles) != 1 || len(entries) == 0 {
		return nil
	}
	return &entries[0]
}

// Exclusion returns (exclude?, reason) for one gated session.
func (s *Scope) Exclusion(sessionID, selfID string) (bool, string) {
	if !s.Resolved() || sessionID == "" || sessionID == selfID {
		return false, ""
	}
	entries := s.Sessions[sessionID]
	titles := map[string]bool{}
	for _, entry := range entries {
		titles[entry.Title] = true
	}
	if len(titles) != 1 {
		return false, ""
	}
	entry := entries[0]
	if s.OwnTitles[entry.Title] {
		return false, ""
	}
	if len(entry.Goals) > 0 && entry.Goals[0] != "" {
		return true, "foreign-goal:" + entry.Goals[0]
	}
	return true, ownerUnknownReason
}

// Admission returns (admit?, reason) for one gated session — the fail-closed twin.
func (s *Scope) Admission(sessionID, selfID, target string) (bool, string) {
	if !s.Resolved() {
		reason := s.Reason
		if reason == "" {
			reason = "no page for this manager"
		}
		return false, "scope unresolved: " + reason
	}
	if !s.ManagerScope {
		return false, "not a manager session — no goal or topic page names " + first8(selfID)
	}
	if sessionID == "" {
		return false, "card names no producing session"
	}
	if sessionID == selfID {
		return false, "this session's own card — self-approval"
	}
	if s.IsFleetManager {
		if target == fleetBranch {
			return true, "fleet tier: card is targeted 'fleet'"
		}
		shown := target
		if shown == "" {
			shown = "unset"
		}
		return false, "fleet manager answers only fleet-targeted cards (target '" + shown + "')"
	}
	if s.ownTierTarget(target) {
		return true, "climbed tier: card is targeted '" + target + "'"
	}
	entries := s.Sessions[sessionID]
	titles := map[string]bool{}
	for _, entry := range entries {
		titles[entry.Title] = true
	}
	if len(titles) == 0 {
		return false, "no vault page stamps " + first8(sessionID)
	}
	if len(titles) != 1 {
		return false, itoa(len(titles)) + " vault pages stamp " + first8(sessionID)
	}
	entry := entries[0]
	if s.OwnTitles[entry.Title] {
		return true, "in this manager's subject: " + entry.Title
	}
	if len(entry.Goals) > 0 && entry.Goals[0] != "" {
		return false, "foreign-goal:" + entry.Goals[0]
	}
	return false, ownerUnknownReason
}

func (s *Scope) ownTierTarget(target string) bool {
	if strings.HasPrefix(target, "goal:") {
		name := target[len("goal:"):]
		return name != "" && containsString(s.SelfGoals, name)
	}
	if strings.HasPrefix(target, "topic:") {
		name := target[len("topic:"):]
		return name != "" && containsString(s.SelfTopics, name)
	}
	return false
}

// KeeperOf returns (tier, ownership) for the row — the nearest live manager, or ("", nil).
func (s *Scope) KeeperOf(
	ctx context.Context,
	probes pkg.OwnershipProbes,
	sessionID string,
	now time.Time,
) (string, *pkg.Ownership) {
	entry := s.attributed(sessionID)
	if entry == nil {
		return "", nil
	}
	key := entry.Root + "\x00" + strings.Join(entry.Goals, "\x00")
	if len(entry.Goals) == 0 {
		key += "\x00" + entry.Title
	}
	s.keepersMu.Lock()
	cached, ok := s.keepers[key]
	s.keepersMu.Unlock()
	if ok && now.Before(cached.expires) {
		return cached.tier, cached.own
	}
	answerTier, varOwn := "fleet", (*pkg.Ownership)(nil)
	answered := false
	roots := s.keeperRoots(entry)
	for _, root := range roots {
		tier, own, _ := pkg.KeeperDetail(ctx, probes, root, entry.Goals, nil, s.goalFolder(root), "")
		if tier != "fleet" {
			answerTier, varOwn, answered = tier, own, true
			break
		}
	}
	triedTopic := false
	if !answered {
		for _, root := range roots {
			topics := s.taskTopics(root, entry)
			if len(topics) == 0 {
				continue
			}
			triedTopic = true
			tier, own, _ := pkg.KeeperDetail(ctx, probes, root, nil, topics, "", "")
			if tier != "fleet" {
				answerTier, varOwn = tier, own
				break
			}
		}
	}
	if len(entry.Goals) == 0 && !triedTopic {
		return "", nil
	}
	s.keepersMu.Lock()
	if s.keepers == nil {
		s.keepers = map[string]keeperAnswer{}
	}
	s.keepers[key] = keeperAnswer{expires: now.Add(keeperTTL), tier: answerTier, own: varOwn}
	s.keepersMu.Unlock()
	return answerTier, varOwn
}

func (s *Scope) keeperRoots(entry *Entry) []string {
	roots := []string{}
	if entry.Root != "" {
		roots = append(roots, entry.Root)
	}
	for _, goal := range entry.Goals {
		homes := append([]string{}, s.GoalHomes[strings.ToLower(goal)]...)
		sort.Strings(homes)
		for _, root := range homes {
			if !containsString(roots, root) {
				roots = append(roots, root)
			}
		}
	}
	if len(roots) == 0 {
		return append([]string{}, s.Roots...)
	}
	return roots
}

func (s *Scope) goalFolder(root string) string {
	folders := s.GoalFolders[root]
	if len(folders) == 1 {
		return folders[0]
	}
	return ""
}

func (s *Scope) taskTopics(root string, entry *Entry) []string {
	topic, why := ownership.DeclaringTopic(root, entry.Title, "")
	if why != "" || topic == "" {
		return nil
	}
	return []string{topic}
}

// VaultAPI is the vault-api surface the scope reads through: task, goal and
// topic rows, and a goal or topic page's body and declared members.
// HTTPVaultAPIClient satisfies it.
type VaultAPI interface {
	ListFields(ctx context.Context, kind string, fields []string) ([]pkg.VaultAPIRow, error)
	Page(ctx context.Context, kind, id, vault string) (pkg.VaultAPIPage, error)
}

// LoadOptions carries the overrides a fixture or caller may supply to Load.
// VaultAPI and Vaults default to the local index when nil.
type LoadOptions struct {
	Probes     pkg.OwnershipProbes
	Ownership  *pkg.Ownership
	VaultsRoot string
	VaultAPI   VaultAPI
	Vaults     pkg.VaultLister
}

// Load builds the Scope for selfID, or one whose Reason says why it could not.
//
//nolint:gocognit,gocyclo,nestif,funlen,maintidx // faithful port of Python load(): one linear vault-walk pipeline
func Load(ctx context.Context, selfID string, vaultPaths []string, opts LoadOptions) *Scope {
	empty := func(reason string) *Scope {
		return &Scope{
			Sessions: map[string][]Entry{}, Goals: map[string]map[string]bool{}, OwnTitles: map[string]bool{},
			Reason: reason, Managers: map[string][]string{}, GoalFolders: map[string][]string{},
			GoalHomes: map[string][]string{},
		}
	}
	if selfID == "" {
		return empty(noSelfReason)
	}
	client := opts.VaultAPI
	if client == nil {
		client = pkg.VaultAPIClientFromEnv(pkg.VaultAPIURL())
	}
	lister := opts.Vaults
	if lister == nil {
		lister = pkg.NewVaultAPILister(pkg.VaultAPIClientFromEnv(pkg.VaultAPIURL()))
	}
	targets, reason := resolveVaults(ctx, lister, vaultPaths, opts.VaultsRoot)
	if reason != "" {
		return empty(reason)
	}
	taskPages, goalPages, topicPages, loadReason := loadScopeRows(ctx, client, targets)
	if loadReason != "" {
		return empty(loadReason)
	}
	if ctx.Err() != nil {
		return empty("vault walk cancelled: " + ctx.Err().Error())
	}
	if len(taskPages) == 0 && len(goalPages) == 0 && len(topicPages) == 0 {
		return empty(noPagesReason)
	}
	rootSet := map[string]bool{}
	for _, target := range targets {
		rootSet[target.Path] = true
	}
	roots := sortedKeys(rootSet)

	sessions := map[string][]Entry{}
	goals := map[string]map[string]bool{}
	managers := map[string][]string{}
	declaring := map[string]map[string]bool{}
	goalHomes := map[string][]string{}
	goalFolders := map[string]map[string]bool{}
	topics := map[string]map[string]bool{}
	topicManagers := map[string][]string{}

	stamp := func(sessionID string, entry Entry) {
		bucket := sessions[sessionID]
		for _, other := range bucket {
			if other.Title == entry.Title {
				return
			}
		}
		sessions[sessionID] = append(bucket, entry)
	}
	for _, page := range taskPages {
		title := stemFromPath(page.row.Path)
		declared := goalsdeclaration.GoalNamesFromEntries(page.row.Goals)
		entry := Entry{Title: title, Kind: "task", Goals: declared, Root: page.rootPath}
		for _, goal := range declared {
			if declaring[goal] == nil {
				declaring[goal] = map[string]bool{}
			}
			declaring[goal][title] = true
		}
		if sessionID := strings.TrimSpace(page.row.SessionID); sessionID != "" {
			stamp(sessionID, entry)
		}
		for _, sessionID := range page.row.MetricsSessions {
			stamp(sessionID, entry)
		}
	}
	for _, page := range goalPages {
		title := stemFromPath(page.row.Path)
		if goals[title] == nil {
			goals[title] = map[string]bool{}
		}
		for _, link := range taskLinks(page.body) {
			goals[title][link] = true
		}
		folder := filepath.Join(page.rootPath, filepath.FromSlash(filepath.Dir(page.row.Path)))
		home := filepath.Dir(folder)
		lower := strings.ToLower(title)
		if !containsString(goalHomes[lower], home) {
			goalHomes[lower] = append(goalHomes[lower], home)
		}
		if goalFolders[home] == nil {
			goalFolders[home] = map[string]bool{}
		}
		goalFolders[home][filepath.Base(folder)] = true
		if sessionID := strings.TrimSpace(page.row.SessionID); sessionID != "" {
			managers[sessionID] = append(managers[sessionID], title)
		}
	}
	for _, page := range topicPages {
		title := stemFromPath(page.row.Path)
		if topics[title] == nil {
			topics[title] = map[string]bool{}
		}
		for _, goal := range page.members {
			topics[title][goal] = true
		}
		if sessionID := strings.TrimSpace(page.row.SessionID); sessionID != "" {
			topicManagers[sessionID] = append(topicManagers[sessionID], title)
		}
	}

	ownTitles := map[string]bool{}
	selfGoals := []string{}
	selfTopics := []string{}
	why := ""
	manager := false
	fleetScope := false
	var resolvedOwnership *pkg.Ownership
	probes := opts.Probes
	if _, ok := managers[selfID]; ok {
		stamped := sortedKeys(stringSet(managers[selfID]))
		own := opts.Ownership
		if own == nil {
			o := pkg.OfSession(ctx, probes, selfID, "", "goal")
			own = &o
		}
		resolvedOwnership = own
		if own.Verdict == pkg.OwnershipNotOwner {
			why = "session " + first8(selfID) + " is stamped as the manager of " +
				strings.Join(stamped, ", ") + " but is not an owner (" + own.Reason + ")"
		} else {
			selfGoals, manager = stamped, true
		}
	} else if _, ok := topicManagers[selfID]; ok {
		stampedTopics := sortedKeys(stringSet(topicManagers[selfID]))
		own := opts.Ownership
		if own == nil {
			o := pkg.OfSession(ctx, probes, selfID, "", "goal")
			own = &o
		}
		resolvedOwnership = own
		if own.Verdict == pkg.OwnershipNotOwner {
			why = "session " + first8(selfID) + " is stamped as the manager of topic " +
				strings.Join(stampedTopics, ", ") + " but is not an owner (" + own.Reason + ")"
		} else {
			selfTopics = stampedTopics
			canon := map[string]string{}
			for title := range goals {
				canon[strings.ToLower(title)] = title
			}
			joined := map[string]bool{}
			for _, topic := range stampedTopics {
				for goal := range topics[topic] {
					if canonical, ok := canon[strings.ToLower(goal)]; ok {
						joined[canonical] = true
					} else {
						joined[goal] = true
					}
				}
			}
			selfGoals = sortedKeys(joined)
			manager = true
		}
	} else if selfID != "" && selfID == fleetManagerSID() {
		selfGoals = sortedGoalKeys(goals)
		manager = true
		fleetScope = true
	} else {
		entries := sessions[selfID]
		titles := map[string]bool{}
		for _, entry := range entries {
			titles[entry.Title] = true
		}
		if len(titles) != 1 {
			if len(titles) > 0 {
				why = "session " + first8(selfID) + " is stamped on " + itoa(len(titles)) + " pages"
			} else {
				why = "session " + first8(selfID) + " is stamped on no task or goal page"
			}
		} else if entries[0].Kind == "goal" {
			selfGoals = []string{entries[0].Title}
		} else {
			ownTitles[entries[0].Title] = true
			selfGoals = append([]string{}, entries[0].Goals...)
		}
	}
	if why == "" {
		for topic := range selfTopics {
			ownTitles[selfTopics[topic]] = true
		}
		for _, goal := range selfGoals {
			ownTitles[goal] = true
			for task := range goals[goal] {
				ownTitles[task] = true
			}
			for task := range declaring[goal] {
				ownTitles[task] = true
			}
		}
		if len(ownTitles) == 0 {
			subject := "a page"
			if len(selfGoals) > 0 {
				subject = selfGoals[0]
			}
			why = "session " + first8(selfID) + " resolves to " + subject + " with no tasks"
		}
	}
	folders := map[string][]string{}
	for root, names := range goalFolders {
		folders[root] = sortedKeys(names)
	}
	return &Scope{
		Sessions: sessions, Goals: goals, OwnTitles: ownTitles, SelfGoals: selfGoals,
		SelfTopics: selfTopics, Reason: why, ManagerScope: manager, IsFleetManager: fleetScope,
		Managers: managers, Roots: roots, GoalFolders: folders, GoalHomes: goalHomes,
		SelfOwnership: resolvedOwnership, declaring: declaring,
	}
}

// vaultTarget is one vault the scope reads: its registered name and root path.
type vaultTarget struct {
	Name      string
	Path      string
	TasksDir  string
	GoalsDir  string
	TopicsDir string
	// Probed is true when the vault name is a directory basename guessed by the
	// vaults-root fallback rather than the registered name vault-api rows carry.
	Probed bool
}

// scopeRow is one task, goal or topic row with the vault root it lives in and,
// for a goal or topic, the page content the scan needs.
type scopeRow struct {
	row      pkg.VaultAPIRow
	rootPath string
	body     string
	members  []string
}

var (
	scopeTaskFields  = []string{"id", "title", "path", "vault", "status", "claude_session_id", "metrics_sessions", "goals"}
	scopeGoalFields  = []string{"id", "title", "path", "vault", "claude_session_id"}
	scopeTopicFields = []string{"id", "title", "path", "vault", "claude_session_id"}
)

// resolveVaults returns the vaults the scope scans: the explicit paths (each
// resolved to its configured vault), or every configured vault. When the vault
// list cannot be read it falls back to probing vaultsRoot for vault folders.
func resolveVaults(
	ctx context.Context,
	lister pkg.VaultLister,
	explicit []string,
	vaultsRoot string,
) ([]vaultTarget, string) {
	if len(explicit) > 0 {
		out := make([]vaultTarget, 0, len(explicit))
		seen := map[string]bool{}
		for _, root := range explicit {
			root = expandUser(root)
			if info, err := os.Stat(root); err != nil || !info.IsDir() {
				return nil, "vault path does not exist: " + root
			}
			real := realPath(root)
			if seen[real] {
				continue
			}
			seen[real] = true
			vaultConfig, err := pkg.VaultForPath(ctx, lister, root)
			if err != nil {
				return nil, err.Error()
			}
			out = append(out, vaultTarget{
				Name: vaultConfig.Name, Path: root,
				TasksDir: vaultConfig.TasksDir, GoalsDir: vaultConfig.GoalsDir,
				TopicsDir: vaultConfig.TopicsDir,
			})
		}
		return out, ""
	}
	if ctx.Err() != nil {
		return nil, "vault walk cancelled: " + ctx.Err().Error()
	}
	if lister == nil {
		return probeRoot("vault list unavailable", vaultsRoot)
	}
	vaults, err := lister.List(ctx)
	if err != nil {
		if ctx.Err() != nil {
			return nil, "vault walk cancelled: " + ctx.Err().Error()
		}
		return probeRoot("vault list failed: "+err.Error(), vaultsRoot)
	}
	out := []vaultTarget{}
	seen := map[string]bool{}
	for _, vault := range vaults {
		path := expandUser(vault.Path)
		if path == "" {
			continue
		}
		if info, statErr := os.Stat(path); statErr != nil || !info.IsDir() {
			continue
		}
		real := realPath(path)
		if seen[real] {
			continue
		}
		seen[real] = true
		out = append(out, vaultTarget{
			Name: vault.Name, Path: path,
			TasksDir: vault.TasksDir, GoalsDir: vault.GoalsDir, TopicsDir: vault.TopicsDir,
		})
	}
	if len(out) == 0 {
		return probeRoot("no configured vault is readable", vaultsRoot)
	}
	return out, ""
}

func probeRoot(reason, vaultsRoot string) ([]vaultTarget, string) {
	if vaultsRoot == "" {
		vaultsRoot = os.Getenv("SUPERVISOR_VAULTS_ROOT")
	}
	if vaultsRoot == "" {
		vaultsRoot = expandUser("~/Documents/Obsidian")
	}
	entries, err := os.ReadDir(vaultsRoot)
	names := []string{}
	if err == nil {
		for _, entry := range entries {
			names = append(names, entry.Name())
		}
	}
	sort.Strings(names)
	out := []vaultTarget{}
	for _, name := range names {
		path := filepath.Join(vaultsRoot, name)                              //nolint:gosec // G703: operator-configured vaults root
		if info, statErr := os.Stat(path); statErr != nil || !info.IsDir() { //nolint:gosec // G703: operator-configured vaults root
			continue
		}
		if hasAnyProbeDir(path) {
			out = append(out, vaultTarget{Name: name, Path: path, Probed: true})
		}
	}
	if len(out) == 0 {
		return nil, reason
	}
	return out, ""
}

func hasAnyProbeDir(root string) bool {
	for _, dirs := range [][]string{probeTasks, probeGoals, probeTopics} {
		for _, name := range dirs {
			if info, err := os.Stat(filepath.Join(root, name)); err == nil && info.IsDir() {
				return true
			}
		}
	}
	return false
}

// dirsFor returns the folder names a kind's pages live under for one vault:
// the configured folder plus the probe names.
func dirsFor(target vaultTarget, kind string) []string {
	names := []string{}
	switch kind {
	case "task":
		names = append(names, probeTasks...)
		if rel := configuredDirRel(target.Path, target.TasksDir); rel != "" {
			names = append(names, rel)
		}
	case "goal":
		names = append(names, probeGoals...)
		if rel := configuredDirRel(target.Path, target.GoalsDir); rel != "" {
			names = append(names, rel)
		}
	case "topic":
		names = append(names, probeTopics...)
		if rel := configuredDirRel(target.Path, target.TopicsDir); rel != "" {
			names = append(names, rel)
		}
	}
	return names
}

// configuredDirRel returns a configured folder as the vault-relative slash path
// rows carry: a nested value keeps its full path, and an absolute path under
// the vault root is rebased onto it.
func configuredDirRel(vaultRoot, dir string) string {
	if strings.TrimSpace(dir) == "" {
		return ""
	}
	if filepath.IsAbs(dir) {
		if rel, err := filepath.Rel(vaultRoot, dir); err == nil {
			dir = rel
		}
	}
	return filepath.ToSlash(filepath.Clean(dir))
}

// rowsInDirs returns the rows of one vault under the allowed folders, sorted by
// path so the scan is deterministic. A probed target's name is only a directory
// basename, so a row whose vault name no target owns matches by its page
// existing under the probed root.
func rowsInDirs(
	rows []pkg.VaultAPIRow,
	target vaultTarget,
	known map[string]bool,
	dirs []string,
) []pkg.VaultAPIRow {
	allowed := map[string]bool{}
	for _, dir := range dirs {
		allowed[dir] = true
	}
	out := []pkg.VaultAPIRow{}
	for _, row := range rows {
		dir := filepath.ToSlash(filepath.Clean(filepath.Dir(filepath.FromSlash(row.Path))))
		if !allowed[dir] {
			continue
		}
		if row.Vault != target.Name {
			if !target.Probed || known[row.Vault] {
				continue
			}
			if _, statErr := os.Stat(filepath.Join(target.Path, filepath.FromSlash(row.Path))); statErr != nil {
				continue
			}
		}
		out = append(out, row)
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Path < out[j].Path })
	return out
}

// loadScopeRows reads the task, goal and topic rows for the vaults, plus each
// goal page's body and each topic page's declared members, through vault-api.
// A vault-api failure returns a reason — never an empty page set.
func loadScopeRows(
	ctx context.Context,
	client VaultAPI,
	targets []vaultTarget,
) ([]scopeRow, []scopeRow, []scopeRow, string) {
	if client == nil {
		return nil, nil, nil, "vault-api client unavailable"
	}
	taskRows, err := client.ListFields(ctx, "task", scopeTaskFields)
	if err != nil {
		return nil, nil, nil, "vault-api list task failed: " + err.Error()
	}
	goalRows, err := client.ListFields(ctx, "goal", scopeGoalFields)
	if err != nil {
		return nil, nil, nil, "vault-api list goal failed: " + err.Error()
	}
	topicRows, err := client.ListFields(ctx, "topic", scopeTopicFields)
	if err != nil {
		return nil, nil, nil, "vault-api list topic failed: " + err.Error()
	}
	var tasks, goals, topics []scopeRow
	known := map[string]bool{}
	for _, target := range targets {
		if !target.Probed {
			known[target.Name] = true
		}
	}
	for _, target := range targets {
		for _, row := range rowsInDirs(taskRows, target, known, dirsFor(target, "task")) {
			tasks = append(tasks, scopeRow{row: row, rootPath: target.Path})
		}
		for _, row := range rowsInDirs(goalRows, target, known, dirsFor(target, "goal")) {
			page, pageErr := client.Page(ctx, "goal", row.ID, pageVaultName(row, target))
			if pageErr != nil {
				return nil, nil, nil, "vault-api goal page failed: " + pageErr.Error()
			}
			goals = append(goals, scopeRow{row: row, rootPath: target.Path, body: page.Body})
		}
		for _, row := range rowsInDirs(topicRows, target, known, dirsFor(target, "topic")) {
			page, pageErr := client.Page(ctx, "topic", row.ID, pageVaultName(row, target))
			if pageErr != nil {
				return nil, nil, nil, "vault-api topic page failed: " + pageErr.Error()
			}
			topics = append(topics, scopeRow{row: row, rootPath: target.Path, members: page.Members})
		}
	}
	return tasks, goals, topics, ""
}

// pageVaultName is the vault name a page read names: the row's own registered
// vault name, else the target's guessed name for a probed vault.
func pageVaultName(row pkg.VaultAPIRow, target vaultTarget) string {
	if row.Vault != "" {
		return row.Vault
	}
	return target.Name
}

// stemFromPath is the page title a vault-api row's path names.
func stemFromPath(path string) string {
	base := filepath.Base(filepath.FromSlash(path))
	return strings.TrimSuffix(base, ".md")
}

func taskLinks(text string) []string {
	match := tasksHeading.FindStringIndex(text)
	if match == nil {
		return nil
	}
	rest := text[match[1]:]
	if nxt := nextHeading.FindStringIndex(rest); nxt != nil {
		rest = rest[:nxt[0]]
	}
	out := []string{}
	for _, line := range splitLines(rest) {
		if !strings.HasPrefix(strings.TrimLeft(line, " \t"), "-") {
			continue
		}
		links := wikilink.FindAllStringSubmatch(line, -1)
		if len(links) > 0 {
			out = append(out, strings.TrimSpace(links[0][1]))
		}
	}
	return out
}

func fleetManagerSID() string {
	directory := expandUser(firstNonEmpty(
		os.Getenv("SUPERVISOR_WORKER_MANAGER_DIR"),
		os.Getenv("WORKER_MANAGER_STATE_DIR"),
		"~/.claude/state/worker-manager",
	))
	entries, err := os.ReadDir(directory)
	if err != nil {
		return ""
	}
	names := []string{}
	for _, entry := range entries {
		names = append(names, entry.Name())
	}
	sort.Strings(names)
	bestSID, bestAt := "", ""
	for _, name := range names {
		if !strings.HasSuffix(name, ".json") {
			continue
		}
		data, readErr := os.ReadFile(filepath.Join(directory, name)) //nolint:gosec // G703: operator state dir entry
		if readErr != nil {
			continue
		}
		var record map[string]any
		if json.Unmarshal(data, &record) != nil || record == nil {
			continue
		}
		if branch, _ := record["branch"].(string); branch != fleetBranch {
			continue
		}
		at := stringField(record, "resolved_at")
		if at >= bestAt {
			bestSID, bestAt = strings.TrimSuffix(name, ".json"), at
		}
	}
	return bestSID
}

func expandUser(path string) string {
	if path == "~" || strings.HasPrefix(path, "~/") {
		if home, err := os.UserHomeDir(); err == nil && home != "" {
			return home + path[1:]
		}
	}
	return path
}

func realPath(path string) string {
	if real, err := filepath.EvalSymlinks(path); err == nil {
		return real
	}
	if abs, err := filepath.Abs(path); err == nil {
		return abs
	}
	return path
}

func splitLines(text string) []string {
	if text == "" {
		return nil
	}
	return strings.Split(strings.TrimSuffix(text, "\n"), "\n")
}

func stringField(record map[string]any, key string) string {
	value, _ := record[key].(string)
	return value
}

func stringSet(values []string) map[string]bool {
	out := map[string]bool{}
	for _, value := range values {
		out[value] = true
	}
	return out
}

func sortedGoalKeys(set map[string]map[string]bool) []string {
	out := make([]string, 0, len(set))
	for key := range set {
		out = append(out, key)
	}
	sort.Strings(out)
	return out
}

func sortedKeys(set map[string]bool) []string {
	out := make([]string, 0, len(set))
	for key := range set {
		out = append(out, key)
	}
	sort.Strings(out)
	return out
}

func containsString(list []string, value string) bool {
	for _, item := range list {
		if item == value {
			return true
		}
	}
	return false
}

func firstNonEmpty(values ...string) string {
	for _, value := range values {
		if value != "" {
			return value
		}
	}
	return ""
}

func first8(value string) string {
	if len(value) <= 8 {
		return value
	}
	return value[:8]
}

func itoa(value int) string {
	if value == 0 {
		return "0"
	}
	negative := value < 0
	if negative {
		value = -value
	}
	digits := []byte{}
	for value > 0 {
		digits = append([]byte{byte('0' + value%10)}, digits...)
		value /= 10
	}
	if negative {
		return "-" + string(digits)
	}
	return string(digits)
}
