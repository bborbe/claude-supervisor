// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

// Package inbox scans a vault's inbox pages.
package inbox

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"

	"github.com/bborbe/errors"

	"github.com/bborbe/claude-supervisor/pkg"
)

// WhyWidth is the truncation width of the one-line impact summary.
const WhyWidth = 96

var (
	wikiRe    = regexp.MustCompile(`\[\[([^\]|]+)`)
	cadenceRe = regexp.MustCompile(`\d{4}W\d{2}`)
	topicRe   = regexp.MustCompile(`(?m)^Topic:\s*\[\[([^\]|]+)`)
	// ⚠️ Two patterns rather than one with a lookahead: RE2 has none.
	impactHeading = regexp.MustCompile(`(?m)^# Impact\s*$`)
	nextHeading   = regexp.MustCompile(`(?m)^# `)
)

// Names are wikilink targets (or bare items) from a raw frontmatter list value.
func Names(raw string) []string {
	if raw == "" || raw == "[]" {
		// ⚠️ An EMPTY slice, never nil: the two marshal to `[]` and `null`.
		return []string{}
	}
	if hits := wikiRe.FindAllStringSubmatch(raw, -1); len(hits) > 0 {
		out := make([]string, 0, len(hits))
		for _, hit := range hits {
			out = append(out, strings.TrimSpace(hit[1]))
		}
		return out
	}
	out := []string{}
	for _, item := range strings.Split(strings.Trim(raw, "[]"), ",") {
		if trimmed := strings.Trim(strings.TrimSpace(item), "'\""); trimmed != "" {
			out = append(out, trimmed)
		}
	}
	return out
}

// NamesFromRow normalises a vault-api row's raw list entries (a `goals:` or
// `blocked_by:` entry as the page wrote it — a `[[wikilink]]` keeps its
// brackets) to names. Each entry goes through Names, so a wikilink target and a
// bare item yield the same shape the raw-string reader produced.
func NamesFromRow(entries []string) []string {
	out := []string{}
	for _, entry := range entries {
		out = append(out, Names(entry)...)
	}
	return out
}

// IsRecurring reports whether the row declares a cadence.
func IsRecurring(row pkg.VaultAPIRow, title string) bool {
	if strings.TrimSpace(row.Recurring) != "" {
		return true
	}
	return cadenceRe.MatchString(title)
}

// WhyItMatters is the `# Impact` first paragraph, else the first paragraph — one line.
func WhyItMatters(body string) string {
	para := body
	// ⚠️ RE2 has NO lookahead, so `(?=\n# |\z)` panics at MustCompile. The section is
	// found by slicing between the heading and the next `^# ` instead.
	if at := impactHeading.FindStringIndex(body); at != nil {
		rest := body[at[1]:]
		if next := nextHeading.FindStringIndex(rest); next != nil {
			rest = rest[:next[0]]
		}
		para = rest
	}
	for _, chunk := range regexp.MustCompile(`\n\s*\n`).Split(para, -1) {
		line := strings.Join(strings.Fields(chunk), " ")
		if line == "" {
			continue
		}
		runes := []rune(line)
		if len(runes) > WhyWidth {
			return string(runes[:WhyWidth]) + "…"
		}
		return line
	}
	return ""
}

// TopicOf is the row's group: a topic when the vault has one, else "". The
// topic comes from the row's typed `topics` list first, and the legacy `Topic:`
// body line is the fallback.
func TopicOf(topics []string, body string, vaultHasTopics bool) string {
	if !vaultHasTopics {
		return ""
	}
	if names := NamesFromRow(topics); len(names) > 0 {
		return names[0]
	}
	if match := topicRe.FindStringSubmatch(body); match != nil {
		return strings.TrimSpace(match[1])
	}
	return ""
}

// nonSlug matches every run of characters that is not lowercase-alphanumeric.
var nonSlug = regexp.MustCompile(`[^a-z0-9]+`)

// Slug is the same slug as manager-liveness / sweep-gate.
//
// ⚠️ **Identical across three tools on purpose** — a subject's slug is a JOIN KEY, and a
// second spelling silently fails to match the rows the other tools wrote.
func Slug(subject string) string {
	return strings.Trim(nonSlug.ReplaceAllString(strings.ToLower(subject), "-"), "-")
}

// SubjectsOf is the slugs a row's group and goals name.
func SubjectsOf(group string, goals []string) map[string]bool {
	out := map[string]bool{Slug(group): true}
	for _, goal := range goals {
		out[Slug(goal)] = true
	}
	return out
}

// Row is one unapproved inbox row.
type Row struct {
	Group string
	Title string
	Vault string
	Why   string
}

// Render is the inbox report.
//
// ⚠️ **Groups are ordered by DESCENDING size, then by name** — the biggest group is the one
// worth looking at first, and a plain alphabetical list buries it under one-row groups.
//
// ⚠️ **"nothing written" is stated in the header, not implied.** The report is read by an
// operator deciding whether to act, and a tool that might have written something must say
// that it did not.
func Render(rows []Row, skipped []string) string {
	var out strings.Builder
	if len(rows) == 0 {
		out.WriteString("✅ Inbox empty — no live row sits at `phase: todo`.\n")
	}
	groups := map[string][]Row{}
	for _, row := range rows {
		groups[row.Group] = append(groups[row.Group], row)
	}
	out.WriteString(fmt.Sprintf("⌛ %d unapproved · %d group(s) · read-only, nothing written\n",
		len(rows), len(groups)))

	names := make([]string, 0, len(groups))
	for name := range groups {
		names = append(names, name)
	}
	sort.SliceStable(names, func(a, b int) bool {
		if len(groups[names[a]]) != len(groups[names[b]]) {
			return len(groups[names[a]]) > len(groups[names[b]])
		}
		return names[a] < names[b]
	})
	for _, name := range names {
		members := append([]Row{}, groups[name]...)
		sort.SliceStable(members, func(a, b int) bool {
			return members[a].Title < members[b].Title
		})
		out.WriteString(fmt.Sprintf("\n▸ %s (%d)\n", name, len(members)))
		for _, row := range members {
			out.WriteString("  • " + row.Title + "\n")
			out.WriteString("    [" + row.Vault + "] " + row.Why + "\n")
		}
	}
	if len(skipped) > 0 {
		out.WriteString(fmt.Sprintf("\n⚠️ skipped %d: %s\n",
			len(skipped), strings.Join(skipped, "; ")))
	}
	return out.String()
}

// Vault is one configured vault's inbox inputs.
type Vault struct {
	Name      string
	Path      string
	TasksDir  string
	HasTopics bool
}

// LoadVaults is every configured vault, from vault-cli's own config.
//
// ⚠️ **It RAISES rather than returning an empty list.** *"The caller can say 'nothing
// readable' instead of rendering an empty inbox that reads like a clean one."* An empty
// slice and a failed config read render identically, and only one of them is good news —
// the same collapse this session has met in `TargetState`, `Verdict` and `paned`.
//
// ⚠️ **vault-cli is the single source of truth for where a vault keeps its tasks**, so a
// folder rename (`24 Tasks` → `25 Tasks`) needs no edit here.
func LoadVaults(run func() (string, error)) ([]Vault, error) {
	out, err := run()
	if err != nil {
		return nil, err
	}
	var raw []map[string]any
	if err := json.Unmarshal([]byte(out), &raw); err != nil {
		return nil, err
	}
	vaults := make([]Vault, 0, len(raw))
	for _, entry := range raw {
		path := expandHome(rawText(entry["path"]))
		tasksDir := rawText(entry["tasks_dir"])
		if path == "" || tasksDir == "" {
			continue
		}
		name := rawText(entry["name"])
		if name == "" {
			name = filepath.Base(path)
		}
		vaults = append(vaults, Vault{
			Name: name, Path: path, TasksDir: tasksDir,
			HasTopics: rawText(entry["topics_dir"]) != "",
		})
	}
	sort.SliceStable(vaults, func(a, b int) bool { return vaults[a].Name < vaults[b].Name })
	return vaults, nil
}

// rawText is a value as a plain string, with nil and absent both "".
func rawText(value any) string {
	text, _ := value.(string)
	return text
}

// expandHome resolves a leading `~`.
func expandHome(path string) string {
	if !strings.HasPrefix(path, "~") {
		return path
	}
	home, _ := os.UserHomeDir()
	return filepath.Join(home, strings.TrimPrefix(path, "~"))
}

// NotLive are the statuses that are not inbox work.
var NotLive = map[string]bool{
	"completed": true, "aborted": true, "backlog": true, "hold": true,
}

// ScanDeps are the reads a scan needs.
type ScanDeps struct {
	// Rows lists the vault's task rows from the vault-api projection. A read
	// error is reported as a skipped vault, never read as an empty vault.
	Rows func(vault Vault) ([]pkg.VaultAPIRow, error)
	// Body reads one task row's page body — the `# Impact` paragraph and the
	// legacy `Topic:` line live in the body. Called only for a row the scan
	// keeps; nil answers "".
	Body func(vault Vault, row pkg.VaultAPIRow) (string, error)
}

// ScannedRow is one row the caller asked for.
type ScannedRow struct {
	Group     string   `json:"group"`
	Title     string   `json:"title"`
	Vault     string   `json:"vault"`
	Why       string   `json:"why"`
	Goals     []string `json:"goals"`
	BlockedBy []string `json:"blocked_by"`
}

// Scan is every row the caller asked for, plus the skipped reasons.
//
// ⚠️ **`inboxOnly` keeps only `phase: todo` rows — the inbox population. `--locate` passes
// false, because a caller resolving a name it already holds is NOT asking the inbox
// question.** Ready's input is the *complement* of the inbox: Gate 1 refuses an unflagged
// `phase: todo` row and proceeds only on approved ones, so a resolver scoped to `phase:
// todo` resolves precisely the set ready must reject (measured 2026-10-05).
//
// ⚠️ **A skipped vault or page is REPORTED, never silently dropped.** An unreadable
// directory that vanishes from the report makes a partial scan read as a complete one.
//
// ⚠️ **The body is read only for the rows the scan keeps.** `--locate` keeps every
// row in a vault (tens of thousands) and renders no impact line, so reading every
// body there would be one HTTP round trip per task for a field nobody prints.
func Scan(
	ctx context.Context, vaults []Vault, only string, inboxOnly bool, deps ScanDeps,
) ([]ScannedRow, []string) {
	var rows []ScannedRow
	var skipped []string
	for _, vault := range vaults {
		if only != "" && vault.Name != only {
			continue
		}
		if scanCancelled(ctx) {
			skipped = append(skipped, vault.Name+" (scan cancelled)")
			continue
		}
		if deps.Rows == nil {
			skipped = append(skipped, vault.Name+" (no row reader)")
			continue
		}
		vaultRows, err := deps.Rows(vault)
		if err != nil {
			skipped = append(skipped, vault.Name+" ("+err.Error()+")")
			continue
		}
		// Sort a copy: the vault-api read cache hands out shared row slices, and
		// sorting one in place would reorder another caller's rows under it.
		vaultRows = slices.Clone(vaultRows)
		sort.SliceStable(vaultRows, func(a, b int) bool {
			return vaultRows[a].Path < vaultRows[b].Path
		})
		for _, row := range vaultRows {
			if scanCancelled(ctx) {
				skipped = append(skipped, vault.Name+" (scan cancelled)")
				break
			}
			if !rowInTasksDir(row.Path, vault.TasksDir) {
				// The old scan listed the tasks folder non-recursively, so a row
				// elsewhere in the vault is not inbox work.
				continue
			}
			title := rowTitle(row)
			if title == "" {
				skipped = append(skipped, vault.Name+" (row with no title: "+row.Path+")")
				continue
			}
			// An operator-flagged `todo` row is approved, so it is not inbox work.
			if inboxOnly && (row.Phase != "todo" || NotLive[row.Status] || pkg.FlagAdmitsRow(row)) {
				continue
			}
			if inboxOnly && IsRecurring(row, title) {
				continue
			}
			body := ""
			if inboxOnly && deps.Body != nil {
				text, bodyErr := deps.Body(vault, row)
				if bodyErr != nil {
					skipped = append(skipped, vault.Name+"/"+title+" ("+bodyErr.Error()+")")
					continue
				}
				body = text
			}
			group := TopicOf(row.Topics, body, vault.HasTopics)
			if group == "" {
				group = vault.Name
			}
			rows = append(rows, ScannedRow{
				Group: group, Title: title, Vault: vault.Name,
				Why:       WhyItMatters(body),
				Goals:     NamesFromRow(row.Goals),
				BlockedBy: NamesFromRow(rowBlockedBy(row)),
			})
		}
	}
	return rows, skipped
}

// rowBlockedBy returns the row's raw blocked_by entries: the list shape, or the
// legacy scalar the list projection drops into BlockedByRaw. A scalar row keeps
// its blockers instead of reading as unblocked.
func rowBlockedBy(row pkg.VaultAPIRow) []string {
	if len(row.BlockedBy) > 0 {
		return row.BlockedBy
	}
	if row.BlockedByScalar && strings.TrimSpace(row.BlockedByRaw) != "" {
		return []string{row.BlockedByRaw}
	}
	return row.BlockedBy
}

// scanCancelled reports whether the caller's context is done; a nil context is
// not cancelled.
func scanCancelled(ctx context.Context) bool {
	return ctx != nil && ctx.Err() != nil
}

// rowInTasksDir reports whether a vault-relative row path is a direct child of
// the vault's tasks folder — the old scan listed that folder non-recursively.
func rowInTasksDir(relPath, tasksDir string) bool {
	relDir := strings.Trim(filepath.ToSlash(strings.TrimSpace(tasksDir)), "/")
	relPath = strings.Trim(filepath.ToSlash(strings.TrimSpace(relPath)), "/")
	if relDir == "" || relPath == "" {
		return false
	}
	rest, ok := strings.CutPrefix(relPath, relDir+"/")
	return ok && rest != "" && !strings.Contains(rest, "/")
}

// rowTitle is the task page name: the file's stem, falling back to the row's
// title when the path carries none.
func rowTitle(row pkg.VaultAPIRow) string {
	if row.Path != "" {
		if stem := strings.TrimSuffix(filepath.Base(filepath.FromSlash(row.Path)), ".md"); stem != "" {
			return stem
		}
	}
	return strings.TrimSpace(row.Title)
}

// MainDeps are the entry point's seams.
type MainDeps struct {
	Stdout io.Writer
	Stderr io.Writer
	// Context is the caller's context; nil reads as not cancelled.
	Context context.Context
	// LoadVaults reads vault-cli's config.
	LoadVaults func() ([]Vault, error)
	// Scan runs the scan.
	Scan func(ctx context.Context, vaults []Vault, only string, inboxOnly bool) ([]ScannedRow, []string)
	// Clause7Cap reads clause (7)'s recommendation cap.
	Clause7Cap func() (int, error)
	// SessionSubject is this session's manager subject, or "".
	SessionSubject func(sessionID string) string
	// LiveSlugs is the slugs whose manager loop is live.
	LiveSlugs func(useResidual bool) map[string]bool
	// CachedScores is title -> score from the verdicts caches.
	CachedScores func() map[string]float64
}

// Main is the inbox view, with locate and resolve.
//
// ⚠️ **Four exit codes, and each says something different:** 2 = the config could not be
// read, 3 = the name was not found, 4 = the name is ambiguous. Collapsing 3 and 4 would tell
// an operator to pass `--vault` when the real answer is "that task does not exist".
//
// ⚠️ **A not-found answer carries a CAVEAT when any vault was skipped.** *"A SHORT list must
// never read as a complete one: without this the rc 3 message asserts absence when a vault
// simply failed to parse."* The caveat is what keeps "not found" honest.
func Main(argv []string, deps MainDeps) int {
	fs := flag.NewFlagSet("inbox", flag.ContinueOnError)
	fs.SetOutput(deps.Stderr)
	vault := fs.String("vault", "", "narrow the scan to one vault")
	asJSON := fs.Bool("json", false, "machine-readable output")
	all := fs.Bool("all", false, "every live row, flat and unscoped")
	resolve := fs.String("resolve", "", "print the vault owning this live row")
	locate := fs.String("locate", "", "print the vault holding this task at ANY phase")
	session := fs.String("session", os.Getenv("CLAUDE_CODE_SESSION_ID"),
		"session whose manager record scopes the view")
	if err := fs.Parse(argv); err != nil {
		return 2
	}

	vaults, err := deps.LoadVaults()
	if err != nil {
		fmt.Fprintf(deps.Stderr, "❌ %v\n", err)
		return 2
	}
	if len(vaults) == 0 {
		fmt.Fprintln(deps.Stderr, "❌ no vault declares a tasks_dir")
		return 2
	}

	ctx := deps.Context
	if *locate != "" {
		rows, skipped := deps.Scan(ctx, vaults, *vault, false)
		return reportHits(rows, skipped, *locate, deps,
			"no task named", "in any scanned vault")
	}

	rows, skipped := deps.Scan(ctx, vaults, *vault, true)
	if *resolve != "" {
		return reportHits(rows, skipped, *resolve, deps,
			"no live row named", "— it is approved, rejected, deferred, or does not exist")
	}
	if *all {
		if *asJSON {
			encoded, _ := json.MarshalIndent(allReport{
				Count: len(rows), Skipped: nonNil(skipped), Rows: nonNilRows(rows),
			}, "", "  ")
			fmt.Fprintln(deps.Stdout, string(encoded))
			return 0
		}
		fmt.Fprint(deps.Stdout, Render(toRows(rows), skipped))
		return 0
	}
	// The default view is clause (7)'s scoped, ranked order.
	cap, err := deps.Clause7Cap()
	if err != nil {
		fmt.Fprintf(deps.Stderr, "❌ %v\n", err)
		return 2
	}
	subject := deps.SessionSubject(*session)
	scoped := Scope(rows, subject, deps.LiveSlugs(subject == ""))
	scores := deps.CachedScores()
	ranked := Rank(scoped, scores)
	label := "residual (no live manager)"
	if subject != "" {
		label = "subject: " + subject
	}
	if *asJSON {
		shown := ranked
		if cap < len(shown) {
			shown = shown[:cap]
		}
		jsonRows := make([]rankedJSONRow, 0, len(shown))
		for _, row := range shown {
			var score *float64
			if value, ok := scores[row.Title]; ok {
				score = &value
			}
			jsonRows = append(jsonRows, rankedJSONRow{
				Group: row.Group, Score: score, Title: row.Title, Vault: row.Vault,
				Why: row.Why, Goals: nonNil(row.Goals), BlockedBy: nonNil(row.BlockedBy),
			})
		}
		scopeName := "residual"
		if subject != "" {
			scopeName = subject
		}
		encoded, _ := json.MarshalIndent(rankedReport{
			Scope: scopeName, Count: len(ranked), Cap: cap,
			Skipped: nonNil(skipped), Rows: jsonRows,
		}, "", "  ")
		fmt.Fprintln(deps.Stdout, string(encoded))
		return 0
	}
	fmt.Fprint(deps.Stdout, RenderRanked(ranked, cap, label, skipped, scores))
	return 0
}

// allReport is `--all --json`'s document shape.
type allReport struct {
	Count   int          `json:"count"`
	Skipped []string     `json:"skipped"`
	Rows    []ScannedRow `json:"rows"`
}

// rankedJSONRow is one default-view row in `--json`.
type rankedJSONRow struct {
	Group     string   `json:"group"`
	Score     *float64 `json:"score"`
	Title     string   `json:"title"`
	Vault     string   `json:"vault"`
	Why       string   `json:"why"`
	Goals     []string `json:"goals"`
	BlockedBy []string `json:"blocked_by"`
}

// rankedReport is the default `--json` document shape.
type rankedReport struct {
	Scope   string          `json:"scope"`
	Count   int             `json:"count"`
	Cap     int             `json:"cap"`
	Skipped []string        `json:"skipped"`
	Rows    []rankedJSONRow `json:"rows"`
}

// nonNil returns [] rather than nil so JSON renders `[]`, never `null`.
func nonNil(values []string) []string {
	if values == nil {
		return []string{}
	}
	return values
}

// nonNilRows returns [] rather than nil so JSON renders `[]`, never `null`.
func nonNilRows(rows []ScannedRow) []ScannedRow {
	if rows == nil {
		return []ScannedRow{}
	}
	return rows
}

// reportHits prints the one vault owning a name, or the refusal that explains why not.
func reportHits(
	rows []ScannedRow, skipped []string, name string, deps MainDeps,
	missingPrefix, missingSuffix string,
) int {
	seen := map[string]bool{}
	for _, row := range rows {
		if row.Title == name {
			seen[row.Vault] = true
		}
	}
	hits := make([]string, 0, len(seen))
	for vault := range seen {
		hits = append(hits, vault)
	}
	sort.Strings(hits)
	if len(hits) == 0 {
		fmt.Fprintf(deps.Stderr, "❌ %s '%s' %s\n", missingPrefix, name, missingSuffix)
		if len(skipped) > 0 {
			// ⚠️ A SHORT list must never read as a complete one.
			fmt.Fprintf(deps.Stderr,
				"⚠️ %d vault(s) could not be read — the row may exist there: %s\n",
				len(skipped), strings.Join(skipped, "; "))
		}
		return 3
	}
	if len(hits) > 1 {
		fmt.Fprintf(deps.Stderr, "❌ '%s' exists in more than one vault: %s — pass --vault to say which\n",
			name, strings.Join(hits, ", "))
		return 4
	}
	fmt.Fprintln(deps.Stdout, hits[0])
	return 0
}

// toRows adapts scanned rows for the renderer.
func toRows(rows []ScannedRow) []Row {
	out := make([]Row, 0, len(rows))
	for _, row := range rows {
		out = append(out, Row{Group: row.Group, Title: row.Title, Vault: row.Vault, Why: row.Why})
	}
	return out
}

// Scope is the rows for `subject`, or — subject "" — the residual no live manager owns.
func Scope(rows []ScannedRow, subject string, live map[string]bool) []ScannedRow {
	var out []ScannedRow
	if subject != "" {
		want := Slug(subject)
		for _, row := range rows {
			if SubjectsOf(row.Group, row.Goals)[want] {
				out = append(out, row)
			}
		}
		return out
	}
	for _, row := range rows {
		subjects := SubjectsOf(row.Group, row.Goals)
		owned := false
		for subject := range subjects {
			if live[subject] {
				owned = true
				break
			}
		}
		if !owned {
			out = append(out, row)
		}
	}
	return out
}

// capPattern reads the recommendation cap out of clause (7).
var capPattern = regexp.MustCompile(`recommend \*\*at most (\d+)\*\*`)

// Clause7Cap is the cap clause (7) recommends, or an error when the clause is unreadable.
//
// ⚠️ **It RAISES rather than defaulting.** A silent default cap would render a different
// number of rows than the runbook says, with nothing to show the two had diverged.
func Clause7Cap(read func() (string, error)) (int, error) {
	text, err := read()
	if err != nil {
		return 0, err
	}
	match := capPattern.FindStringSubmatch(text)
	if match == nil {
		return 0, errors.Errorf(context.Background(), "no cap found in clause (7)")
	}
	return strconv.Atoi(match[1])
}

// CachedScores is `{title: score}` from every verdicts cache; read-only.
//
// ⚠️ **The MAX across caches wins** — a title scored in two caches keeps the higher, so a
// stale low score cannot demote a row another run ranked higher.
func CachedScores(files map[string]string) map[string]float64 {
	scores := map[string]float64{}
	for _, body := range files {
		var data map[string]any
		if json.Unmarshal([]byte(body), &data) != nil {
			continue
		}
		for title, raw := range data {
			entry, ok := raw.(map[string]any)
			if !ok {
				continue
			}
			score, ok := entry["score"].(float64)
			if !ok {
				continue
			}
			if existing, seen := scores[title]; !seen || score > existing {
				scores[title] = score
			}
		}
	}
	return scores
}

// Rank is clause (7)'s order: goal-serving, then unblockers, then score; stable by name.
//
// ⚠️ **A scored row sorts before an unscored one at the same tier** (`score is None` is a
// sort key), and the score is NEGATED so higher scores come first. Getting either backwards
// silently inverts the recommendation order.
func Rank(rows []ScannedRow, scores map[string]float64) []ScannedRow {
	blockers := map[string]bool{}
	for _, row := range rows {
		for _, blocker := range row.BlockedBy {
			blockers[blocker] = true
		}
	}
	ranked := append([]ScannedRow{}, rows...)
	sort.SliceStable(ranked, func(a, b int) bool {
		ra, rb := ranked[a], ranked[b]
		tier := func(row ScannedRow) int {
			if len(row.Goals) > 0 {
				return 0
			}
			if blockers[row.Title] {
				return 1
			}
			return 2
		}
		if tier(ra) != tier(rb) {
			return tier(ra) < tier(rb)
		}
		sa, aSeen := scores[ra.Title]
		sb, bSeen := scores[rb.Title]
		if aSeen != bSeen {
			return aSeen
		}
		if aSeen && sa != sb {
			return sa > sb
		}
		if ra.Title != rb.Title {
			return ra.Title < rb.Title
		}
		return ra.Vault < rb.Vault
	})
	return ranked
}

// RenderRanked is the clause-7 view.
func RenderRanked(ranked []ScannedRow, cap int, label string, skipped []string, scores map[string]float64) string {
	shown := ranked
	if cap < len(shown) {
		shown = shown[:cap]
	}
	var out strings.Builder
	out.WriteString(fmt.Sprintf("⌛ %s · %d unapproved · showing next %d "+
		"(clause (7) order) · read-only, nothing written\n", label, len(ranked), len(shown)))
	if len(ranked) == 0 {
		out.WriteString("✅ Nothing in this scope sits at `phase: todo`.\n")
	}
	for index, row := range shown {
		score := "unscored"
		if value, ok := scores[row.Title]; ok {
			// Python's f-string renders a float with its decimal (`2.0/10`) and keeps
			// every fractional digit (`8.25/10`); `f,-1` drops the `.0`.
			if value == math.Trunc(value) {
				score = strconv.FormatInt(int64(value), 10) + ".0/10"
			} else {
				score = strconv.FormatFloat(value, 'f', -1, 64) + "/10"
			}
		}
		out.WriteString(fmt.Sprintf("%d. %s\n", index+1, row.Title))
		out.WriteString(fmt.Sprintf("   [%s] %s · %s · %s\n", row.Vault, row.Group, score, row.Why))
	}
	if rest := len(ranked) - len(shown); rest > 0 {
		out.WriteString(fmt.Sprintf("\n%d more not shown — `claude-wrapper inbox --all` renders every row\n", rest))
	}
	if len(skipped) > 0 {
		out.WriteString(fmt.Sprintf("\n⚠️ skipped %d: %s\n", len(skipped), strings.Join(skipped, "; ")))
	}
	return out.String()
}

// SessionSubject is the manager record's subject for a session, or "" (→ residual).
func SessionSubject(sessionID string, readRecord func(sid string) (map[string]any, bool)) string {
	if sessionID == "" {
		return ""
	}
	record, ok := readRecord(sessionID)
	if !ok {
		return ""
	}
	return rawText(record["subject"])
}

// liveStates are the liveness states that count as a live owner.
//
// ⚠️ **`WORKING` and `IDLE` are live owners (`owner.py` step 9): their subject's rows are
// theirs, never the residual's.** Counting only `OK` would hand a live manager's rows to
// the residual bucket and report them as unowned.
var liveStates = map[string]bool{"OK": true, "WORKING": true, "IDLE": true}

// LiveSlugs is the slugs whose manager loop is live.
//
// ⚠️ **Shelled out, never imported:** `--check` writes `liveness-notified.json`, and this
// view writes nothing. Importing would give a read-only report a write side effect.
func LiveSlugs(
	cadences []string, liveness func(slug string) (map[string]any, bool),
) map[string]bool {
	live := map[string]bool{}
	for _, slug := range cadences {
		view, ok := liveness(slug)
		if !ok {
			continue
		}
		if liveStates[rawText(view["state"])] {
			live[slug] = true
		}
	}
	return live
}
