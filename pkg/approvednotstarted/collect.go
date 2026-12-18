// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package approvednotstarted

import (
	"encoding/json"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/bborbe/claude-supervisor/pkg"
	"github.com/bborbe/claude-supervisor/pkg/fleetboard"
	"github.com/bborbe/claude-supervisor/pkg/statehome"
)

const (
	// TickMinutes is the one tick both callers agree on.
	TickMinutes = 30
	// NeverStarted is a row with no claude_session_id.
	NeverStarted = "never_started"
	// Orphaned is a row whose recorded session is not live.
	Orphaned = "orphaned"
)

// LiveStatuses are the non-terminal scheduling states.
var LiveStatuses = map[string]bool{"next": true, "todo": true, "in_progress": true, "": true}

// classLabels is the human label per class.
var classLabels = map[string]string{
	NeverStarted: "never started",
	Orphaned:     "orphaned",
}

var frontmatterRe = regexp.MustCompile(`(?s)^---\n(.*?)\n---\n`)

// frontmatter returns the frontmatter block, or "" when the file has none.
func frontmatter(text string) string {
	text = strings.ReplaceAll(text, "\r\n", "\n")
	text = strings.ReplaceAll(text, "\r", "\n")
	match := frontmatterRe.FindStringSubmatch(text)
	if match == nil {
		return ""
	}
	return match[1]
}

// field returns the first value of a scalar frontmatter key, or nil.
func field(block, key string) *string {
	pattern := regexp.MustCompile(`(?m)^` + regexp.QuoteMeta(key) + `:\s*(.+)$`)
	match := pattern.FindStringSubmatch(block)
	if match == nil {
		return nil
	}
	value := strings.TrimSpace(match[1])
	value = strings.Trim(value, `"`)
	value = strings.Trim(value, `'`)
	return &value
}

// listField returns the items of a YAML block list under key, or [].
func listField(block, key string) []string {
	out := []string{}
	collecting := false
	heading := regexp.MustCompile(`^` + regexp.QuoteMeta(key) + `:\s*$`)
	item := regexp.MustCompile(`^\s+-\s+(.*)$`)
	for _, line := range strings.Split(block, "\n") {
		line = strings.TrimSuffix(line, "\r")
		if heading.MatchString(line) {
			collecting = true
			continue
		}
		if collecting {
			if match := item.FindStringSubmatch(line); match != nil {
				value := strings.TrimSpace(match[1])
				value = strings.Trim(value, `"`)
				value = strings.Trim(value, `'`)
				out = append(out, value)
			} else if strings.TrimSpace(line) != "" && !strings.HasPrefix(line, " ") {
				break
			}
		}
	}
	return out
}

// parseISO parses an ISO-8601 frontmatter date, or nil when absent/unparseable.
func parseISO(value *string) *time.Time {
	if value == nil || *value == "" {
		return nil
	}
	text := strings.TrimSpace(*value)
	text = strings.Trim(text, `"`)
	text = strings.Trim(text, `'`)
	if strings.HasSuffix(text, "Z") {
		text = strings.TrimSuffix(text, "Z") + "+00:00"
	}
	layouts := []string{
		time.RFC3339Nano,
		"2006-01-02 15:04:05.999999999Z07:00",
		"2006-01-02T15:04:05.999999999",
		"2006-01-02 15:04:05.999999999",
		"2006-01-02",
	}
	for _, layout := range layouts {
		if parsed, err := time.Parse(layout, text); err == nil {
			return &parsed
		}
	}
	return nil
}

// claimsPath resolves the task-claim ledger path.
func claimsPath() string {
	if env := os.Getenv("SUPERVISOR_TASK_CLAIMS"); env != "" {
		return env
	}
	if dir := statehome.ServiceStateDir("task-claims.json"); dir != "" {
		return dir
	}
	return "~/.claude/state/task-claims.json"
}

// legacyClaimsPath is the pre-move ledger, read only when the moved file is
// missing and no explicit override was set. Empty disables the fallback.
func legacyClaimsPath() string {
	if os.Getenv("SUPERVISOR_TASK_CLAIMS") != "" {
		return ""
	}
	home, err := statehome.HomeDir()
	if err != nil || home == "" {
		return ""
	}
	return filepath.Join(home, ".claude", "state", "task-claims.json")
}

// loadClaims returns the claim ledger for this vault keyed by task name. ok=false
// is an unreadable ledger (never "no claims"); an absent file is the empty ledger.
func loadClaims(tasksDir string) (map[string]any, bool) {
	raw, err := os.ReadFile(claimsPath())
	if err != nil && os.IsNotExist(err) {
		if legacy := legacyClaimsPath(); legacy != "" && legacy != claimsPath() {
			if legacyRaw, legacyErr := os.ReadFile(legacy); legacyErr == nil {
				raw, err = legacyRaw, nil
			} else if !os.IsNotExist(legacyErr) {
				return nil, false
			}
		}
	}
	if err != nil {
		if os.IsNotExist(err) {
			return map[string]any{}, true
		}
		return nil, false
	}
	var data any
	if err := json.Unmarshal(raw, &data); err != nil {
		return nil, false
	}
	object, ok := data.(map[string]any)
	if !ok {
		return nil, false
	}
	claims, ok := object["claims"].(map[string]any)
	if !ok {
		return nil, false
	}
	absTasks, err := filepath.Abs(tasksDir)
	if err != nil {
		absTasks = tasksDir
	}
	vault := filepath.Base(filepath.Dir(absTasks))
	out := map[string]any{}
	for _, value := range claims {
		entry, ok := value.(map[string]any)
		if !ok {
			continue
		}
		entryVault, _ := entry["vault"].(string)
		if filepath.Base(entryVault) != vault {
			continue
		}
		task, _ := entry["task"].(string)
		task = strings.Join(strings.Fields(task), " ")
		if task != "" {
			out[task] = entry
		}
	}
	return out, true
}

// identifiersByName maps task_identifier to task name over every task file.
func identifiersByName(tasksDir string) map[string]string {
	out := map[string]string{}
	entries, err := os.ReadDir(tasksDir)
	if err != nil {
		return out
	}
	for _, entry := range entries {
		name := entry.Name()
		if !strings.HasSuffix(name, ".md") {
			continue
		}
		raw, err := os.ReadFile(filepath.Join(tasksDir, name))
		if err != nil {
			continue
		}
		ident := field(frontmatter(string(raw)), "task_identifier")
		if ident != nil && *ident != "" {
			out[*ident] = strings.TrimSuffix(name, ".md")
		}
	}
	return out
}

// Row is one approved-not-started row.
type Row struct {
	Name              string      `json:"name"`
	ApprovedAt        string      `json:"approved_at"`
	AgeSeconds        pythonFloat `json:"age_seconds"`
	Manager           *string     `json:"manager"`
	Class             string      `json:"class"`
	Assignee          *string     `json:"assignee"`
	Role              *string     `json:"role"`
	TaskIdentifier    *string     `json:"task_identifier"`
	Goals             []string    `json:"goals"`
	ManagerAtApproval *string     `json:"manager_at_approval"`
	Claim             any         `json:"claim"`
}

// collectOptions are the readers one collect pass composes.
type collectOptions struct {
	tasksDir string
	liveIDs  map[string]bool
	now      time.Time
	claims   map[string]any
	claimsOK bool
	index    *fleetboard.VaultIndex
	registry fleetboard.Registry
	colours  map[string]string
	slugs    map[string]bool
	cache    map[string]string
}

// subjectTitle strips brackets and whitespace from a goal link or title.
func subjectTitle(value string) string {
	value = strings.TrimSpace(value)
	value = strings.Trim(value, "[]")
	return strings.TrimSpace(value)
}

// managerFor resolves the live manager for a row's subjects, memoised per title.
func (o *collectOptions) managerFor(goals []string, managedBy *string) *string {
	subjects := []string{}
	if managedBy != nil && *managedBy != "" {
		subjects = append(subjects, *managedBy)
	}
	subjects = append(subjects, goals...)
	for _, subject := range subjects {
		title := subjectTitle(subject)
		if title == "" {
			continue
		}
		name, cached := o.cache[title]
		if !cached {
			name, _ = fleetboard.ManagerForGoal(title, o.index, o.registry, o.colours, o.slugs, map[string][]string{})
			o.cache[title] = name
		}
		if name != "" {
			return &name
		}
	}
	return nil
}

// collect returns every approved-not-started row, oldest first. An unreadable
// tasks directory is an error, never an empty result.
func collect(o collectOptions) ([]Row, error) {
	rows := []Row{}
	entries, err := os.ReadDir(o.tasksDir)
	if err != nil {
		return nil, err
	}
	names := make([]string, 0, len(entries))
	for _, entry := range entries {
		if strings.HasSuffix(entry.Name(), ".md") {
			names = append(names, entry.Name())
		}
	}
	sort.Strings(names)
	for _, entry := range names {
		path := filepath.Join(o.tasksDir, entry)
		raw, err := os.ReadFile(path)
		if err != nil {
			continue
		}
		block := frontmatter(string(raw))
		if block == "" {
			continue
		}
		instant := pkg.ApprovalInstant(&block, "task")
		if instant == nil {
			continue
		}
		approved := parseISO(instant)
		if approved == nil {
			if approvedAt := field(block, "approved_at"); approvedAt != nil && *approvedAt != "" {
				continue
			}
			approved = parseISO(field(block, "created_date"))
			if approved == nil {
				info, statErr := os.Stat(path)
				if statErr != nil {
					continue
				}
				mtime := info.ModTime().UTC()
				approved = &mtime
			}
		}
		status := ""
		if value := field(block, "status"); value != nil {
			status = *value
		}
		if !LiveStatuses[status] {
			continue
		}
		sid := ""
		if value := field(block, "claude_session_id"); value != nil {
			sid = strings.ToLower(strings.TrimSpace(*value))
		}
		if sid != "" && o.liveIDs[sid] {
			continue
		}
		goals := listField(block, "goals")
		row := Row{
			Name:              strings.TrimSuffix(entry, ".md"),
			ApprovedAt:        pythonISO(*approved),
			AgeSeconds:        pythonFloat(o.now.Sub(*approved).Seconds()),
			Manager:           o.managerFor(goals, field(block, "managed_by")),
			Class:             NeverStarted,
			Assignee:          field(block, "assignee"),
			Role:              field(block, "role"),
			TaskIdentifier:    field(block, "task_identifier"),
			Goals:             goals,
			ManagerAtApproval: field(block, "manager_at_approval"),
			Claim:             nil,
		}
		if sid != "" {
			row.Class = Orphaned
		}
		if !o.claimsOK {
			row.Claim = "unknown"
		} else if claim, ok := o.claims[row.Name]; ok {
			row.Claim = claim
		}
		rows = append(rows, row)
	}
	sort.SliceStable(rows, func(i, j int) bool {
		return rows[i].AgeSeconds > rows[j].AgeSeconds
	})
	return rows, nil
}

// pythonISO renders a time like Python's aware datetime.isoformat(): six
// microsecond digits when non-zero (trailing zeros kept), then the offset.
func pythonISO(t time.Time) string {
	text := t.Format("2006-01-02T15:04:05")
	if micros := t.Nanosecond() / 1000; micros != 0 {
		text += fmt.Sprintf(".%06d", micros)
	}
	return text + t.Format("-07:00")
}

// split returns (never_started, orphaned), each counted on its own predicate.
func split(rows []Row) (int, int) {
	never, orphaned := 0, 0
	for _, row := range rows {
		switch row.Class {
		case NeverStarted:
			never++
		case Orphaned:
			orphaned++
		}
	}
	return never, orphaned
}

// splitLine renders the class split beneath the head line.
func splitLine(never, orphaned any) string {
	return "  never started: " + formatAny(never) + " → open · orphaned: " + formatAny(orphaned) + " → reopen"
}

// formatAny renders an int or a string.
func formatAny(value any) string {
	return fmt.Sprint(value)
}

// formatAge renders 45m / 7h35m / 2d3h.
func formatAge(seconds float64) string {
	minutes := int(math.Max(0, math.Trunc(seconds))) / 60
	if minutes < 60 {
		return strconv.Itoa(minutes) + "m"
	}
	hours := minutes / 60
	minutes = minutes % 60
	if hours < 24 {
		return strconv.Itoa(hours) + "h" + fmt.Sprintf("%02d", minutes) + "m"
	}
	days := hours / 24
	hours = hours % 24
	return strconv.Itoa(days) + "d" + strconv.Itoa(hours) + "h"
}

// render returns the round's text (without the trailing newline print adds).
func render(rows []Row, tickMinutes int) string {
	if len(rows) == 0 {
		return "approved, not started: 0\n" + splitLine(0, 0)
	}
	oldest := rows[0]
	never, orphaned := split(rows)
	lines := []string{
		"approved, not started: " + strconv.Itoa(len(rows)) + " · oldest " +
			formatAge(float64(oldest.AgeSeconds)) + " (" + oldest.Name + ")",
		splitLine(never, orphaned),
	}
	over := []Row{}
	for _, row := range rows {
		if float64(row.AgeSeconds) > float64(tickMinutes*60) {
			over = append(over, row)
		}
	}
	if len(over) == 0 {
		return strings.Join(lines, "\n")
	}
	lines = append(lines, "  over one tick ("+strconv.Itoa(tickMinutes)+"m):")
	for _, row := range over {
		manager := "unmanaged"
		if row.Manager != nil && *row.Manager != "" {
			manager = *row.Manager
		}
		label := classLabels[row.Class]
		if label == "" {
			label = "unclassified"
		}
		lines = append(lines, "    · "+row.Name+" — "+formatAge(float64(row.AgeSeconds))+" — "+label+" — manager "+manager)
	}
	return strings.Join(lines, "\n")
}
