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
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/bborbe/claude-supervisor/pkg"
	"github.com/bborbe/claude-supervisor/pkg/reapline"
)

const (
	ProbeTimeout = 30 * time.Second
)

var (
	terminalSet  = map[string]bool{"completed": true, "aborted": true}
	verdictWords = map[int]string{0: "LIVE", 1: "ABSENT", 2: "UNKNOWN", 3: "AMBIGUOUS", 4: "MALFORMED"}
)

// VaultAPI is the vault-api surface the subject scan reads through: the goal
// and topic rows, and a page's legacy manager_session_id when the row carries
// no claude_session_id. HTTPVaultAPIClient satisfies it.
type VaultAPI interface {
	ListFields(ctx context.Context, kind string, fields []string) ([]pkg.VaultAPIRow, error)
	Page(ctx context.Context, kind, id, vault string) (pkg.VaultAPIPage, error)
}

// subjectRowFields is the projection the subject scan reads off the goal and
// topic lists.
var subjectRowFields = []string{"id", "title", "path", "vault", "status", "claude_session_id"}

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
	// VaultAPI reads the goal and topic rows; nil uses the local index.
	VaultAPI VaultAPI
	// Vaults resolves a --vault-root path to its configured vault name; nil uses
	// the local index's vault list.
	Vaults pkg.VaultLister
}

func DefaultDeps() Deps {
	wrapper := os.Getenv("CLAUDE_WRAPPER_BIN")
	if wrapper == "" {
		wrapper = "claude-wrapper"
	}
	client := pkg.VaultAPIClientFromEnv(pkg.VaultAPIURL())
	return Deps{
		Runner:       ExecRunner{},
		Now:          time.Now,
		VaultCLICmd:  []string{"vault-cli"},
		LivenessCmd:  []string{wrapper, "liveness-oracle"},
		AttentionCmd: []string{wrapper, "attention-ask"},
		VaultAPI:     client,
		Vaults:       pkg.NewVaultAPILister(client),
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

// rootPathOf returns the vault root a Root names: the parent of its goals or
// topics directory.
func rootPathOf(vault Root) string {
	if vault.GoalsDir != "" {
		return filepath.Dir(vault.GoalsDir)
	}
	if vault.TopicsDir != "" {
		return filepath.Dir(vault.TopicsDir)
	}
	return ""
}

// managerIDRow reads the subject row's manager session: the page's recorded
// claude_session_id, as vault-api serves it.
func managerIDRow(row pkg.VaultAPIRow) (string, string) {
	if value := strings.TrimSpace(row.SessionID); value != "" {
		return value, "claude_session_id"
	}
	return "", ""
}

// canonicalPath returns the absolute, symlink-resolved form of path so the
// vault-api vault path and the vault-cli/user vault root compare on one footing
// even when they spell the same directory differently (symlink, /tmp vs
// /private/tmp). A path whose leaf does not exist resolves its nearest existing
// ancestor.
func canonicalPath(path string) string {
	abs, err := filepath.Abs(path)
	if err != nil {
		return path
	}
	rest := ""
	current := abs
	for {
		if resolved, evalErr := filepath.EvalSymlinks(current); evalErr == nil {
			if rest == "" {
				return resolved
			}
			return filepath.Join(resolved, rest)
		}
		parent := filepath.Dir(current)
		if parent == current {
			return abs
		}
		rest = filepath.Join(filepath.Base(current), rest)
		current = parent
	}
}

// stemFromPath is the page title a vault-api row's path names.
func stemFromPath(path string) string {
	base := filepath.Base(filepath.FromSlash(path))
	return strings.TrimSuffix(base, ".md")
}

// Subjects returns every terminal goal or topic row under roots, read through
// vault-api. A vault-api outage returns ok=false — never an empty subject set,
// which would read as "nothing to reap".
func Subjects(
	ctx context.Context,
	deps Deps,
	roots []Root,
	errOut *strings.Builder,
) ([]Row, bool) {
	client := deps.VaultAPI
	if client == nil {
		client = pkg.VaultAPIClientFromEnv(pkg.VaultAPIURL())
	}
	lister := deps.Vaults
	if lister == nil {
		lister = pkg.NewVaultAPILister(pkg.VaultAPIClientFromEnv(pkg.VaultAPIURL()))
	}
	rowsByKind := map[string][]pkg.VaultAPIRow{}
	for _, kind := range []string{"goal", "topic"} {
		rows, err := client.ListFields(ctx, kind, subjectRowFields)
		if err != nil {
			fmt.Fprintf(errOut, "UNKNOWN — vault-api list %s failed: %v\n", kind, err)
			return nil, false
		}
		sort.SliceStable(rows, func(i, j int) bool { return rows[i].Path < rows[j].Path })
		rowsByKind[kind] = rows
	}
	var out []Row
	for _, vault := range roots {
		probe := vault.GoalsDir
		if probe == "" {
			probe = vault.TopicsDir
		}
		if probe == "" {
			continue
		}
		vaultConfig, err := pkg.VaultForPath(ctx, lister, probe)
		if err != nil {
			fmt.Fprintf(errOut, "UNKNOWN — %v\n", err)
			return nil, false
		}
		rootPath := vaultConfig.Path
		if rootPath == "" {
			rootPath = rootPathOf(vault)
		}
		for _, pair := range [][2]string{{"goal", vault.GoalsDir}, {"topic", vault.TopicsDir}} {
			kind, dir := pair[0], pair[1]
			if dir == "" {
				continue
			}
			dirRel := filepath.ToSlash(filepath.Clean(dir))
			if rel, relErr := filepath.Rel(canonicalPath(rootPath), canonicalPath(dir)); relErr == nil {
				dirRel = filepath.ToSlash(filepath.Clean(rel))
			}
			for _, row := range rowsByKind[kind] {
				if row.Vault != vaultConfig.Name {
					continue
				}
				rowDir := filepath.ToSlash(filepath.Clean(filepath.Dir(filepath.FromSlash(row.Path))))
				if rowDir != dirRel {
					continue
				}
				status := strings.ToLower(strings.TrimSpace(row.Status))
				if !terminalSet[status] {
					continue
				}
				session, fieldName, sessionErr := subjectSession(ctx, client, kind, row, vaultConfig.Name)
				if sessionErr != nil {
					fmt.Fprintf(errOut, "UNKNOWN — vault-api page %s/%s failed: %v\n", kind, row.ID, sessionErr)
					return nil, false
				}
				out = append(out, Row{
					Vault:   vault.Name,
					Kind:    kind,
					Subject: stemFromPath(row.Path),
					Path:    filepath.Join(rootPath, filepath.FromSlash(row.Path)),
					Status:  status,
					Session: session,
					Field:   fieldName,
				})
			}
		}
	}
	return out, true
}

// subjectSession returns the subject's recorded manager session: the row's
// claude_session_id, else the page's legacy manager_session_id read through the
// record endpoint.
func subjectSession(
	ctx context.Context,
	client VaultAPI,
	kind string,
	row pkg.VaultAPIRow,
	vaultName string,
) (string, string, error) {
	if session, fieldName := managerIDRow(row); session != "" {
		return session, fieldName, nil
	}
	page, err := client.Page(ctx, kind, row.ID, vaultName)
	if err != nil {
		return "", "", err
	}
	if value := strings.TrimSpace(page.ManagerSessionID); value != "" {
		return value, "manager_session_id", nil
	}
	return "", "", nil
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
