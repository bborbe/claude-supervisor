// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

// Package regressionsweep sweeps a topic's tasks for a missing `# Regression
// metric` section, by snapshot diff — the Go port of
// `scripts/regression-sweep.py`.
//
// Population: TOPIC -> the goals its `## Goals` section declares -> every task
// whose FRONTMATTER `goals:` names one of those goals. A task "carries" the
// metric when its body has a heading `Regression metric` at any level, any
// capitalisation, outside fenced code blocks, AND the section under that heading
// carries both a command and a reading.
package regressionsweep

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
)

// Constants mirrored from the Python reference.
const (
	DefaultSince = "2026-10-22"
	DebtFile     = "debt.json"
	RuleVersion  = 2
)

// TopicDirs and TaskDirs are the vault folder candidates, in order.
var (
	TopicDirs = []string{"23 Topics", "50 Knowledge Base"}
	TaskDirs  = []string{"25 Tasks", "24 Tasks"}
)

var (
	wikilinkRE      = regexp.MustCompile(`\[\[([^\]|#]+)(?:[#|][^\]]*)?\]\]`)
	goalBulletRE    = regexp.MustCompile(`^\s*[-*+]\s+(?:\[[ xX/]\]\s+)?\[\[([^\]|#]+)`)
	metricHeadingRE = regexp.MustCompile(`(?i)^#{1,6}\s+regression metric\s*$`)
	fenceOpenRE     = regexp.MustCompile("^\\s*(`{3,}|~{3,})")
	sectionHeading  = regexp.MustCompile(`^(#{1,6})\s+\S`)
	cmdLabelRE      = regexp.MustCompile(`(?i)^\s*(?:\*\*|__)\s*command\b[^*_]*?(?:\*\*|__)\s*:?\s*(.*)$`)
	readLabelRE     = regexp.MustCompile(`(?i)^\s*(?:\*\*|__)\s*(?:metric|reading|baseline|observed|value|result|current)\b[^*_]*?(?:\*\*|__)\s*:?\s*(.*)$`)
	measuredRE      = regexp.MustCompile("\\d|`[^`]+`")
	shellPromptRE   = regexp.MustCompile(`^\s*[$>]\s+\S`)
	dateRE          = regexp.MustCompile(`^\d{4}-\d{2}-\d{2}$`)
	dashItemRE      = regexp.MustCompile(`^\s*-\s+(.*)$`)
	nestedDashRE    = regexp.MustCompile(`^-\s+`)
	anyDigitRE      = regexp.MustCompile(`\d`)
	goalsHeadingRE  = regexp.MustCompile(`(?i)^##\s+Goals\s*$`)
	h2HeadingRE     = regexp.MustCompile(`^##\s`)
)

// SweepError is a refusal with the reference's exit code.
type SweepError struct {
	Code int
	Msg  string
}

func (e *SweepError) Error() string { return e.Msg }

// LinkName strips a wikilink target's folder and `.md` suffix.
func LinkName(target string) string {
	name := strings.TrimSpace(target)
	if idx := strings.LastIndex(name, "/"); idx >= 0 {
		name = name[idx+1:]
	}
	return strings.TrimSuffix(name, ".md")
}

// splitLines splits on \n, stripping a trailing \r.
func splitLines(text string) []string {
	normalized := strings.ReplaceAll(text, "\r\n", "\n")
	return strings.Split(normalized, "\n")
}

// splitFrontmatter returns the frontmatter lines and the body lines.
func splitFrontmatter(text string) ([]string, []string) {
	lines := splitLines(text)
	if len(lines) == 0 || strings.TrimSpace(lines[0]) != "---" {
		return nil, lines
	}
	for i := 1; i < len(lines); i++ {
		if strings.TrimSpace(lines[i]) == "---" {
			return lines[1:i], lines[i+1:]
		}
	}
	return nil, lines
}

// frontmatterValue returns the raw text of a top-level key: inline value plus
// its indented block.
func frontmatterValue(fm []string, key string) string {
	keyRE := regexp.MustCompile(`^` + regexp.QuoteMeta(key) + `\s*:`)
	for i, line := range fm {
		if !keyRE.MatchString(line) {
			continue
		}
		out := []string{strings.SplitN(line, ":", 2)[1]}
		for _, nxt := range fm[i+1:] {
			if strings.HasPrefix(nxt, " ") || strings.HasPrefix(nxt, "\t") ||
				strings.HasPrefix(nxt, "-") || strings.TrimSpace(nxt) == "" {
				out = append(out, nxt)
			} else {
				break
			}
		}
		return strings.Join(out, "\n")
	}
	return ""
}

func unquote(s string) string {
	s = strings.TrimSpace(s)
	if len(s) >= 2 && s[0] == s[len(s)-1] && (s[0] == '\'' || s[0] == '"') {
		s = strings.TrimSpace(s[1 : len(s)-1])
	}
	return s
}

// goalNames returns the goal names from frontmatter `goals:` in every shape the
// vault holds.
func goalNames(fm []string) map[string]struct{} {
	raw := frontmatterValue(fm, "goals")
	if strings.TrimSpace(raw) == "" {
		return map[string]struct{}{}
	}
	lines := strings.Split(raw, "\n")
	head := strings.TrimSpace(lines[0])
	items := lines[1:]
	names := map[string]struct{}{}
	add := func(text string) {
		links := wikilinkRE.FindAllStringSubmatch(text, -1)
		if len(links) > 0 {
			for _, link := range links {
				names[LinkName(link[1])] = struct{}{}
			}
			return
		}
		v := unquote(text)
		if strings.HasPrefix(v, "[") && strings.HasSuffix(v, "]") {
			for _, part := range strings.Split(v[1:len(v)-1], ",") {
				if unquote(part) != "" {
					names[LinkName(unquote(part))] = struct{}{}
				}
			}
		} else if v != "" {
			names[LinkName(v)] = struct{}{}
		}
	}
	if head != "" {
		add(head)
	}
	for _, line := range items {
		m := dashItemRE.FindStringSubmatch(line)
		if m == nil {
			continue
		}
		v := m[1]
		for nestedDashRE.MatchString(v) {
			loc := nestedDashRE.FindStringIndex(v)
			v = v[loc[1]:]
		}
		add(v)
	}
	return names
}

func findTopic(vault, topic string) (string, error) {
	for _, d := range TopicDirs {
		p := filepath.Join(vault, d, topic+".md")
		if info, err := os.Stat(p); err == nil && !info.IsDir() {
			return p, nil
		}
	}
	hits, _ := filepath.Glob(filepath.Join(vault, "*", topic+".md"))
	sort.Strings(hits)
	if len(hits) == 1 {
		return hits[0], nil
	}
	return "", &SweepError{Code: 2, Msg: fmt.Sprintf("topic page not found: %s under %s", pyRepr(topic), vault)}
}

func topicGoals(topicFile string) ([]string, error) {
	content, err := os.ReadFile(topicFile)
	if err != nil {
		return nil, err
	}
	goals := []string{}
	inside := false
	for _, line := range splitLines(string(content)) {
		if goalsHeadingRE.MatchString(line) {
			inside = true
			continue
		}
		if inside && h2HeadingRE.MatchString(line) {
			break
		}
		if inside {
			m := goalBulletRE.FindStringSubmatch(line)
			if m != nil {
				name := LinkName(m[1])
				if !contains(goals, name) {
					goals = append(goals, name)
				}
			}
		}
	}
	return goals, nil
}

func contains(list []string, value string) bool {
	for _, item := range list {
		if item == value {
			return true
		}
	}
	return false
}

func outsideFenceIndices(lines []string) []int {
	out := []int{}
	marker := ""
	for i, line := range lines {
		if m := fenceOpenRE.FindStringSubmatch(line); m != nil {
			token := m[1]
			if marker == "" {
				marker = token
			} else if token[0] == marker[0] && len(token) >= len(marker) {
				marker = ""
			}
			continue
		}
		if marker == "" {
			out = append(out, i)
		}
	}
	return out
}

func fencedBlocks(lines []string) [][]string {
	blocks := [][]string{}
	cur := []string{}
	marker := ""
	for _, line := range lines {
		if m := fenceOpenRE.FindStringSubmatch(line); m != nil {
			token := m[1]
			if marker == "" {
				marker = token
				cur = []string{}
				continue
			}
			if token[0] == marker[0] && len(token) >= len(marker) {
				blocks = append(blocks, cur)
				marker = ""
				continue
			}
		}
		if marker != "" {
			cur = append(cur, line)
		}
	}
	if marker != "" {
		blocks = append(blocks, cur)
	}
	return blocks
}

// metricSection returns the lines under the first `Regression metric` heading,
// or nil when absent. An empty (non-nil) slice means a present, empty section.
func metricSection(body []string) []string {
	marker := ""
	start := -1
	level := 0
	for i, line := range body {
		if m := fenceOpenRE.FindStringSubmatch(line); m != nil {
			token := m[1]
			if marker == "" {
				marker = token
			} else if token[0] == marker[0] && len(token) >= len(marker) {
				marker = ""
			}
			continue
		}
		if marker != "" {
			continue
		}
		if start < 0 {
			if metricHeadingRE.MatchString(line) {
				start = i
				level = len(line) - len(strings.TrimLeft(line, "#"))
			}
			continue
		}
		if hm := sectionHeading.FindStringSubmatch(line); hm != nil && len(hm[1]) <= level {
			return body[start+1 : i]
		}
	}
	if start < 0 {
		return nil
	}
	return body[start+1:]
}

func labelValue(lines []string, i int, label *regexp.Regexp, requireMeasured bool) bool {
	m := label.FindStringSubmatch(lines[i])
	if m == nil {
		return false
	}
	value := m[1]
	if strings.TrimSpace(value) == "" {
		value = ""
		found := false
		for _, nxt := range lines[i+1:] {
			if strings.TrimSpace(nxt) == "" {
				continue
			}
			if fenceOpenRE.MatchString(nxt) || sectionHeading.MatchString(nxt) {
				return false
			}
			if cmdLabelRE.MatchString(nxt) || readLabelRE.MatchString(nxt) {
				return false
			}
			value = nxt
			found = true
			break
		}
		if !found {
			return false
		}
	}
	return !requireMeasured || measuredRE.MatchString(value)
}

func hasCommand(lines []string) bool {
	for _, block := range fencedBlocks(lines) {
		for _, x := range block {
			if strings.TrimSpace(x) != "" {
				return true
			}
		}
	}
	for _, i := range outsideFenceIndices(lines) {
		if labelValue(lines, i, cmdLabelRE, false) {
			return true
		}
	}
	return false
}

func hasReading(lines []string) bool {
	for _, i := range outsideFenceIndices(lines) {
		if labelValue(lines, i, readLabelRE, true) {
			return true
		}
	}
	for _, block := range fencedBlocks(lines) {
		promptSeen := false
		for _, line := range block {
			if shellPromptRE.MatchString(line) {
				promptSeen = true
				continue
			}
			if promptSeen && anyDigitRE.MatchString(line) {
				return true
			}
		}
	}
	return false
}

// HasMetric reports whether body carries a heading whose section carries both a
// command and a reading.
func HasMetric(body []string) bool {
	section := metricSection(body)
	if section == nil {
		return false
	}
	return hasCommand(section) && hasReading(section)
}

func filedDate(fm []string) string {
	for _, key := range []string{"created_date", "created"} {
		v := strings.Trim(strings.TrimSpace(frontmatterValue(fm, key)), "'\"")
		if len(v) > 10 {
			v = v[:10]
		}
		if dateRE.MatchString(v) {
			return v
		}
	}
	return ""
}

func findTasksDir(vault, override string) (string, error) {
	if override != "" {
		return filepath.Join(vault, override), nil
	}
	for _, d := range TaskDirs {
		p := filepath.Join(vault, d)
		if info, err := os.Stat(p); err == nil && info.IsDir() {
			return p, nil
		}
	}
	return "", &SweepError{Code: 3, Msg: fmt.Sprintf("no tasks dir (%s) under %s", strings.Join(TaskDirs, ", "), vault)}
}

func repairTargets(tasks []string) map[string]string {
	out := map[string]string{}
	for _, f := range tasks {
		content, err := os.ReadFile(f)
		if err != nil {
			continue
		}
		text := string(content)
		fm, _ := splitFrontmatter(text)
		created := filedDate(fm)
		stem := strings.TrimSuffix(filepath.Base(f), ".md")
		for _, m := range wikilinkRE.FindAllStringSubmatch(text, -1) {
			name := LinkName(m[1])
			if name == stem {
				continue
			}
			if created > out[name] {
				out[name] = created
			}
		}
	}
	return out
}

// Reading is the sweep result, marshalled in the reference's key order.
type Reading struct {
	Topic         string   `json:"topic"`
	Vault         string   `json:"vault"`
	Since         string   `json:"since"`
	RecordedAt    string   `json:"recorded_at"`
	Goals         int      `json:"goals"`
	Population    int      `json:"population"`
	Tasks         int      `json:"tasks"`
	FiledSince    int      `json:"filed_since"`
	Undated       int      `json:"undated"`
	WithoutMetric int      `json:"without_metric"`
	Without       []string `json:"without"`
	Arrived       []string `json:"arrived"`
	Departed      []string `json:"departed"`
	Dropped       []string `json:"dropped"`
	Caught        []string `json:"caught"`
	Uncaught      []string `json:"uncaught"`
	Debt          []string `json:"debt"`
	Round         int      `json:"round"`
	History       bool     `json:"history"`
	RoundStarted  *float64 `json:"round_started_at,omitempty"`
}

func nowISO(now time.Time) string {
	return now.In(time.Local).Format("2006-01-02T15:04:05-07:00")
}

func sweep(vault, topic, since, tasksDir string, now time.Time) (*Reading, map[string]bool, []string, map[string]string, error) {
	topicFile, err := findTopic(vault, topic)
	if err != nil {
		return nil, nil, nil, nil, err
	}
	goals, err := topicGoals(topicFile)
	if err != nil {
		return nil, nil, nil, nil, err
	}
	if len(goals) == 0 {
		return nil, nil, nil, nil, &SweepError{
			Code: 2,
			Msg:  fmt.Sprintf("topic %s declares no goals in its ## Goals section (%s)", pyRepr(topic), topicFile),
		}
	}
	goalSet := map[string]struct{}{}
	for _, g := range goals {
		goalSet[g] = struct{}{}
	}
	tdir, err := findTasksDir(vault, tasksDir)
	if err != nil {
		return nil, nil, nil, nil, err
	}
	matches, _ := filepath.Glob(filepath.Join(tdir, "*.md"))
	sort.Strings(matches)
	files := []string{}
	filed := 0
	undated := 0
	flags := map[string]bool{}
	flagOrder := []string{}
	for _, f := range matches {
		content, readErr := os.ReadFile(f)
		if readErr != nil {
			continue
		}
		text := string(content)
		fm, body := splitFrontmatter(text)
		names := goalNames(fm)
		linked := false
		for name := range names {
			if _, ok := goalSet[name]; ok {
				linked = true
				break
			}
		}
		if !linked {
			continue
		}
		files = append(files, f)
		stem := strings.TrimSuffix(filepath.Base(f), ".md")
		flags[stem] = HasMetric(body)
		flagOrder = append(flagOrder, stem)
		created := filedDate(fm)
		if !dateRE.MatchString(created) {
			undated++
		} else if created >= since {
			filed++
		}
	}
	if len(flags) == 0 {
		return nil, nil, nil, nil, &SweepError{
			Code: 3,
			Msg: fmt.Sprintf("no task in %s links any of the %d goals of %s by frontmatter",
				tdir, len(goals), pyRepr(topic)),
		}
	}
	without := []string{}
	for stem, ok := range flags {
		if !ok {
			without = append(without, stem)
		}
	}
	sort.Strings(without)
	reading := &Reading{
		Topic:         topic,
		Vault:         vault,
		Since:         since,
		RecordedAt:    nowISO(now),
		Goals:         len(goals),
		Population:    len(flags),
		Tasks:         len(flags),
		FiledSince:    filed,
		Undated:       undated,
		WithoutMetric: len(without),
		Without:       without,
		Arrived:       []string{},
		Departed:      []string{},
		Dropped:       []string{},
		Caught:        []string{},
		Uncaught:      []string{},
		Debt:          []string{},
	}
	return reading, flags, flagOrder, repairTargets(files), nil
}

func historyFiles(history string) []string {
	matches, _ := filepath.Glob(filepath.Join(history, "*.json"))
	type entry struct {
		n    int
		path string
	}
	entries := []entry{}
	for _, p := range matches {
		if filepath.Base(p) == DebtFile {
			continue
		}
		stem := strings.TrimSuffix(filepath.Base(p), ".json")
		n, err := strconv.Atoi(stem)
		if err != nil {
			continue
		}
		entries = append(entries, entry{n: n, path: p})
	}
	sort.Slice(entries, func(i, j int) bool { return entries[i].n < entries[j].n })
	out := make([]string, 0, len(entries))
	for _, e := range entries {
		out = append(out, e.path)
	}
	return out
}

func loadSnapshot(history string) map[string]any {
	files := historyFiles(history)
	if len(files) == 0 {
		return nil
	}
	content, err := os.ReadFile(files[len(files)-1])
	if err != nil {
		return nil
	}
	var snapshot map[string]any
	if json.Unmarshal(content, &snapshot) != nil {
		return nil
	}
	return snapshot
}

type orderedBoolMap struct {
	keys []string
	vals map[string]bool
}

func (m orderedBoolMap) MarshalJSON() ([]byte, error) {
	var b strings.Builder
	b.WriteByte('{')
	for i, key := range m.keys {
		if i > 0 {
			b.WriteByte(',')
		}
		b.WriteString(pyQuote(key))
		b.WriteByte(':')
		if m.vals[key] {
			b.WriteString("true")
		} else {
			b.WriteString("false")
		}
	}
	b.WriteByte('}')
	return []byte(b.String()), nil
}

type orderedStringMap struct {
	keys []string
	vals map[string]string
}

func (m orderedStringMap) MarshalJSON() ([]byte, error) {
	var b strings.Builder
	b.WriteByte('{')
	for i, key := range m.keys {
		if i > 0 {
			b.WriteByte(',')
		}
		b.WriteString(pyQuote(key))
		b.WriteByte(':')
		b.WriteString(pyQuote(m.vals[key]))
	}
	b.WriteByte('}')
	return []byte(b.String()), nil
}

type snapshot struct {
	Round       int              `json:"round"`
	RuleVersion int              `json:"rule_version"`
	RecordedAt  string           `json:"recorded_at"`
	Flags       orderedBoolMap   `json:"flags"`
	Pending     orderedStringMap `json:"pending"`
	Debt        []string         `json:"debt"`
}

func writeSnapshot(history string, snap snapshot) error {
	files := historyFiles(history)
	n := 1
	if len(files) > 0 {
		stem := strings.TrimSuffix(filepath.Base(files[len(files)-1]), ".json")
		last, _ := strconv.Atoi(stem)
		n = last + 1
	}
	path := filepath.Join(history, fmt.Sprintf("%04d.json", n))
	return writeAtomic(path, mustJSON(snap))
}

// diff attaches the snapshot-diff fields to reading and returns the pending map.
func diff(reading *Reading, flags map[string]bool, previous map[string]any, repairs map[string]string) ([]string, map[string]string) {
	metricLess := []string{}
	for stem, ok := range flags {
		if !ok {
			metricLess = append(metricLess, stem)
		}
	}
	sort.Strings(metricLess)

	ruleOK := false
	if previous != nil {
		if v, ok := previous["rule_version"].(float64); ok && int(v) == RuleVersion {
			ruleOK = true
		}
	}
	if !ruleOK {
		round := 1
		if previous != nil {
			round = int(numOr(previous["round"], 1)) + 1
		}
		reading.Arrived = []string{}
		reading.Departed = []string{}
		reading.Dropped = []string{}
		reading.Caught = []string{}
		reading.Uncaught = []string{}
		reading.Debt = metricLess
		reading.Round = round
		reading.History = false
		return []string{}, map[string]string{}
	}

	prevFlags := boolMapOf(previous["flags"])
	pending := stringMapOf(previous["pending"])
	debt := stringSliceOf(previous["debt"])
	flagSet := map[string]bool{}
	for s := range flags {
		flagSet[s] = true
	}
	prevSet := map[string]bool{}
	for s := range prevFlags {
		prevSet[s] = true
	}
	arrived := []string{}
	for s := range flagSet {
		if !prevSet[s] {
			arrived = append(arrived, s)
		}
	}
	sort.Strings(arrived)
	departed := []string{}
	for s := range prevSet {
		if !flagSet[s] {
			departed = append(departed, s)
		}
	}
	sort.Strings(departed)
	dropped := []string{}
	for s := range flagSet {
		if prevSet[s] && prevFlags[s] && !flags[s] {
			dropped = append(dropped, s)
		}
	}
	sort.Strings(dropped)

	caught := []string{}
	uncaught := []string{}
	stillPending := map[string]string{}
	stillPendingOrder := []string{}
	pendingKeys := make([]string, 0, len(pending))
	for s := range pending {
		pendingKeys = append(pendingKeys, s)
	}
	sort.Strings(pendingKeys)
	for _, stem := range pendingKeys {
		flaggedAt := pending[stem]
		if _, ok := flags[stem]; !ok {
			continue
		}
		limit := flaggedAt
		if len(limit) > 10 {
			limit = limit[:10]
		}
		if flags[stem] || repairs[stem] >= limit {
			caught = append(caught, stem)
		} else {
			uncaught = append(uncaught, stem)
			stillPending[stem] = flaggedAt
			stillPendingOrder = append(stillPendingOrder, stem)
		}
	}
	for _, stem := range append(append([]string{}, arrived...), dropped...) {
		if !flags[stem] {
			if _, exists := stillPending[stem]; !exists {
				stillPending[stem] = reading.RecordedAt
				stillPendingOrder = append(stillPendingOrder, stem)
			}
		}
	}
	reading.Arrived = arrived
	reading.Departed = departed
	reading.Dropped = dropped
	reading.Caught = caught
	reading.Uncaught = uncaught
	reading.Debt = debt
	if reading.Debt == nil {
		reading.Debt = []string{}
	}
	reading.Round = int(numOr(previous["round"], 1)) + 1
	reading.History = true
	return stillPendingOrder, stillPending
}

func numOr(value any, fallback int) float64 {
	if f, ok := value.(float64); ok {
		return f
	}
	return float64(fallback)
}

func boolMapOf(value any) map[string]bool {
	out := map[string]bool{}
	if m, ok := value.(map[string]any); ok {
		for k, v := range m {
			if b, ok := v.(bool); ok {
				out[k] = b
			}
		}
	}
	return out
}

func stringMapOf(value any) map[string]string {
	out := map[string]string{}
	if m, ok := value.(map[string]any); ok {
		for k, v := range m {
			if s, ok := v.(string); ok {
				out[k] = s
			}
		}
	}
	return out
}

func stringSliceOf(value any) []string {
	out := []string{}
	if list, ok := value.([]any); ok {
		for _, item := range list {
			if s, ok := item.(string); ok {
				out = append(out, s)
			}
		}
	}
	return out
}

// Render renders the human summary the reference prints.
func Render(r *Reading) string {
	head := fmt.Sprintf("regression-sweep topic=%s recorded_at=%s\n", pyRepr(r.Topic), r.RecordedAt)
	head += fmt.Sprintf("goals=%d population=%d filed_since_%s=%d without_metric=%d debt=%d "+
		"arrived=%d departed=%d dropped=%d caught=%d uncaught=%d undated=%d",
		r.Goals, r.Population, r.Since, r.FiledSince, r.WithoutMetric, len(r.Debt),
		len(r.Arrived), len(r.Departed), len(r.Dropped), len(r.Caught), len(r.Uncaught), r.Undated)
	if !r.History {
		head += "  [NO HISTORY — arrived/departed/dropped/caught/uncaught are NOT MEASURED, not zero]"
	}
	lines := []string{head}
	appendList := func(key string, items []string) {
		for _, n := range items {
			lines = append(lines, fmt.Sprintf("  %s: %s", key, n))
		}
	}
	appendList("without", r.Without)
	appendList("arrived", r.Arrived)
	appendList("departed", r.Departed)
	appendList("dropped", r.Dropped)
	appendList("caught", r.Caught)
	appendList("uncaught", r.Uncaught)
	return strings.Join(lines, "\n")
}

// writeAtomic writes data to path via a temp file in the same directory.
func writeAtomic(path, data string) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o750); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, "."+filepath.Base(path)+".")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	if _, err := tmp.WriteString(data); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpName)
		return err
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpName)
		return err
	}
	if err := os.Rename(tmpName, path); err != nil {
		_ = os.Remove(tmpName)
		return err
	}
	return nil
}

func readRoundStarted(receipt string) (float64, bool) {
	content, err := os.ReadFile(receipt)
	if err != nil {
		return 0, false
	}
	var m map[string]any
	if json.Unmarshal(content, &m) != nil {
		return 0, false
	}
	switch v := m["round_started_at"].(type) {
	case float64:
		return v, true
	default:
		return 0, false
	}
}

func alreadyWritten(out string, roundStarted float64) bool {
	content, err := os.ReadFile(out)
	if err != nil {
		return false
	}
	var m map[string]any
	if json.Unmarshal(content, &m) != nil {
		return false
	}
	// A failed sweep writes an error document that still carries round_started_at
	// (Python parity); it is not a recorded reading, so the round must be retried.
	if _, isError := m["error"]; isError {
		return false
	}
	if v, ok := m["round_started_at"].(float64); ok {
		return v == roundStarted
	}
	return false
}

func pyRepr(s string) string {
	var b strings.Builder
	b.WriteByte('\'')
	for _, r := range s {
		switch r {
		case '\\':
			b.WriteString(`\\`)
		case '\'':
			b.WriteString(`\'`)
		case '\n':
			b.WriteString(`\n`)
		case '\r':
			b.WriteString(`\r`)
		case '\t':
			b.WriteString(`\t`)
		default:
			b.WriteRune(r)
		}
	}
	b.WriteByte('\'')
	return b.String()
}

// pyQuote renders s as Python's json.dumps(ensure_ascii=True) string.
func pyQuote(s string) string {
	var b strings.Builder
	b.WriteByte('"')
	for _, r := range s {
		switch r {
		case '"':
			b.WriteString(`\"`)
		case '\\':
			b.WriteString(`\\`)
		case '\b':
			b.WriteString(`\b`)
		case '\f':
			b.WriteString(`\f`)
		case '\n':
			b.WriteString(`\n`)
		case '\r':
			b.WriteString(`\r`)
		case '\t':
			b.WriteString(`\t`)
		default:
			switch {
			case r < 0x20:
				fmt.Fprintf(&b, `\u%04x`, r)
			case r < 0x7f:
				b.WriteRune(r)
			case r <= 0xffff:
				fmt.Fprintf(&b, `\u%04x`, r)
			default:
				adjusted := r - 0x10000
				high := 0xd800 + (adjusted >> 10)
				low := 0xdc00 + (adjusted & 0x3ff)
				fmt.Fprintf(&b, `\u%04x\u%04x`, high, low)
			}
		}
	}
	b.WriteByte('"')
	return b.String()
}

// mustJSON renders v as Python's json.dumps(v, indent=2) + "\n" does for the
// value shapes this package emits.
func mustJSON(v any) string {
	var buf strings.Builder
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	_ = enc.Encode(v)
	return buf.String()
}
