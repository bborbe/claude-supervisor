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
	"slices"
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
		// vault-api renders a timestamp it decoded as a YAML date through Go's
		// time.Time.String(): `approved_at` arrives as
		// "2026-12-04 18:39:41.913507 +0100 +0100" and `created_date` as
		// "2026-11-24 00:00:00 +0000 UTC". The raw page carries RFC3339, so the
		// row-served spelling must parse to the same instant or every approved row
		// is dropped by the caller's unparseable-timestamp rule.
		"2006-01-02 15:04:05.999999999 -0700 MST",
		"2006-01-02 15:04:05.999999999 -0700 -0700",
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

// identifiersByName maps task_identifier to task name over every task row.
func identifiersByName(rows []pkg.VaultAPIRow) map[string]string {
	out := map[string]string{}
	for _, row := range rows {
		if row.TaskIdentifier != "" {
			out[row.TaskIdentifier] = taskNameFromRow(row)
		}
	}
	return out
}

// taskNameFromRow is the page's filename without `.md`, falling back to the title.
func taskNameFromRow(row pkg.VaultAPIRow) string {
	if row.Path != "" {
		return strings.TrimSuffix(filepath.Base(row.Path), ".md")
	}
	return row.Title
}

// optionalField reads a typed row field as the optional string the JSON output
// carries: nil when the page carries no value.
func optionalField(value string) *string {
	if value == "" {
		return nil
	}
	return &value
}

// approvalInstant is pkg.ApprovalInstant over a typed row: the raw timestamp the
// approval took effect at, or nil when the row is not approved. A `legacy` flag
// predates `flag_set_at` and returns "" — the caller picks its fallback.
func approvalInstant(row pkg.VaultAPIRow) *string {
	if row.ApprovedAt != "" {
		at := row.ApprovedAt
		return &at
	}
	if row.Flag && slices.Contains(pkg.OpeningActors, row.FlagSetBy) {
		if row.FlagSetAt != nil {
			at := row.FlagSetAt.UTC().Format(time.RFC3339Nano)
			return &at
		}
		empty := ""
		return &empty
	}
	return nil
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
	rows     []pkg.VaultAPIRow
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

// collect returns every approved-not-started row, oldest first, from the vault's
// typed task rows. The caller reads the rows through vault-api; an outage is
// handled there as an error, never as an empty vault.
func collect(o collectOptions) ([]Row, error) {
	rows := []Row{}
	apiRows := make([]pkg.VaultAPIRow, len(o.rows))
	copy(apiRows, o.rows)
	sort.SliceStable(apiRows, func(i, j int) bool {
		return taskNameFromRow(apiRows[i]) < taskNameFromRow(apiRows[j])
	})
	for _, apiRow := range apiRows {
		instant := approvalInstant(apiRow)
		if instant == nil {
			continue
		}
		approved := parseISO(instant)
		if approved == nil {
			if apiRow.ApprovedAt != "" {
				continue
			}
			approved = parseISO(apiRow.CreatedDate)
			if approved == nil {
				mtime, ok := taskFileMtime(o.tasksDir, apiRow)
				if !ok {
					continue
				}
				approved = &mtime
			}
		}
		if !LiveStatuses[apiRow.Status] {
			continue
		}
		sid := strings.ToLower(strings.TrimSpace(apiRow.SessionID))
		if sid != "" && o.liveIDs[sid] {
			continue
		}
		goals := apiRow.Goals
		if goals == nil {
			goals = []string{}
		}
		row := Row{
			Name:              taskNameFromRow(apiRow),
			ApprovedAt:        pythonISO(*approved),
			AgeSeconds:        pythonFloat(o.now.Sub(*approved).Seconds()),
			Manager:           o.managerFor(goals, optionalField(apiRow.ManagedBy)),
			Class:             NeverStarted,
			Assignee:          optionalField(apiRow.Assignee),
			Role:              optionalField(apiRow.Role),
			TaskIdentifier:    optionalField(apiRow.TaskIdentifier),
			Goals:             goals,
			ManagerAtApproval: optionalField(apiRow.ManagerAtApproval),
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

// taskFileMtime is the page file's own mtime — the legacy-flag approval fallback
// the disk reader used. vault-api's UpdatedAt is the index-build stamp, not the
// page mtime (pkg/vaultapi_client.go documents it), so the file is stat-ed here.
// A page that cannot be stat-ed is skipped, the same answer the disk reader gave.
func taskFileMtime(tasksDir string, row pkg.VaultAPIRow) (time.Time, bool) {
	name := filepath.Base(row.Path)
	if row.Path == "" || name == "." || name == string(filepath.Separator) {
		name = taskNameFromRow(row) + ".md"
	}
	info, err := os.Stat(filepath.Join(tasksDir, name))
	if err != nil {
		return time.Time{}, false
	}
	return info.ModTime().UTC(), true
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
