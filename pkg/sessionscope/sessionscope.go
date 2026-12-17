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
	"errors"
	"io"
	"io/fs"
	"os"
	"os/exec"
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
	taskHeadBytes      = 1200
	keeperTTL          = 60 * time.Second
	vaultCLITimeout    = 10 * time.Second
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

	uuidPattern  = `[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}`
	claudeStamp  = regexp.MustCompile(`(?m)^claude_session_id:\s*["']?(` + uuidPattern + `)`)
	sessionEntry = regexp.MustCompile(`(?m)^\s*-\s+session_id:\s*["']?(` + uuidPattern + `)`)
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

// LoadOptions carries the overrides a fixture or caller may supply to Load.
type LoadOptions struct {
	Probes     pkg.OwnershipProbes
	Ownership  *pkg.Ownership
	VaultsRoot string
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
	dirs, reason := vaultDirs(ctx, vaultPaths, opts.VaultsRoot)
	if reason != "" {
		return empty(reason)
	}
	taskPages, goalPages, topicPages := walk(ctx, dirs)
	if ctx.Err() != nil {
		return empty("vault walk cancelled: " + ctx.Err().Error())
	}
	if len(taskPages) == 0 && len(goalPages) == 0 && len(topicPages) == 0 {
		return empty(noPagesReason)
	}
	rootSet := map[string]bool{}
	for _, triple := range dirs {
		for _, list := range [][]string{triple.tasks, triple.goals, triple.topics} {
			for _, d := range list {
				rootSet[filepath.Dir(d)] = true
			}
		}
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
		front := frontmatter(page.text)
		if front == "" {
			continue
		}
		title := strings.TrimSuffix(filepath.Base(page.path), filepath.Ext(page.path))
		declared := goalsdeclaration.GoalNames(front)
		entry := Entry{Title: title, Kind: "task", Goals: declared, Root: filepath.Dir(filepath.Dir(page.path))}
		for _, goal := range declared {
			if declaring[goal] == nil {
				declaring[goal] = map[string]bool{}
			}
			declaring[goal][title] = true
		}
		if match := claudeStamp.FindStringSubmatch(front); match != nil {
			stamp(match[1], entry)
		}
		for _, match := range sessionEntry.FindAllStringSubmatch(front, -1) {
			stamp(match[1], entry)
		}
	}
	for _, page := range goalPages {
		title := strings.TrimSuffix(filepath.Base(page.path), filepath.Ext(page.path))
		if goals[title] == nil {
			goals[title] = map[string]bool{}
		}
		for _, link := range taskLinks(page.text) {
			goals[title][link] = true
		}
		folder := filepath.Dir(page.path)
		home := filepath.Dir(folder)
		lower := strings.ToLower(title)
		if !containsString(goalHomes[lower], home) {
			goalHomes[lower] = append(goalHomes[lower], home)
		}
		if goalFolders[home] == nil {
			goalFolders[home] = map[string]bool{}
		}
		goalFolders[home][filepath.Base(folder)] = true
		front := frontmatter(page.text)
		if front != "" {
			if match := claudeStamp.FindStringSubmatch(front); match != nil {
				managers[match[1]] = append(managers[match[1]], title)
			}
		}
	}
	for _, page := range topicPages {
		title := strings.TrimSuffix(filepath.Base(page.path), filepath.Ext(page.path))
		if topics[title] == nil {
			topics[title] = map[string]bool{}
		}
		for _, goal := range declaredGoals(page.text) {
			topics[title][goal] = true
		}
		front := frontmatter(page.text)
		if front != "" {
			if match := claudeStamp.FindStringSubmatch(front); match != nil {
				topicManagers[match[1]] = append(topicManagers[match[1]], title)
			}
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

type vaultDirsTriple struct {
	tasks, goals, topics []string
}

//nolint:gocognit // faithful port of Python _vault_dirs()
func vaultDirs(ctx context.Context, explicit []string, vaultsRoot string) ([]vaultDirsTriple, string) {
	if len(explicit) > 0 {
		out := make([]vaultDirsTriple, 0, len(explicit))
		for _, root := range explicit {
			root = expandUser(root)
			if info, err := os.Stat(root); err != nil || !info.IsDir() {
				return nil, "vault path does not exist: " + root
			}
			out = append(out, dirsUnder(root))
		}
		return out, ""
	}
	if ctx.Err() != nil {
		return nil, "vault walk cancelled: " + ctx.Err().Error()
	}
	runCtx, cancel := context.WithTimeout(ctx, vaultCLITimeout)
	defer cancel()
	command := exec.CommandContext(runCtx, "vault-cli", "--output", "json", "config", "list")
	output, err := command.Output()
	if err != nil {
		if ctx.Err() != nil {
			return nil, "vault walk cancelled: " + ctx.Err().Error()
		}
		if errors.Is(err, exec.ErrNotFound) || errors.Is(err, fs.ErrNotExist) {
			return probeRoot("vault-cli config list failed: FileNotFoundError", vaultsRoot)
		}
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) {
			return probeRoot("vault-cli config list exited "+itoa(exitErr.ExitCode()), vaultsRoot)
		}
		return probeRoot("vault-cli config list failed: SubprocessError", vaultsRoot)
	}
	var payload []map[string]any
	if err := json.Unmarshal(output, &payload); err != nil {
		var raw any
		if jsonErr := json.Unmarshal(output, &raw); jsonErr != nil {
			return probeRoot("vault-cli config list returned unparseable JSON", vaultsRoot)
		}
		return probeRoot("vault-cli config list returned something other than a list", vaultsRoot)
	}
	out := []vaultDirsTriple{}
	for _, vault := range payload {
		path := expandUser(stringField(vault, "path"))
		if path == "" {
			continue
		}
		if info, err := os.Stat(path); err != nil || !info.IsDir() {
			continue
		}
		var triple vaultDirsTriple
		if dir := stringField(vault, "tasks_dir"); dir != "" {
			triple.tasks = []string{filepath.Join(path, dir)}
		}
		if dir := stringField(vault, "goals_dir"); dir != "" {
			triple.goals = []string{filepath.Join(path, dir)}
		}
		if dir := stringField(vault, "topics_dir"); dir != "" {
			triple.topics = []string{filepath.Join(path, dir)}
		}
		triple.tasks = append(triple.tasks, probe(path, probeTasks)...)
		triple.goals = append(triple.goals, probe(path, probeGoals)...)
		triple.topics = append(triple.topics, probe(path, probeTopics)...)
		out = append(out, triple)
	}
	if len(out) == 0 {
		return probeRoot("no configured vault is readable", vaultsRoot)
	}
	return out, ""
}

func probeRoot(reason, vaultsRoot string) ([]vaultDirsTriple, string) {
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
	out := []vaultDirsTriple{}
	for _, name := range names {
		path := filepath.Join(vaultsRoot, name)                              //nolint:gosec // G703: operator-configured vaults root
		if info, statErr := os.Stat(path); statErr != nil || !info.IsDir() { //nolint:gosec // G703: operator-configured vaults root
			continue
		}
		triple := dirsUnder(path)
		if len(triple.tasks) > 0 || len(triple.goals) > 0 || len(triple.topics) > 0 {
			out = append(out, triple)
		}
	}
	if len(out) == 0 {
		return nil, reason
	}
	return out, ""
}

func dirsUnder(root string) vaultDirsTriple {
	return vaultDirsTriple{
		tasks: probe(root, probeTasks), goals: probe(root, probeGoals), topics: probe(root, probeTopics),
	}
}

func probe(root string, names []string) []string {
	out := []string{}
	for _, name := range names {
		path := filepath.Join(root, name)                           //nolint:gosec // G703: fixed probe folder names under the vault root
		if info, err := os.Stat(path); err == nil && info.IsDir() { //nolint:gosec // G703: fixed probe folder names
			out = append(out, path)
		}
	}
	return out
}

type page struct {
	path string
	text string
}

//nolint:gocognit // faithful port of Python _walk()
func walk(ctx context.Context, dirs []vaultDirsTriple) ([]page, []page, []page) {
	var tasks, goals, topics []page
	seen := map[string]bool{}
	for _, triple := range dirs {
		if ctx.Err() != nil {
			return nil, nil, nil
		}
		for _, directory := range triple.tasks {
			real := realPath(directory)
			if seen[real] {
				continue
			}
			seen[real] = true
			paths, _ := filepath.Glob(filepath.Join(directory, "*.md"))
			for _, path := range paths {
				if head, ok := readTask(path); ok {
					tasks = append(tasks, page{path: path, text: head})
				}
			}
		}
	}
	for _, leg := range []struct {
		dirs []string
		into *[]page
	}{{tripleGoals(dirs), &goals}, {tripleTopics(dirs), &topics}} {
		seen := map[string]bool{}
		for _, directory := range leg.dirs {
			if ctx.Err() != nil {
				return nil, nil, nil
			}
			real := realPath(directory)
			if seen[real] {
				continue
			}
			seen[real] = true
			paths, _ := filepath.Glob(filepath.Join(directory, "*.md"))
			for _, path := range paths {
				data, err := os.ReadFile(path) //nolint:gosec // G703: vault page matched by filepath.Glob
				if err != nil {
					continue
				}
				*leg.into = append(*leg.into, page{path: path, text: string(data)})
			}
		}
	}
	return tasks, goals, topics
}

func tripleGoals(dirs []vaultDirsTriple) []string {
	out := []string{}
	for _, triple := range dirs {
		out = append(out, triple.goals...)
	}
	return out
}

func tripleTopics(dirs []vaultDirsTriple) []string {
	out := []string{}
	for _, triple := range dirs {
		out = append(out, triple.topics...)
	}
	return out
}

func readTask(path string) (string, bool) {
	handle, err := os.Open(path) //nolint:gosec // G703: vault page matched by filepath.Glob
	if err != nil {
		return "", false
	}
	defer handle.Close()
	head := make([]byte, taskHeadBytes)
	n, _ := handle.Read(head)
	head = head[:n]
	if strings.HasPrefix(string(head), "---") && !strings.Contains(string(head)[3:], "\n---") {
		rest, _ := io.ReadAll(handle)
		head = append(head, rest...)
	}
	return string(head), true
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

func declaredGoals(text string) []string {
	out := []string{}
	for _, line := range ownership.GoalsSection(text) {
		trimmed := strings.TrimLeft(line, " \t")
		if !strings.HasPrefix(trimmed, "- ") && !strings.HasPrefix(trimmed, "* ") {
			continue
		}
		start := strings.Index(line, "[[")
		if start < 0 {
			continue
		}
		ends := []int{}
		for _, needle := range []string{"]]", "|", "#"} {
			if idx := strings.Index(line[start:], needle); idx >= 0 {
				ends = append(ends, start+idx)
			}
		}
		if len(ends) == 0 {
			continue
		}
		end := ends[0]
		for _, candidate := range ends[1:] {
			if candidate < end {
				end = candidate
			}
		}
		target := strings.TrimSpace(line[start+2 : end])
		if target != "" {
			out = append(out, target)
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
