// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package attentionaskpost

import (
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"

	"golang.org/x/text/cases"
)

// managerVerbs is the Python's `MANAGER_VERBS`.
var managerVerbs = []string{
	"open", "resume", "ready", "file", "repair",
	"create", "relay", "re-scope", "nudge", "abort", "flag", "clear", "retire",
	"disposition", "unlink", "add", "fix", "unpark", "split", "sync", "re-measure",
	"settle",
}

// managerVerbForms is the Python's `_VERB_FORMS`.
var managerVerbForms = map[string]string{
	"open":        `open(?:s|ed|ing)?`,
	"resume":      `resum(?:e|es|ed|ing)`,
	"ready":       `read(?:y|ies|ied|ying)`,
	"file":        `fil(?:e|es|ed|ing)`,
	"repair":      `repair(?:s|ed|ing)?`,
	"create":      `creat(?:e|es|ed|ing)`,
	"relay":       `relay(?:s|ed|ing)?`,
	"re-scope":    `re-?scop(?:e|es|ed|ing)`,
	"nudge":       `nudg(?:e|es|ed|ing)`,
	"abort":       `abort(?:s|ed|ing)?`,
	"flag":        `flag(?:s|ged|ging)?`,
	"clear":       `clear(?:s|ed|ing)?`,
	"retire":      `retir(?:e|es|ed|ing)`,
	"disposition": `disposition(?:s|ed|ing)?`,
	"unlink":      `unlink(?:s|ed|ing)?`,
	"add":         `add(?:s|ed|ing)?`,
	"fix":         `fix(?:es|ed|ing)?`,
	"unpark":      `unpark(?:s|ed|ing)?`,
	"split":       `split(?:s|ting)?`,
	"sync":        `sync(?:s|ed|ing)?`,
	"re-measure":  `re-?measur(?:e|es|ed|ing)`,
	"settle":      `settl(?:e|es|ed|ing)`,
}

// managerVerbGroupNames maps a hyphenated verb to its regex group name.
var managerVerbGroupNames = map[string]string{
	"re-scope":   "rescope",
	"re-measure": "remeasure",
}

// managerVerbGroupToVerb is the reverse map.
var managerVerbGroupToVerb = map[string]string{
	"rescope":   "re-scope",
	"remeasure": "re-measure",
}

// managerVerbRE is the Python's `_MANAGER_VERB_RE`, built from the verb list.
var managerVerbRE = buildManagerVerbRE()

func buildManagerVerbRE() *regexp.Regexp {
	parts := make([]string, 0, len(managerVerbs))
	for _, verb := range managerVerbs {
		group := verb
		if mapped, ok := managerVerbGroupNames[verb]; ok {
			group = mapped
		}
		form := managerVerbForms[verb]
		if form == "" {
			form = regexp.QuoteMeta(verb)
		}
		parts = append(parts, "(?P<"+group+">"+form+")")
	}
	return regexp.MustCompile(`(?i)\b(?:` + strings.Join(parts, "|") + `)\b`)
}

// managerObjectRE is the Python's `_MANAGER_OBJECT_RE`.
var managerObjectRE = regexp.MustCompile(`(?i)\b(?:row|task|page|box|goal)s?\b`)

// managerQuotedHeadRE is the Python's `_MANAGER_QUOTED_HEAD_RE`, applied with
// `re.match` (head-anchored).
var managerQuotedHeadRE = regexp.MustCompile(`^["'“”‘’][^"'“”‘’]`)

// properNounHeadRE is the Python's `_PROPER_NOUN_HEAD_RE`, applied with `re.match`
// (head-anchored).
var properNounHeadRE = regexp.MustCompile(`^[A-Z]`)

// headWordRE is the Python's `_HEAD_WORD_RE`.
var headWordRE = regexp.MustCompile(`[a-z][a-z'-]*`)

// leadingDecorationRE is the Python's `_LEADING_DECORATION_RE`.
// ⚠️ `_DECORATION_CHARS` includes U+00A0 (NBSP) beside the ASCII space.
var leadingDecorationRE = regexp.MustCompile(
	"^[ \t\u00a0\\-*•·>#`'\"]*(?:\\d+[.)]\\s*)?[ \t\u00a0\\-*•·>#`'\"]*",
)

// objectWindow is the Python's `OBJECT_WINDOW`.
const objectWindow = 40

var timeWords = wordSet("today tomorrow tonight yesterday now later soon " +
	"monday tuesday wednesday thursday friday saturday sunday week weekend month quarter year")
var questionWords = wordSet("question questions how what which whether who whom whose when where why")
var prepositionWords = wordSet("about above across after against along among around as at " +
	"before behind below beneath beside between beyond by down during except for from in inside " +
	"into like near of off on onto out outside over past since through throughout to toward " +
	"towards under underneath until up upon with within without")
var pronounWords = wordSet("i me my mine we us our ours you your yours he him his she her hers " +
	"it its they them their theirs this that these those something anything nothing everything " +
	"someone anyone nobody")

func wordSet(words string) map[string]bool {
	set := map[string]bool{}
	for _, word := range strings.Fields(words) {
		set[word] = true
	}
	return set
}

// nonObjectHead reports whether head names a TIME, introduces a QUESTION, or opens with a
// function word. Only the head's FIRST word decides.
func nonObjectHead(head string) bool {
	words := headWordRE.FindAllString(cases.Fold().String(head), -1)
	if len(words) == 0 {
		return false
	}
	first := strings.TrimSuffix(words[0], "'s")
	return timeWords[first] || questionWords[first] || prepositionWords[first] || pronounWords[first]
}

// LeadingManagerVerb returns (verb, rest, true) when label LEADS with a manager-owned verb.
func LeadingManagerVerb(label string) (string, string, bool) {
	text := leadingDecorationRE.ReplaceAllString(label, "")
	loc := managerVerbRE.FindStringSubmatchIndex(text)
	if loc == nil || loc[0] != 0 {
		return "", "", false
	}
	verb := ""
	for i, name := range managerVerbRE.SubexpNames() {
		if i == 0 || name == "" {
			continue
		}
		if loc[2*i] >= 0 && loc[2*i+1] >= 0 {
			verb = name
			if canonical, ok := managerVerbGroupToVerb[name]; ok {
				verb = canonical
			}
			break
		}
	}
	return verb, text[loc[1]:], true
}

// taskTitleTable is the per-root title cache: folded title -> title plus a
// first-word index (the Python's `_TASK_TITLE_INDEX`).
type taskTitleTable struct {
	titles  map[string]string
	byFirst map[string][]string
}

// taskTitleCache memoizes the table per Obsidian root — the Python's
// `_TASK_TITLES` per-process cache (a full vault walk is expensive per option).
var taskTitleCache sync.Map // root -> *taskTitleTable

// TaskPageTitles returns every vault's task page titles, casefolded -> title.
func TaskPageTitles() map[string]string {
	return taskTitleTableForRoot().titles
}

func taskTitleTableForRoot() *taskTitleTable {
	root := expandHome(envOr("OBSIDIAN_DIR", "~/Documents/Obsidian"))
	if cached, ok := taskTitleCache.Load(root); ok {
		return cached.(*taskTitleTable)
	}
	table := buildTaskPageTitles(root)
	taskTitleCache.Store(root, table)
	return table
}

func buildTaskPageTitles(root string) *taskTitleTable {
	table := &taskTitleTable{titles: map[string]string{}, byFirst: map[string][]string{}}
	entries, err := os.ReadDir(root)
	if err != nil {
		return table
	}
	names := make([]string, 0, len(entries))
	for _, entry := range entries {
		names = append(names, entry.Name())
	}
	sort.Strings(names)
	for _, name := range names {
		vault := filepath.Join(root, name)
		info, err := os.Stat(vault)
		if err != nil || !info.IsDir() {
			continue
		}
		for _, sub := range []string{"25 Tasks", "24 Tasks"} {
			dir := filepath.Join(vault, sub)
			din, err := os.Stat(dir)
			if err != nil || !din.IsDir() {
				continue
			}
			pages, err := filepath.Glob(filepath.Join(dir, "*.md"))
			if err != nil {
				continue
			}
			for _, page := range pages {
				title := strings.TrimSuffix(filepath.Base(page), ".md")
				folded := cases.Fold().String(title)
				table.titles[folded] = title
				first := folded
				if fields := strings.Fields(folded); len(fields) > 0 {
					first = fields[0]
				}
				table.byFirst[first] = append(table.byFirst[first], folded)
			}
		}
	}
	return table
}

// taskTitleAtHead reports whether head BEGINS with one of the vaults' task page titles.
func taskTitleAtHead(head string) bool {
	if head == "" {
		return false
	}
	folded := cases.Fold().String(head)
	fields := strings.Fields(folded)
	first := ""
	if len(fields) > 0 {
		first = fields[0]
	}
	for _, foldedTitle := range taskTitleTableForRoot().byFirst[first] {
		if strings.HasPrefix(folded, foldedTitle) {
			return true
		}
	}
	return false
}

// NamesManagerOwnedAction returns the manager-owned verb when label NAMES a
// manager-owned action, else "".
//
// ⚠️ Both halves are required — a leading verb AND a manager-owned object in the window
// that follows it.
func NamesManagerOwnedAction(label string, pageTitles []string) string {
	verb, rest, ok := LeadingManagerVerb(label)
	if !ok {
		return ""
	}
	window := rest
	if runes := []rune(window); len(runes) > objectWindow {
		window = string(runes[:objectWindow])
	}
	if managerObjectRE.MatchString(window) {
		return verb
	}
	head := strings.TrimSpace(window)
	for _, article := range []string{"the ", "a ", "an "} {
		if strings.HasPrefix(cases.Fold().String(head), article) {
			head = head[len(article):]
			break
		}
	}
	if managerQuotedHeadRE.MatchString(head) {
		return verb
	}
	foldedHead := cases.Fold().String(head)
	for _, title := range pageTitles {
		if title != "" && strings.HasPrefix(foldedHead, cases.Fold().String(title)) {
			return verb
		}
	}
	if nonObjectHead(head) {
		return ""
	}
	if properNounHeadRE.MatchString(head) {
		return verb
	}
	if taskTitleAtHead(head) {
		return verb
	}
	return ""
}
