// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package subjectreap

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/bborbe/claude-supervisor/pkg/reapline"
)

const (
	ProbeTimeout = 30 * time.Second
)

var (
	frontmatterRE = regexp.MustCompile(`(?s)^---\n(.*?)\n---\n`)
	terminalSet   = map[string]bool{"completed": true, "aborted": true}
	verdictWords  = map[int]string{0: "LIVE", 1: "ABSENT", 2: "UNKNOWN", 3: "AMBIGUOUS", 4: "MALFORMED"}
)

type Runner interface {
	Run(ctx context.Context, argv []string) (rc int, stdout, stderr string, err error)
}
type ExecRunner struct{}

func (ExecRunner) Run(ctx context.Context, argv []string) (int, string, string, error) {
	if len(argv) == 0 {
		return 1, "", "", fmt.Errorf("empty command")
	}
	//nolint:gosec // argv is built from fixed literals plus vault/session values.
	cmd := exec.CommandContext(ctx, argv[0], argv[1:]...)
	var stdout, stderr strings.Builder
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	err := cmd.Run()
	if err != nil {
		if exitErr, ok := err.(*exec.ExitError); ok {
			return exitErr.ExitCode(), stdout.String(), stderr.String(), nil
		}
		return 1, stdout.String(), stderr.String(), err
	}
	return 0, stdout.String(), stderr.String(), nil
}

type Deps struct {
	Runner       Runner
	Now          func() time.Time
	VaultCLICmd  []string
	LivenessCmd  []string
	AttentionCmd []string
}

func DefaultDeps() Deps {
	wrapper := os.Getenv("CLAUDE_WRAPPER_BIN")
	if wrapper == "" {
		wrapper = "claude-wrapper"
	}
	return Deps{
		Runner:       ExecRunner{},
		Now:          time.Now,
		VaultCLICmd:  []string{"vault-cli"},
		LivenessCmd:  []string{wrapper, "liveness-oracle"},
		AttentionCmd: []string{wrapper, "attention-ask"},
	}
}

type Root struct {
	Name      string
	GoalsDir  string
	TopicsDir string
}
type Row struct {
	Vault    string
	Kind     string
	Subject  string
	Path     string
	Status   string
	Session  string
	Field    string
	Verdict  string
	Reason   string
	Liveness string
	Card     *string
	Roster   *string
}

func frontmatter(text string) string {
	if match := frontmatterRE.FindStringSubmatch(text); len(match) == 2 {
		return match[1]
	}
	return ""
}
func field(block, key string) string {
	re := regexp.MustCompile(`(?m)^` + regexp.QuoteMeta(key) + `:\s*(.+)$`)
	match := re.FindStringSubmatch(block)
	if len(match) != 2 {
		return ""
	}
	return strings.Trim(strings.Trim(strings.TrimSpace(match[1]), `"`), `'`)
}
func expandUser(raw string) string {
	if raw == "~" || strings.HasPrefix(raw, "~/") {
		if home, err := os.UserHomeDir(); err == nil {
			if raw == "~" {
				return home
			}
			return filepath.Join(home, raw[2:])
		}
	}
	return raw
}
func isDir(path string) bool {
	if path == "" {
		return false
	}
	info, err := os.Stat(path)
	return err == nil && info.IsDir()
}

//nolint:gocognit // the vault-config mapping mirrors the Python loop.
func Vaults(ctx context.Context, deps Deps, errOut *strings.Builder) ([]Root, bool) {
	argv := append(append([]string{}, deps.VaultCLICmd...), "config", "list", "--output", "json")
	rc, stdout, _, err := deps.Runner.Run(ctx, argv)
	if err != nil {
		fmt.Fprintf(errOut, "UNKNOWN — cannot run vault-cli to list vaults: %v\n", err)
		return nil, false
	}
	if rc != 0 {
		fmt.Fprintln(errOut, "UNKNOWN — `vault-cli config list` failed; the vault set is unknown")
		return nil, false
	}
	var rawEntries any
	if err := json.Unmarshal([]byte(stdout), &rawEntries); err != nil {
		fmt.Fprintln(errOut, "UNKNOWN — `vault-cli config list` did not return JSON")
		return nil, false
	}
	list, ok := rawEntries.([]any)
	if !ok {
		fmt.Fprintln(errOut, "UNKNOWN — `vault-cli config list` did not return a list")
		return nil, false
	}
	entries := make([]map[string]any, 0, len(list))
	for _, item := range list {
		if m, ok := item.(map[string]any); ok {
			entries = append(entries, m)
		}
	}
	var out []Root
	var skipped []string
	for _, entry := range entries {
		path, _ := entry["path"].(string)
		tasksDir, _ := entry["tasks_dir"].(string)
		if path == "" || tasksDir == "" {
			continue
		}
		root := filepath.Join(path, tasksDir)
		if !isDir(root) {
			name, _ := entry["name"].(string)
			if name == "" {
				name = path
			}
			skipped = append(skipped, name+" ("+root+")")
			continue
		}
		name, _ := entry["name"].(string)
		if name == "" {
			name = filepath.Base(path)
		}
		goalsDir := ""
		if g, ok := entry["goals_dir"].(string); ok && g != "" {
			goalsDir = filepath.Join(path, g)
		}
		topicsDir := ""
		for _, d := range []string{"23 Topics", "22 Topics"} {
			if isDir(filepath.Join(path, d)) {
				topicsDir = filepath.Join(path, d)
				break
			}
		}
		out = append(out, Root{Name: name, GoalsDir: goalsDir, TopicsDir: topicsDir})
	}
	for _, name := range skipped {
		fmt.Fprintf(errOut, "⚠️ skipped vault with no tasks dir: %s\n", name)
	}
	return out, true
}
func RootsFromArgs(rawRoots []string, errOut *strings.Builder) ([]Root, bool) {
	var out []Root
	for _, raw := range rawRoots {
		abs, err := filepath.Abs(expandUser(raw))
		if err != nil {
			abs = expandUser(raw)
		}
		if !isDir(abs) {
			fmt.Fprintf(errOut, "UNKNOWN — vault root not found: %s\n", abs)
			return nil, false
		}
		goalsDir := ""
		for _, d := range []string{"24 Goals", "23 Goals"} {
			if isDir(filepath.Join(abs, d)) {
				goalsDir = filepath.Join(abs, d)
				break
			}
		}
		topicsDir := ""
		for _, d := range []string{"23 Topics", "22 Topics"} {
			if isDir(filepath.Join(abs, d)) {
				topicsDir = filepath.Join(abs, d)
				break
			}
		}
		if goalsDir == "" && topicsDir == "" {
			fmt.Fprintf(errOut, "UNKNOWN — no goals or topics directory under: %s\n", abs)
			return nil, false
		}
		out = append(out, Root{Name: filepath.Base(abs), GoalsDir: goalsDir, TopicsDir: topicsDir})
	}
	return out, true
}

type unreadablePage struct {
	name  string
	path  string
	error string
}

func pageRows(directory string) ([]struct{ name, block, path string }, []unreadablePage, bool) {
	if directory == "" {
		return nil, nil, true
	}
	if _, err := os.Stat(directory); err != nil {
		return nil, nil, true
	}
	entries, err := os.ReadDir(directory)
	if err != nil {
		return nil, nil, false
	}
	names := make([]string, 0, len(entries))
	for _, e := range entries {
		if strings.HasSuffix(e.Name(), ".md") {
			names = append(names, e.Name())
		}
	}
	sort.Strings(names)
	var rows []struct{ name, block, path string }
	var unreadable []unreadablePage
	for _, name := range names {
		path := filepath.Join(directory, name)
		raw, err := os.ReadFile(path)
		if err == nil {
			text := strings.ReplaceAll(string(raw), "\r\n", "\n")
			text = strings.ReplaceAll(text, "\r", "\n")
			if !utf8.ValidString(text) {
				err = fmt.Errorf("invalid utf-8")
			}
			raw = []byte(text)
		}
		if err != nil {
			unreadable = append(unreadable, unreadablePage{
				name: strings.TrimSuffix(name, ".md"), path: path, error: err.Error(),
			})
			continue
		}
		if block := frontmatter(string(raw)); block != "" {
			rows = append(rows, struct{ name, block, path string }{
				name: strings.TrimSuffix(name, ".md"), block: block, path: path,
			})
		}
	}
	return rows, unreadable, true
}
func managerID(block string) (string, string) {
	for _, key := range []string{"claude_session_id", "manager_session_id"} {
		if value := field(block, key); value != "" {
			return value, key
		}
	}
	return "", ""
}
func Subjects(roots []Root, errOut *strings.Builder) ([]Row, bool) {
	var out []Row
	for _, vault := range roots {
		for _, pair := range [][2]string{{"goal", vault.GoalsDir}, {"topic", vault.TopicsDir}} {
			kind, dir := pair[0], pair[1]
			rows, unreadable, ok := pageRows(dir)
			if !ok {
				return nil, false
			}
			for _, bad := range unreadable {
				out = append(out, Row{
					Vault: vault.Name, Kind: kind, Subject: bad.name, Path: bad.path,
					Verdict: "unknown", Reason: "page unreadable: " + bad.error,
				})
			}
			for _, row := range rows {
				status := strings.ToLower(field(row.block, "status"))
				if !terminalSet[status] {
					continue
				}
				session, fieldName := managerID(row.block)
				out = append(out, Row{
					Vault: vault.Name, Kind: kind, Subject: row.name, Path: row.path,
					Status: status, Session: session, Field: fieldName,
				})
			}
		}
	}
	return out, true
}
func probe(ctx context.Context, deps Deps, session, endpoint, registryDir string) (int, bool) {
	argv := append(append([]string{}, deps.LivenessCmd...), "--check", session)
	if endpoint != "" {
		argv = append(argv, "--endpoint", endpoint)
	}
	if registryDir != "" {
		argv = append(argv, "--dir", registryDir)
	}
	runCtx, cancel := context.WithTimeout(ctx, ProbeTimeout)
	defer cancel()
	rc, _, _, err := deps.Runner.Run(runCtx, argv)
	if err != nil {
		return 0, false
	}
	return rc, true
}
func roster(ctx context.Context, deps Deps, endpoint, registryDir string) map[string]string {
	argv := append(append([]string{}, deps.LivenessCmd...), "--list", "--json")
	if endpoint != "" {
		argv = append(argv, "--endpoint", endpoint)
	}
	if registryDir != "" {
		argv = append(argv, "--dir", registryDir)
	}
	runCtx, cancel := context.WithTimeout(ctx, ProbeTimeout)
	defer cancel()
	rc, stdout, _, err := deps.Runner.Run(runCtx, argv)
	if err != nil || rc != 0 {
		return nil
	}
	var records []map[string]any
	if err := json.Unmarshal([]byte(stdout), &records); err != nil {
		return nil
	}
	names := map[string]string{}
	for _, r := range records {
		sid, _ := r["sessionId"].(string)
		name, _ := r["name"].(string)
		if sid != "" {
			names[strings.ToLower(sid)] = name
		}
	}
	return names
}
func verdictWord(code int) string {
	if word, ok := verdictWords[code]; ok {
		return word
	}
	return "exit " + strconv.Itoa(code)
}
func Classify(ctx context.Context, deps Deps, row Row, endpoint, registryDir string, names map[string]string) Row {
	if row.Verdict != "" {
		return row
	}
	if row.Session == "" {
		row.Verdict = "silent"
		row.Reason = "no manager_session_id recorded"
		return row
	}
	code, ok := probe(ctx, deps, row.Session, endpoint, registryDir)
	if !ok {
		row.Verdict = "unknown"
		row.Reason = "liveness probe could not run"
		return row
	}
	word := verdictWord(code)
	row.Liveness = word
	switch code {
	case 0:
		row.Verdict = "reap"
		row.Reason = "liveness: " + word
		if names != nil {
			if name := names[strings.ToLower(row.Session)]; name != "" {
				row.Roster = &name
			}
		}
	case 1, 4:
		row.Verdict = "silent"
		row.Reason = "liveness: " + word
	default:
		row.Verdict = "unknown"
		row.Reason = "liveness: " + word
	}
	return row
}
func CardKey(vault, subject string) string {
	return "manager-subject-reap:" + vault + ":" + subject
}
func lastNonEmptyLine(text string) string {
	text = strings.ReplaceAll(text, "\r\n", "\n")
	lines := strings.Split(text, "\n")
	for i := len(lines) - 1; i >= 0; i-- {
		if strings.TrimSpace(lines[i]) != "" {
			return strings.TrimSpace(lines[i])
		}
	}
	return ""
}
func PostCard(ctx context.Context, deps Deps, row Row, producerID string, errOut *strings.Builder) *string {
	payload := fmt.Sprintf(
		`Reaped the manager of "%s": subject %s is %s and its manager session %s was LIVE, so it was told to close itself.`,
		row.Subject, row.Kind, row.Status, row.Session)
	contextText := fmt.Sprintf(
		"%s page: %s. Non-authorising — no process was killed and no state was written; the session ends through /supervisor:close.",
		row.Kind, row.Path)
	argv := append(append([]string{}, deps.AttentionCmd...), "post",
		"--dedup-key", CardKey(row.Vault, row.Subject), "--mechanism", "ack",
		"--payload", payload, "--context", contextText)
	if producerID != "" {
		argv = append(argv, "--producer-id", producerID)
	}
	runCtx, cancel := context.WithTimeout(ctx, ProbeTimeout)
	defer cancel()
	rc, stdout, stderr, err := deps.Runner.Run(runCtx, argv)
	if err != nil {
		fmt.Fprintf(errOut, "⚠️ card post failed for %s: %v\n", row.Subject, err)
		return nil
	}
	if rc != 0 {
		detail := lastNonEmptyLine(stderr)
		if detail == "" {
			detail = lastNonEmptyLine(stdout)
		}
		if detail == "" {
			detail = "exit " + strconv.Itoa(rc)
		}
		fmt.Fprintf(errOut, "⚠️ card post refused for %s: %s\n", row.Subject, detail)
		return nil
	}
	for _, line := range strings.Split(stdout, "\n") {
		if strings.HasPrefix(line, "ITEM_ID:") {
			value := strings.TrimSpace(strings.TrimPrefix(line, "ITEM_ID:"))
			return &value
		}
	}
	return nil
}
func rowLine(deps Deps, row Row) string {
	rosterName := ""
	if row.Roster != nil {
		rosterName = *row.Roster
	}
	return reapline.SubjectReapLine(
		row.Subject, row.Kind, row.Status, row.Session, "live", deps.Now(), "", rosterName,
	)
}
func Render(deps Deps, rows []Row) []string {
	var lines []string
	tally := map[string]int{}
	for _, row := range rows {
		tally[row.Verdict]++
		if row.Verdict == "reap" {
			lines = append(lines, rowLine(deps, row))
		}
	}
	for _, row := range rows {
		if row.Verdict == "reap" {
			lines = append(lines, fmt.Sprintf("REAP | %s | %s | %s | %s | %s",
				row.Vault, row.Kind, row.Subject, row.Session, row.Liveness))
		} else {
			lines = append(lines, fmt.Sprintf("%s | %s | %s | %s | %s",
				strings.ToUpper(row.Verdict), row.Vault, row.Kind, row.Subject, row.Reason))
		}
	}
	lines = append(lines, fmt.Sprintf("SUMMARY | terminal=%d reap=%d silent=%d unknown=%d",
		len(rows), tally["reap"], tally["silent"], tally["unknown"]))
	return lines
}
func pyJSONString(value string) string {
	var b strings.Builder
	b.WriteByte('"')
	for _, r := range value {
		switch r {
		case '"':
			b.WriteString(`\"`)
		case '\\':
			b.WriteString(`\\`)
		case '\n':
			b.WriteString(`\n`)
		case '\r':
			b.WriteString(`\r`)
		case '\t':
			b.WriteString(`\t`)
		default:
			if r < 0x20 {
				fmt.Fprintf(&b, `\u%04x`, r)
			} else if r > 0xFFFF {
				r1 := 0xD800 + ((r - 0x10000) >> 10)
				r2 := 0xDC00 + ((r - 0x10000) & 0x3FF)
				fmt.Fprintf(&b, `\u%04x\u%04x`, r1, r2)
			} else if r > 0x7f {
				fmt.Fprintf(&b, `\u%04x`, r)
			} else {
				b.WriteRune(r)
			}
		}
	}
	b.WriteByte('"')
	return b.String()
}
func nullableString(value *string) string {
	if value == nil {
		return "null"
	}
	return pyJSONString(*value)
}
func MarshalJSON(deps Deps, rows []Row) string {
	var b strings.Builder
	b.WriteString("{\n  \"rows\": [")
	if len(rows) > 0 {
		b.WriteString("\n")
	}
	reapCount := 0
	for i, row := range rows {
		if row.Verdict == "reap" {
			reapCount++
		}
		liveness := "null"
		if row.Liveness != "" {
			liveness = pyJSONString(row.Liveness)
		}
		line := "null"
		if row.Verdict == "reap" {
			line = pyJSONString(rowLine(deps, row))
		}
		fields := []string{
			"    {",
			"      \"vault\": " + pyJSONString(row.Vault) + ",",
			"      \"kind\": " + pyJSONString(row.Kind) + ",",
			"      \"subject\": " + pyJSONString(row.Subject) + ",",
			"      \"path\": " + pyJSONString(row.Path) + ",",
			"      \"status\": " + pyJSONString(row.Status) + ",",
			"      \"session\": " + nullableString(nilIfEmpty(row.Session)) + ",",
			"      \"field\": " + nullableString(nilIfEmpty(row.Field)) + ",",
			"      \"verdict\": " + pyJSONString(row.Verdict) + ",",
			"      \"reason\": " + pyJSONString(row.Reason) + ",",
			"      \"liveness\": " + liveness + ",",
			"      \"card\": " + nullableString(row.Card) + ",",
			"      \"roster\": " + nullableString(row.Roster) + ",",
			"      \"line\": " + line,
			"    }",
		}
		b.WriteString(strings.Join(fields, "\n"))
		if i < len(rows)-1 {
			b.WriteString(",")
		}
		b.WriteString("\n")
	}
	b.WriteString("  ],\n  \"count\": " + strconv.Itoa(len(rows)) +
		",\n  \"reap\": " + strconv.Itoa(reapCount) + "\n}")
	return b.String()
}
func nilIfEmpty(value string) *string {
	if value == "" {
		return nil
	}
	return &value
}
