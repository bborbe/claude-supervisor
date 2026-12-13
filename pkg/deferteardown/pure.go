// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

// Package deferteardown is the Go port of the defer leg.
package deferteardown

import (
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
)

// bareTimePattern matches a bare `HH:MM`, one- or two-digit hour.
var bareTimePattern = regexp.MustCompile(`^(\d{1,2}):(\d{2})$`)

// linkPattern matches a wikilink target.
var linkPattern = regexp.MustCompile(`\[\[([^\]]+)\]\]`)

// ResolveTime is `(value, "")` or `("", reason)`. Only a bare `HH:MM` is rewritten.
//
// ⚠️ **A time already past REFUSES rather than rolling to tomorrow.** A defer that quietly moves
// a day is the defect the message names: the operator asked for today, the tool silently booked
// tomorrow, and nothing in the output says so.
func ResolveTime(arg string, now time.Time) (string, string) {
	text := strings.TrimSpace(arg)
	match := bareTimePattern.FindStringSubmatch(text)
	if match == nil {
		return text, ""
	}
	hour, _ := strconv.Atoi(match[1])
	minute, _ := strconv.Atoi(match[2])
	instant := time.Date(now.Year(), now.Month(), now.Day(), hour, minute, 0, 0, now.Location())
	if !instant.After(now) {
		return "", text + " today (" + instant.Format("2006-01-02T15:04:05-07:00") + ") has already passed — " +
			"never rolled to tomorrow silently; pass a date or an ISO instant"
	}
	return instant.Format("2006-01-02T15:04:05-07:00"), ""
}

// SectionLinks is the wikilinks under `heading` up to the next heading of the same or a higher
// level.
//
// ⚠️ **The heading is matched by PREFIX, exactly as the defer step's `awk '/^# Tasks/'` matches
// it.** An exact match would read `# Tasks (open)` as no section at all, so the teardown would
// see zero workers on a tree the defer step had just walked — an under-close with no error.
func SectionLinks(body, heading string) []string {
	level := len(strings.SplitN(heading, " ", 2)[0])
	endPattern := regexp.MustCompile(`^#{1,` + strconv.Itoa(level) + `} `)
	var out []string
	on := false
	for _, line := range strings.Split(body, "\n") {
		if !on {
			if strings.HasPrefix(line, heading) {
				on = true
			}
			continue
		}
		if endPattern.MatchString(line) {
			break
		}
		for _, match := range linkPattern.FindAllStringSubmatch(line, -1) {
			out = append(out, strings.TrimSpace(match[1]))
		}
	}
	return out
}

// LivenessWord reads `liveness-oracle.py --check`'s verdict.
//
// ⚠️ **Only `LIVE` goes to stdout; `ABSENT`, `AMBIGUOUS` and `UNKNOWN` go to STDERR.** Reading
// stdout alone turns every dead session into `unknown` and blocks the whole tree — a silent
// no-teardown that looks like caution. The fallback to stderr is the whole point of this
// function.
//
// The second return is whether the answer is *known*: `LIVE` and `ABSENT` are verdicts, anything
// else is "could not tell", which the caller must not treat as alive or dead.
func LivenessWord(stdout, stderr string) (live, known bool) {
	text := strings.TrimSpace(stdout)
	if text == "" {
		text = strings.TrimSpace(stderr)
	}
	word := ""
	if fields := strings.Fields(text); len(fields) > 0 {
		word = fields[0]
	}
	switch word {
	case "LIVE":
		return true, true
	case "ABSENT":
		return false, true
	default:
		return false, false
	}
}

// CloseOrder is the bottom-up close order: workers first, then their goal manager, then the
// topic manager. Closing a manager before its workers would strand them.
var CloseOrder = map[string]int{"worker": 0, "goal-manager": 1, "topic-manager": 2}

// Row is one node of the tree to tear down.
type Row struct {
	Kind      string
	Page      string
	SessionID string
	// ParentGoals is the set of goal pages this row sits under.
	ParentGoals map[string]bool
}

// Plan is the close order over the rows not known to be idle, with the caller excluded.
//
// ⚠️ **A row is skipped only when liveness is KNOWN dead.** A `nil`/absent entry means "could not
// tell", which must not be read as alive — the caller would tear down a running session — nor as
// dead, which would leave it open. It is included, and the close itself decides.
//
// ⚠️ **The caller is never in the plan:** a session closing itself would kill the very process
// driving the teardown.
func Plan(rows []Row, live map[string]bool, caller string) []Row {
	todo := make([]Row, 0, len(rows))
	for _, row := range rows {
		if known, ok := live[row.SessionID]; ok && !known {
			continue
		}
		if row.SessionID == caller {
			continue
		}
		todo = append(todo, row)
	}
	sort.SliceStable(todo, func(i, j int) bool {
		return CloseOrder[todo[i].Kind] < CloseOrder[todo[j].Kind]
	})
	return todo
}

// Frontmatter is the page's top-level frontmatter keys and its body.
//
// ⚠️ **Only top-level keys count.** A line starting with a space, a tab or `-` is nested (a
// list item under a key, or an indented child), and reading it as a key would invent fields the
// page never declared. A page with no frontmatter returns an empty map and the whole text as its
// body — never an error, because a page without frontmatter is a page, not a failure.
//
// A nested line is **folded into its parent key's value** rather than dropped, so a list key
// reads as its items: `topics:` followed by `- '[[AI Character Studio]]'` gives
// `fm["topics"] == "[[AI Character Studio]]"`. Without the fold a list key reads as an empty
// string and the topic discovery that matches on `topics:` would never match anything.
func Frontmatter(text string) (map[string]string, string) {
	if !strings.HasPrefix(text, "---\n") {
		return map[string]string{}, text
	}
	end := strings.Index(text[4:], "\n---")
	if end < 0 {
		return map[string]string{}, text
	}
	end += 4
	fm := map[string]string{}
	current := ""
	for _, line := range strings.Split(text[4:end], "\n") {
		if strings.HasPrefix(line, " ") || strings.HasPrefix(line, "\t") || strings.HasPrefix(line, "-") {
			if current == "" {
				continue
			}
			item := strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(line), "-"))
			item = strings.Trim(item, `'"`)
			if item != "" {
				fm[current] = strings.TrimSpace(fm[current] + " " + item)
			}
			continue
		}
		key, value, found := strings.Cut(line, ":")
		if !found {
			continue
		}
		current = strings.TrimSpace(key)
		fm[current] = strings.Trim(strings.TrimSpace(value), `'"`)
	}
	return fm, text[end+4:]
}

// LinkTargets is the wikilink targets in a frontmatter value, trimmed.
func LinkTargets(value string) []string {
	var out []string
	for _, match := range linkPattern.FindAllStringSubmatch(value, -1) {
		out = append(out, strings.TrimSpace(match[1]))
	}
	return out
}

// NamesTopic reports whether a `topics:` value names the topic.
func NamesTopic(value, topic string) bool {
	for _, target := range LinkTargets(value) {
		if target == topic {
			return true
		}
	}
	return false
}

// SubjectDirs are the vault directories each subject kind lives in.
var SubjectDirs = map[string][]string{
	"goal":  {"24 Goals", "23 Goals", "goals"},
	"topic": {"23 Topics", "topics"},
	"task":  {"25 Tasks", "24 Tasks", "tasks"},
}

// FindPage is the page path for a subject, or "" when no directory holds it.
func FindPage(root, kind, name string, isFile func(string) bool) string {
	for _, dir := range SubjectDirs[kind] {
		path := root + "/" + dir + "/" + name + ".md"
		if isFile(path) {
			return path
		}
	}
	return ""
}

// Terminal are the statuses that end a row's life; a terminal page is never in the tree.
var Terminal = map[string]bool{"completed": true, "aborted": true}

// TreeNode is one non-terminal page that carries a session.
type TreeNode struct {
	Tier      string
	Page      string
	SessionID string
	// ParentGoals is a SET: a task listed under two goals has BOTH as parents, so a worker that
	// stays up blocks every goal manager above it, not only the first the walk reached.
	ParentGoals map[string]bool
}

// topicGoals is a topic's member subjects: the `## Goals` links plus every goal whose frontmatter
// `topics:` names the topic, each name once.
//
// The order is declared-first so a `## Goals` task link (a topic may name a task directly) keeps
// its place ahead of the frontmatter-only goals.
func topicGoals(
	name, body string,
	find func(kind, name string) string,
	readPage func(path string) (map[string]string, string),
	listPages func(kind string) []string,
) []string {
	declared := SectionLinks(body, "## Goals")
	seen := make(map[string]bool, len(declared))
	out := make([]string, 0, len(declared))
	for _, link := range declared {
		if seen[link] {
			continue
		}
		seen[link] = true
		out = append(out, link)
	}
	if listPages == nil {
		return out
	}
	for _, candidate := range listPages("goal") {
		if seen[candidate] {
			continue
		}
		path := find("goal", candidate)
		if path == "" {
			continue
		}
		fm, _ := readPage(path)
		if NamesTopic(fm["topics"], name) {
			seen[candidate] = true
			out = append(out, candidate)
		}
	}
	return out
}

// BuildTree is the subject's tree: every non-terminal page carrying a `claude_session_id`,
// deduped by session. Liveness is not read here.
//
// ⚠️ **A topic's goals are found two ways, and both are load-bearing.** The `## Goals` links are
// the declared membership; a goal whose frontmatter `topics:` names the topic is a member too,
// and it is exactly the case that goes unclosed when only the links are read — measured
// 2026-12-13, the VYRMA song goal kept a live manager working through a whole-topic park because
// it is tagged in frontmatter and never listed under `## Goals`. A goal found both ways is in the
// tree once. A nil listPages disables the frontmatter half.
func BuildTree(
	vaultRoot, branch, name string,
	find func(kind, name string) string,
	readPage func(path string) (map[string]string, string),
	listPages func(kind string) []string,
) []TreeNode {
	type raw struct {
		tier, page, sid, parent string
	}
	var rows []raw

	var add func(kind, page, tier, parent string) string
	add = func(kind, page, tier, parent string) string {
		path := find(kind, page)
		if path == "" {
			return ""
		}
		fm, body := readPage(path)
		sid := fm["claude_session_id"]
		if sid != "" && !Terminal[fm["status"]] {
			rows = append(rows, raw{tier: tier, page: page, sid: sid, parent: parent})
		}
		return body
	}
	goalTasks := func(goal, body string) {
		for _, task := range SectionLinks(body, "# Tasks") {
			add("task", task, "worker", goal)
		}
	}

	switch branch {
	case "task":
		add("task", name, "worker", "")
	case "goal":
		goalTasks(name, add("goal", name, "goal-manager", ""))
	case "topic":
		body := add("topic", name, "topic-manager", "")
		for _, link := range topicGoals(name, body, find, readPage, listPages) {
			if find("goal", link) != "" {
				goalTasks(link, add("goal", link, "goal-manager", ""))
			} else if find("task", link) != "" {
				add("task", link, "worker", "")
			}
		}
	}

	order := make([]string, 0, len(rows))
	first := map[string]raw{}
	parents := map[string]map[string]bool{}
	for _, row := range rows {
		if _, seen := first[row.sid]; !seen {
			first[row.sid] = row
			order = append(order, row.sid)
			parents[row.sid] = map[string]bool{}
		}
		if row.parent != "" {
			parents[row.sid][row.parent] = true
		}
	}
	out := make([]TreeNode, 0, len(order))
	for _, sid := range order {
		row := first[sid]
		out = append(out, TreeNode{
			Tier: row.tier, Page: row.page, SessionID: sid, ParentGoals: parents[sid],
		})
	}
	return out
}

// Closed are the verdicts that count as a successful close.
var Closed = map[string]bool{"closed": true, "would-close": true, "unanchored-closed": true}

// VerdictToken is the type of a teardown verdict constant, so a token is not a bare string a
// caller can typo.
type VerdictToken string

// KeptVerdict is a row left up on purpose: shared with a parent outside this park that is still
// active. It is not a failure, and it must not block the tiers above it.
const KeptVerdict VerdictToken = "kept"

// Settled are the verdicts that leave nothing blocking: a close, a would-close, or a deliberate
// keep.
func Settled(verdict string) bool {
	return Closed[verdict] || verdict == string(KeptVerdict)
}

// Result is one row of the teardown's report.
type Result struct {
	SessionID string
	Tier      string
	Page      string
	Verdict   string
	Detail    string
}

// Teardown runs the plan.
//
// ⚠️ **A goal manager with a worker that stayed up is `blocked-below`, and so is the topic
// manager when anything beneath it stayed up** — a tier that will not close blocks the tier
// above it. Reporting it as merely "not closed" would hide the reason and send the operator to
// the wrong session.
//
// ⚠️ **Unknown liveness is `liveness-unknown`, never a close attempt.** Closing on an unanswered
// oracle would tear down a session that may well be running.
func Teardown(
	rows []Row,
	live map[string]bool,
	caller string,
	keep map[string]bool,
	dryRun bool,
	closer func(sid string, dryRun bool) (string, string),
) []Result {
	results := make([]Result, 0, len(rows))
	upUnder := map[string]bool{}
	anyUp := false
	for _, row := range Plan(rows, live, caller) {
		// ⚠️ **A kept row is deliberately up and blocks nothing.** It is shared with a parent
		// outside this park that is still active, so closing it would stop another subject's
		// work; but its goal manager above it must still close, because the worker does not
		// depend on that manager. Counting it as `anyUp` would strand every tier above it.
		if keep[row.Page] {
			results = append(results, Result{
				SessionID: row.SessionID, Tier: row.Kind, Page: row.Page,
				Verdict: string(KeptVerdict), Detail: "kept — shared with another parent",
			})
			continue
		}
		if row.Kind == "goal-manager" && upUnder[row.Page] {
			results = append(results, Result{
				SessionID: row.SessionID, Tier: row.Kind, Page: row.Page,
				Verdict: "blocked-below", Detail: "a worker beneath it stayed up",
			})
			anyUp = true
			continue
		}
		if row.Kind == "topic-manager" && anyUp {
			results = append(results, Result{
				SessionID: row.SessionID, Tier: row.Kind, Page: row.Page,
				Verdict: "blocked-below", Detail: "a session beneath it stayed up",
			})
			anyUp = true
			continue
		}
		var verdict, detail string
		if _, known := live[row.SessionID]; !known {
			verdict, detail = "liveness-unknown",
				"the liveness oracle could not answer — not closed"
		} else {
			verdict, detail = closer(row.SessionID, dryRun)
		}
		results = append(results, Result{
			SessionID: row.SessionID, Tier: row.Kind, Page: row.Page,
			Verdict: verdict, Detail: detail,
		})
		if !Closed[verdict] {
			anyUp = true
			if row.Kind == "worker" {
				for parent := range row.ParentGoals {
					upUnder[parent] = true
				}
			}
		}
	}
	return results
}

// ClassifyClose is the verdict and detail for one `close-worker.py` run.
//
// ⚠️ **`unanchored-closed` is its own verdict even on exit 0.** A close that succeeded without a
// task anchor is not the same event as an ordinary close, and folding it into `closed` would hide
// the fact that the session had no row to tick.
//
// ⚠️ **The detail is the FIRST line, and the fallback runs stdout → stderr.** A close that
// reports only on stderr would otherwise render an empty detail, which reads as a silent success.
func ClassifyClose(stdout, stderr string, exitCode int, dryRun bool) (verdict, detail string) {
	text := strings.TrimSpace(stdout)
	if text == "" {
		text = strings.TrimSpace(stderr)
	}
	first := ""
	if text != "" {
		first = strings.SplitN(text, "\n", 2)[0]
	}
	if exitCode == 0 {
		if strings.HasPrefix(first, "unanchored-closed") {
			return "unanchored-closed", first
		}
		if dryRun {
			return "would-close", first
		}
		return "closed", first
	}
	if first == "" {
		return "error", first
	}
	return strings.Fields(first)[0], first
}

// ManagerDirEnv overrides where manager registrations live.
const ManagerDirEnv = "SUPERVISOR_MANAGER_DIR"

// ResolveSubject is `(branch, name, source)` or nil.
//
// ⚠️ **A manager registration wins over the vault scan**, and the scan runs only over the TASK
// directories: a goal or topic page carrying the session id is not the subject the session
// *owns*, it is a page it happened to write.
//
// ⚠️ **Two hits is nil, not the first.** Two anchored tasks means the session owns two subjects,
// and guessing one would tear down the wrong tree.
func ResolveSubject(
	sessionID, vaultRoot string,
	readRegistration func(sessionID string) map[string]any,
	listTasks func(dir string) []string,
	readPage func(path string) (map[string]string, string),
) []string {
	if readRegistration != nil {
		if rec := readRegistration(sessionID); rec != nil {
			branch, _ := rec["branch"].(string)
			subject, _ := rec["subject"].(string)
			if subject != "" && (branch == "topic" || branch == "goal" || branch == "task") {
				return []string{branch, subject, "manager registration"}
			}
		}
	}
	var hits []string
	for _, dir := range SubjectDirs["task"] {
		for _, file := range listTasks(vaultRoot + "/" + dir) {
			if !strings.HasSuffix(file, ".md") {
				continue
			}
			fm, _ := readPage(vaultRoot + "/" + dir + "/" + file)
			if fm["claude_session_id"] == sessionID && !Terminal[fm["status"]] {
				hits = append(hits, strings.TrimSuffix(file, ".md"))
			}
		}
	}
	if len(hits) == 1 {
		return []string{"task", hits[0], "anchored task"}
	}
	return nil
}

// IsLive is the liveness oracle's verdict: `(live, answered)`.
//
// ⚠️ **`answered == false` is never folded into `false`.** An unreadable session may be running,
// and skipping it as idle would close the manager above it — so the caller must see the
// difference between "dead" and "could not tell".
func IsLive(run func(sessionID string) (stdout, stderr string, err error), sessionID string) (bool, bool) {
	stdout, stderr, err := run(sessionID)
	if err != nil {
		return false, false
	}
	return LivenessWord(stdout, stderr)
}
