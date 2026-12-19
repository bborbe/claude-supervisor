// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

// Package regressionrepair files one repair task per `uncaught` row the
// regression sweep reported — the Go port of `scripts/regression-repair-file.py`.
//
// Fail-open by design: a filing script must never break the round that calls it.
// Any error exits 0 with a line on stderr.
package regressionrepair

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/bborbe/claude-supervisor/pkg"
)

// TaskDirs are the vault task-folder candidates, in order.
var TaskDirs = []string{"25 Tasks", "24 Tasks"}

// RepairPrefix is the title prefix every repair task carries.
const RepairPrefix = "Repair the Missing Regression Metric on "

var (
	safeRE       = regexp.MustCompile(`[<>:"/\\|?*\x00-\x1f]`)
	oosHeadingRE = regexp.MustCompile(`(?i)^#{1,6}\s+out of scope\s*$`)
	headingRE    = regexp.MustCompile(`^#{1,6}\s`)
	wikilinkRE   = regexp.MustCompile(`\[\[([^\]|#]+)(?:[#|][^\]]*)?\]\]`)
	topicMetaRE  = regexp.MustCompile(`^Topic:\s*\[\[[^\]]*\]\]\s*(?:—[^.]*\.)?\s*`)
	sentenceRE   = regexp.MustCompile(`(.+?[.!?])(?:\s|$)`)
	skipPrefixRE = regexp.MustCompile(`^(Topic|Tags|Status|Owner)\b`)
)

// OOSPlaceholders are the placeholder shapes the Out of Scope guide forbids.
var OOSPlaceholders = []string{"future improvements", "anything else", "tbd", "n/a"}

// VaultAPI is the vault-api surface the filer reads the subject task through:
// the task rows and a task's body. HTTPVaultAPIClient satisfies it.
type VaultAPI interface {
	ListFields(ctx context.Context, kind string, fields []string) ([]pkg.VaultAPIRow, error)
	Page(ctx context.Context, kind, id, vault string) (pkg.VaultAPIPage, error)
}

// subjectRowFields is the projection the filer reads off the task list.
var subjectRowFields = []string{"id", "title", "path", "vault"}

// Config injects the clock, UUID generator, home directory, output streams and
// the vault-api reader. VaultAPI and Vaults default to the local index when nil.
type Config struct {
	Env      func(string) string
	HomeDir  func() (string, error)
	Now      func() time.Time
	NewUUID  func() string
	Stdout   io.Writer
	Stderr   io.Writer
	VaultAPI VaultAPI
	Vaults   pkg.VaultLister
}

// DefaultConfig reads the real environment and streams.
func DefaultConfig() Config {
	client := pkg.VaultAPIClientFromEnv(pkg.DefaultVaultAPIURL)
	return Config{
		Env:      os.Getenv,
		HomeDir:  os.UserHomeDir,
		Now:      time.Now,
		NewUUID:  randomUUID,
		Stdout:   os.Stdout,
		Stderr:   os.Stderr,
		VaultAPI: client,
		Vaults:   pkg.NewVaultAPILister(client),
	}
}

// StripWikilinks neutralises `[[Row]]` in quoted content to a bare name.
func StripWikilinks(text string) string {
	return wikilinkRE.ReplaceAllString(text, "$1")
}

// IsRepairStem reports whether stem is itself a repair task.
func IsRepairStem(stem string) bool {
	return strings.HasPrefix(stem, RepairPrefix)
}

func taskFileName(stem string) string {
	name := strings.TrimSpace(safeRE.ReplaceAllString(RepairPrefix+stem, "-"))
	return truncateRunes(name, 180) + ".md"
}

func subjectFileName(stem string) string {
	name := strings.TrimSpace(safeRE.ReplaceAllString(stem, "-"))
	return truncateRunes(name, 180) + ".md"
}

func truncateRunes(s string, n int) string {
	runes := []rune(s)
	if len(runes) <= n {
		return s
	}
	return string(runes[:n])
}

func splitLines(text string) []string {
	return strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n")
}

// stemDeferrals returns the subject page's `# Out of Scope` bullets, read from
// the body vault-api serves.
func stemDeferrals(body string) []string {
	out := []string{}
	inside := false
	for _, line := range splitLines(body) {
		if oosHeadingRE.MatchString(line) {
			inside = true
			continue
		}
		if inside && headingRE.MatchString(line) {
			break
		}
		trimmed := strings.TrimSpace(line)
		if inside && (strings.HasPrefix(trimmed, "- ") || strings.HasPrefix(trimmed, "* ")) {
			bullet := strings.TrimSpace(trimmed[2:])
			if bullet != "" && !isPlaceholder(bullet) {
				out = append(out, bullet)
			}
		}
	}
	if len(out) > 2 {
		out = out[:2]
	}
	return out
}

func isPlaceholder(bullet string) bool {
	lower := strings.ToLower(bullet)
	for _, p := range OOSPlaceholders {
		if lower == p {
			return true
		}
	}
	return false
}

// isDashRule reports whether a line is a markdown horizontal rule (dashes
// only). The body vault-api serves starts after the frontmatter fence, so the
// dash-only line it carries is the separator the vault's page layout puts after
// the Tags line — never a frontmatter delimiter.
func isDashRule(s string) bool {
	return len(s) > 0 && strings.Trim(s, "-") == ""
}

func paragraphs(lines []string) [][]string {
	out := [][]string{}
	cur := []string{}
	for _, line := range lines {
		s := strings.TrimSpace(line)
		if s == "" || strings.HasPrefix(s, "#") || strings.HasPrefix(s, "Tags:") || isDashRule(s) {
			if len(cur) > 0 {
				out = append(out, cur)
				cur = []string{}
			}
			continue
		}
		cur = append(cur, s)
	}
	if len(cur) > 0 {
		out = append(out, cur)
	}
	return out
}

// subjectSymptom returns the first sentence of the subject task's body, as
// vault-api serves it.
func subjectSymptom(body string) (string, bool) {
	for _, para := range paragraphs(splitLines(body)) {
		text := strings.TrimSpace(strings.Join(para, " "))
		text = strings.TrimSpace(topicMetaRE.ReplaceAllString(text, ""))
		text = StripWikilinks(text)
		if text == "" {
			continue
		}
		sentence := text
		if m := sentenceRE.FindStringSubmatch(text); m != nil {
			sentence = m[1]
		}
		if skipPrefixRE.MatchString(sentence) {
			continue
		}
		runes := []rune(sentence)
		if len(runes) <= 220 {
			return sentence, false
		}
		cut := strings.TrimRight(lastWord(string(runes[:220])), ",;:")
		return cut, true
	}
	return "", false
}

func lastWord(s string) string {
	if idx := strings.LastIndex(s, " "); idx >= 0 {
		return s[:idx]
	}
	return s
}

func outOfScopeMd(stem, subjectBody string) string {
	bullets := []string{
		fmt.Sprintf("Repairing [[%s]]'s own defect — this task supplies the metric that detects its regression, not the repair itself.", stem),
		"Every other metric-less row the sweep reports — each gets its own repair task.",
		"The sweep's `caught`/`uncaught` rule — owned by the topic's sweep tasks, not by this row.",
	}
	for _, item := range stemDeferrals(subjectBody) {
		bullets = append(bullets, fmt.Sprintf("Deferred by the subject row: %s", StripWikilinks(item)))
	}
	lines := make([]string, 0, len(bullets))
	for _, b := range bullets {
		lines = append(lines, "- "+b)
	}
	return strings.Join(lines, "\n")
}

func findTasksDir(vault string) (string, bool) {
	for _, d := range TaskDirs {
		p := filepath.Join(vault, d)
		if info, err := os.Stat(p); err == nil && info.IsDir() {
			return p, true
		}
	}
	return "", false
}

// Build renders one repair task. Every section is load-bearing for task-auditor.
// subjectBody is the subject task's body, as vault-api serves it.
func Build(stem, goal, topic, today, subjectBody, historyDir, vaultDisplay, countedUnder, uuid string) string {
	symptom, truncated := subjectSymptom(subjectBody)
	named := ""
	if truncated {
		named = fmt.Sprintf(" «%s»…", symptom)
	} else if symptom != "" {
		named = fmt.Sprintf(" «%s»", symptom)
	}
	observed := "the symptom this row's Summary names"
	if symptom != "" {
		observed = fmt.Sprintf("the symptom this row names%s", named)
	}
	return fmt.Sprintf(`---
category: tooling
created_date: "%s"
page_type: task
phase: todo
priority: 2
status: next
task_identifier: %s
goals:
    - '[[%s]]'
---
Tags: [[Task]] [[%s]]

---

Give [[%s]] the `+"`# Regression metric`"+` section it is missing: the sweep counts it under `+"`without`"+` until the row carries one.

# Impact

The topic's sweep counts [[%s]] under `+"`without`"+`. The parent goal's SC4 asks that fix tasks filed under this topic from 2026-10-22 be absent from that list — so the subject row needs the metric that detects its regression, and repairing it advances SC4 only when the subject falls inside that population. A subject filed before 2026-10-22, or one that is not a fix task, sits outside SC4's bar: the metric is still owed for the row's own sake, but its repair is not evidence for that criterion. Unmeasured either way, it can regress silently: nothing notices if its fix breaks.

# Success Criteria

- [ ] The `+"`# Regression metric`"+` section written into [[%s]] passes the sweep's own `+"`has_metric()`"+` — a heading alone, an empty section, and prose with no command all fail it — and the section pastes **two readings of the sweep command in this task's `+"`# Regression metric`"+`**: **(a)** the row as it stands, listed under `+"`without`"+`, captured before the write; **(b)** the same row after the write, absent from `+"`without`"+`. Each reading is a concrete value — a `+"`without`"+`-membership state, never `+"`ok`"+`, an exit code alone, or an empty line. The pair discriminates because the section's presence is the only variable between them. In the same evidence bundle — a `+"`grep`"+` of the row's `+"`goals:`"+` set, an `+"`ls`"+` of the task file, and a `+"`grep`"+` of the topic page, each taken before and after the write — the row's every non-empty `+"`goals:`"+` entry is unchanged, its task file is still present, and the topic page still lists the goal that entry names. A row also leaves `+"`without`"+` by being deleted or by dropping its goal link: neither is a repair.
- [ ] The metric's **own reading responds to the symptom** this row names%s. Where the row's own `+"`# Evidence`"+` or `+"`# Impact`"+` records a command and its output, that is a machine probe and it **must** be used: the section states that command, the input that reproduces the symptom, and the control input where the behaviour is correct, and pastes both readings differing in the direction the symptom names. Only where no such record exists may the section say so in one sentence, naming the files and strings it searched, the specific `+"`# Evidence`"+` / `+"`# Impact`"+` line it rules out, and showing both searches returning nothing, and naming the concrete observable a reader checks. ⚠️ A `+"`without`"+`-membership reading is **not** a symptom reading — it varies with whether the section exists, never with whether the symptom reproduces — so it cannot satisfy this criterion on its own.

# Regression metric

**Metric:** whether [[%s]] has left the sweep's `+"`without`"+` list — machine-checkable, and the reading this task's command produces — together with whether %s still reproduces, which the section states as a probe reading where one exists and as a named reader-verified observable where it does not. The two are separate claims: `+"`without`"+` membership varies with the section's presence, never with the symptom, so neither substitutes for the other.

**Command:**

`+"```"+`
claude-wrapper regression-sweep --topic "%s" --vault %s
`+"```"+`

`+"`without`"+` membership and `+"`without_metric`"+` print without a history dir. `+"`arrived`"+` / `+"`departed`"+` / `+"`caught`"+` then read `+"`NOT MEASURED`"+`, and this task does not depend on them. ⚠️ Do **not** pass `+"`--history-dir`"+`: it is the goal manager's live round series, and a reading run that appends to it injects fake rounds the next real diff reads as its own.

**Reading %s:** the row is counted under `+"`%s`"+`.

# Definition of Done

- [ ] The sweep command was run before and after the write, and readings (a) and (b) are pasted verbatim into the section.
- [ ] The sweep command runs from a clean shell and exits 0.
- [ ] Where a machine probe exists, the metric's own command was run and its symptom and control readings are pasted; where none exists, the section states that in one sentence and names the reader-verified observable.
- [ ] [[%s]]'s `+"`status`"+` is unchanged after the edit, its `+"`goals:`"+` set is byte-identical to the pre-write set, and the final sweep shows the row absent from `+"`without`"+`.

# Out of Scope

%s

# Tasks

- [ ] Run the sweep **first** and paste reading **(a)** — the row as it stands, listed under `+"`without`"+`. In the same pass capture the three non-regression probes the write must not disturb: a `+"`grep`"+` of the row's `+"`goals:`"+` set, an `+"`ls`"+` of the task file, and a `+"`grep`"+` of the topic page for the goal that entry names. Capture all four **before** the metric is written: once the section exists the row leaves `+"`without`"+` and (a) is unobtainable, and the pre-write probes have nothing to compare against.
- [ ] Write the metric section into [[%s]].
- [ ] Run the same sweep again and paste reading **(b)** — the row absent from `+"`without`"+`. (a) and (b) are the two halves of SC1: they differ because the section now exists, and that is the whole difference SC1 claims.
- [ ] In a **scratch copy of the vault** (`+"`--vault`"+` pointed at a temp dir holding `+"`23 Topics/Development Pipeline Throughput.md`"+` and `+"`25 Tasks/<copy>.md`"+` — never at the real ones, and with **no** `+"`--history-dir`"+`), strip the section back to its heading and show the sweep reports that copy `+"`without`"+`. Repeat for an empty section and for prose with no command. This is SC1's negative control. ⚠️ Passing `+"`--history-dir`"+` here writes a snapshot into the manager's live series, and the next real round then reads every other row as `+"`arrived`"+`/`+"`departed`"+`. Never leave a duplicate row in the real tasks dir: the vault autocommits and pushes.
- [ ] Run the metric's own command exactly as the section writes it and paste what it printed. Where the row's `+"`# Evidence`"+` or `+"`# Impact`"+` records a probe, also paste the reproducing input's reading and the control's, differing in the direction the symptom names (SC2). Only where no such record exists, write the one sentence naming the reader-verified observable instead.
- [ ] Take one final sweep reading of the real vault and confirm the row is absent from `+"`without`"+`, with its `+"`goals:`"+` set byte-identical to the pre-write set — compare the two `+"`grep`"+`s, never `+"`git diff`"+`: the vault autocommits, so an empty diff proves nothing — the task file still present, and the topic page still listing the goal that entry names.
`,
		today, uuid, goal, topic,
		stem, stem, stem, named, stem, observed, topic, vaultDisplay, today, countedUnder, stem, outOfScopeMd(stem, subjectBody), stem)
}

func expandHome(cfg Config, p string) string {
	if p == "~" || strings.HasPrefix(p, "~"+"/") {
		home, err := cfg.HomeDir()
		if err != nil {
			return p
		}
		if p == "~" {
			return home
		}
		return filepath.Join(home, p[2:])
	}
	return p
}

func resolvePath(p string) string {
	abs, err := filepath.Abs(p)
	if err != nil {
		return filepath.Clean(p)
	}
	if resolved, evalErr := filepath.EvalSymlinks(abs); evalErr == nil {
		return resolved
	}
	return filepath.Clean(abs)
}

// Main is the CLI: `regression-repair-file --reading … --vault … --topic …
// --goal …`, returning the exit code.
func Main(argv []string, cfg Config) int {
	if cfg.Env == nil {
		cfg.Env = os.Getenv
	}
	if cfg.HomeDir == nil {
		cfg.HomeDir = os.UserHomeDir
	}
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	if cfg.NewUUID == nil {
		cfg.NewUUID = randomUUID
	}
	if cfg.Stdout == nil {
		cfg.Stdout = os.Stdout
	}
	if cfg.Stderr == nil {
		cfg.Stderr = os.Stderr
	}
	if cfg.VaultAPI == nil || cfg.Vaults == nil {
		defaults := DefaultConfig()
		if cfg.VaultAPI == nil {
			cfg.VaultAPI = defaults.VaultAPI
		}
		if cfg.Vaults == nil {
			cfg.Vaults = defaults.Vaults
		}
	}
	var reading, vaultArg, topic, goal, historyDir string
	value := func(i *int, inline string, hasEq bool) (string, bool) {
		if hasEq {
			return inline, true
		}
		if *i+1 >= len(argv) {
			return "", false
		}
		*i = *i + 1
		return argv[*i], true
	}
	for i := 0; i < len(argv); i++ {
		arg := argv[i]
		flag, inline, hasEq := strings.Cut(arg, "=")
		if !hasEq {
			flag = arg
		}
		switch flag {
		case "--reading", "--vault", "--topic", "--goal", "--history-dir":
			v, ok := value(&i, inline, hasEq)
			if !ok {
				fmt.Fprintf(cfg.Stderr, "regression-repair-file: error: argument %s: expected one argument\n", flag)
				return 2
			}
			switch flag {
			case "--reading":
				reading = v
			case "--vault":
				vaultArg = v
			case "--topic":
				topic = v
			case "--goal":
				goal = v
			case "--history-dir":
				historyDir = v
			}
		default:
			fmt.Fprintf(cfg.Stderr, "regression-repair-file: error: unrecognized arguments: %s\n", arg)
			return 2
		}
	}
	if reading == "" || vaultArg == "" || topic == "" || goal == "" {
		fmt.Fprintln(cfg.Stderr, "regression-repair-file: error: the following arguments are required: --reading, --vault, --topic, --goal")
		return 2
	}
	code := run(cfg, reading, vaultArg, topic, goal, historyDir)
	return code
}

func run(cfg Config, readingArg, vaultArg, topic, goal, historyDir string) int {
	readingPath := expandHome(cfg, readingArg)
	content, err := os.ReadFile(readingPath)
	if err != nil {
		fmt.Fprintf(cfg.Stderr, "regression-repair-file: PathError: %v\n", err)
		return 0
	}
	doc, err := parseOrderedJSON(content)
	if err != nil {
		fmt.Fprintf(cfg.Stderr, "regression-repair-file: JSONDecodeError: %v\n", err)
		return 0
	}
	uncaught := doc.stringsOf("uncaught")
	if len(uncaught) == 0 {
		return 0
	}
	without := map[string]struct{}{}
	for _, s := range doc.stringsOf("without") {
		without[s] = struct{}{}
	}
	vault := resolvePath(expandHome(cfg, vaultArg))
	tasks, ok := findTasksDir(vault)
	if !ok {
		fmt.Fprintln(cfg.Stderr, "regression-repair-file: no tasks dir")
		return 0
	}
	bodies, bodyErr := subjectBodies(context.Background(), cfg, vault, uncaught)
	if bodyErr != nil {
		fmt.Fprintf(cfg.Stderr, "regression-repair-file: %v\n", bodyErr)
		return 0
	}
	today := cfg.Now().Format("2006-01-02")
	filed := []string{}
	for _, stem := range uncaught {
		if IsRepairStem(stem) {
			continue
		}
		path := filepath.Join(tasks, taskFileName(stem))
		if _, statErr := os.Stat(path); statErr == nil {
			continue
		}
		countedUnder := "uncaught"
		if _, ok := without[stem]; ok {
			countedUnder = "without"
		}
		body := Build(stem, goal, topic, today, bodies[stem], historyDir, vaultArg, countedUnder, cfg.NewUUID())
		if writeErr := os.WriteFile(path, []byte(body), 0o600); writeErr != nil { //#nosec G306 G703 -- vault task file
			fmt.Fprintf(cfg.Stderr, "regression-repair-file: OSError: %v\n", writeErr)
			return 0
		}
		filed = append(filed, strings.TrimSuffix(filepath.Base(path), ".md"))
	}
	if len(filed) > 0 {
		doc.set("repair_tasks", orderedValue{kind: kindArray, items: func() []orderedValue {
			items := make([]orderedValue, 0, len(filed))
			for _, f := range filed {
				items = append(items, orderedValue{kind: kindString, str: f})
			}
			return items
		}()})
		if writeErr := os.WriteFile(readingPath, []byte(encodeOrderedJSON(doc, 0)+"\n"), 0o600); writeErr != nil { //#nosec G306 -- reading file
			fmt.Fprintf(cfg.Stderr, "regression-repair-file: OSError: %v\n", writeErr)
			return 0
		}
		fmt.Fprintf(cfg.Stdout, "regression-repair-file: filed %d: %s\n", len(filed), strings.Join(filed, ", "))
	}
	return 0
}

// subjectBodies reads each subject task's body through vault-api, keyed by the
// stem the sweep reported. A stem with no matching row maps to "" (the
// pre-change missing-file answer); a vault-api read failure is returned so the
// filer writes nothing on an unreadable index.
func subjectBodies(
	ctx context.Context,
	cfg Config,
	vaultPath string,
	stems []string,
) (map[string]string, error) {
	if cfg.VaultAPI == nil || cfg.Vaults == nil {
		return nil, pkg.ErrVaultAPIUnavailable
	}
	vaultConfig, err := pkg.VaultForPath(ctx, cfg.Vaults, vaultPath)
	if err != nil {
		return nil, err
	}
	rows, err := cfg.VaultAPI.ListFields(ctx, "task", subjectRowFields)
	if err != nil {
		return nil, err
	}
	byStem := map[string]pkg.VaultAPIRow{}
	for _, row := range rows {
		if vaultConfig.Name != "" && row.Vault != "" && row.Vault != vaultConfig.Name {
			continue
		}
		stem := strings.TrimSuffix(filepath.Base(filepath.FromSlash(row.Path)), ".md")
		if stem == "" {
			stem = strings.TrimSpace(row.Title)
		}
		if stem != "" {
			if _, exists := byStem[stem]; !exists {
				byStem[stem] = row
			}
		}
	}
	out := map[string]string{}
	for _, stem := range stems {
		if IsRepairStem(stem) {
			continue
		}
		row, ok := byStem[stem]
		if !ok {
			// The old reader looked the page up under its sanitised file name.
			row, ok = byStem[strings.TrimSuffix(subjectFileName(stem), ".md")]
		}
		if !ok {
			continue
		}
		page, pageErr := cfg.VaultAPI.Page(ctx, "task", row.ID, vaultConfig.Name)
		if pageErr != nil {
			return nil, pageErr
		}
		out[stem] = page.Body
	}
	return out, nil
}

// ordered JSON value tree — preserves key order so a re-dump matches Python's
// json.dumps(parsed, indent=2).
type valueKind int

const (
	kindNull valueKind = iota
	kindBool
	kindNumber
	kindString
	kindArray
	kindObject
)

type orderedValue struct {
	kind  valueKind
	bl    bool
	num   string
	str   string
	items []orderedValue
	keys  []string
	vals  map[string]orderedValue
}

type orderedDoc struct {
	value orderedValue
}

func (d orderedDoc) stringsOf(key string) []string {
	out := []string{}
	if d.value.kind != kindObject {
		return out
	}
	v, ok := d.value.vals[key]
	if !ok || v.kind != kindArray {
		return out
	}
	for _, item := range v.items {
		if item.kind == kindString {
			out = append(out, item.str)
		}
	}
	return out
}

func (d *orderedDoc) set(key string, value orderedValue) {
	if d.value.kind != kindObject {
		d.value = orderedValue{kind: kindObject, vals: map[string]orderedValue{}}
	}
	if _, exists := d.value.vals[key]; !exists {
		d.value.keys = append(d.value.keys, key)
	}
	d.value.vals[key] = value
}

func parseOrderedJSON(data []byte) (orderedDoc, error) {
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.UseNumber()
	value, err := decodeValue(dec)
	if err != nil {
		return orderedDoc{}, err
	}
	return orderedDoc{value: value}, nil
}

func decodeValue(dec *json.Decoder) (orderedValue, error) {
	tok, err := dec.Token()
	if err != nil {
		return orderedValue{}, err
	}
	switch t := tok.(type) {
	case nil:
		return orderedValue{kind: kindNull}, nil
	case bool:
		return orderedValue{kind: kindBool, bl: t}, nil
	case json.Number:
		return orderedValue{kind: kindNumber, num: t.String()}, nil
	case string:
		return orderedValue{kind: kindString, str: t}, nil
	case json.Delim:
		switch t {
		case '[':
			items := []orderedValue{}
			for dec.More() {
				item, err := decodeValue(dec)
				if err != nil {
					return orderedValue{}, err
				}
				items = append(items, item)
			}
			if _, err := dec.Token(); err != nil {
				return orderedValue{}, err
			}
			return orderedValue{kind: kindArray, items: items}, nil
		case '{':
			keys := []string{}
			vals := map[string]orderedValue{}
			for dec.More() {
				keyTok, err := dec.Token()
				if err != nil {
					return orderedValue{}, err
				}
				key, _ := keyTok.(string)
				val, err := decodeValue(dec)
				if err != nil {
					return orderedValue{}, err
				}
				keys = append(keys, key)
				vals[key] = val
			}
			if _, err := dec.Token(); err != nil {
				return orderedValue{}, err
			}
			return orderedValue{kind: kindObject, keys: keys, vals: vals}, nil
		}
	}
	return orderedValue{kind: kindNull}, nil
}

// encodeOrderedJSON renders a value as Python's json.dumps(indent=2) does.
func encodeOrderedJSON(doc orderedDoc, indent int) string {
	return encodeValue(doc.value, indent)
}

func encodeValue(v orderedValue, indent int) string {
	switch v.kind {
	case kindNull:
		return "null"
	case kindBool:
		if v.bl {
			return "true"
		}
		return "false"
	case kindNumber:
		return v.num
	case kindString:
		return pyQuote(v.str)
	case kindArray:
		if len(v.items) == 0 {
			return "[]"
		}
		pad := strings.Repeat(" ", indent+2)
		parts := make([]string, 0, len(v.items))
		for _, item := range v.items {
			parts = append(parts, pad+encodeValue(item, indent+2))
		}
		return "[\n" + strings.Join(parts, ",\n") + "\n" + strings.Repeat(" ", indent) + "]"
	case kindObject:
		if len(v.keys) == 0 {
			return "{}"
		}
		pad := strings.Repeat(" ", indent+2)
		parts := make([]string, 0, len(v.keys))
		for _, key := range v.keys {
			parts = append(parts, pad+pyQuote(key)+": "+encodeValue(v.vals[key], indent+2))
		}
		return "{\n" + strings.Join(parts, ",\n") + "\n" + strings.Repeat(" ", indent) + "}"
	}
	return "null"
}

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
