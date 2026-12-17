// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package sweepgate

import (
	"strconv"
	"strings"
	"time"
)

// TaskRow is one task as a vault index lists it — the projection a list
// endpoint serves, with no body and no field the index does not project.
//
// It is a plain struct rather than a `map[string]any` so the fields a row MUST
// carry are named here once. A renamed upstream field then fails to compile at
// the mapping site, instead of decoding to its Go zero value and silently
// opening the wrong rows.
type TaskRow struct {
	// ID is the index's own row id, which is how the body and the fields the
	// list projection omits are read back.
	ID string
	// Name is the page's filename without `.md`, NOT its `title:`.
	//
	// Admission and the vault-wide status map both key on the filename: a member
	// name in `goals:` is a filename, and `statuses[task.Name]` is looked up by a
	// `blocked_by` entry, which is also a filename. A title that differed by one
	// character would silently drop the row.
	Name string
	// Status and Phase are the page's frontmatter values.
	Status string
	Phase  string
	// Flag and FlagSetBy are the raw `flag:` and `flag_set_by:`, kept apart
	// because the operator-flag rule needs both — a `flag: true` with no operator
	// provenance is not an approval.
	Flag      bool
	FlagSetBy string
	Role      string
	// Mode is the page's raw `mode:`, normalised by TaskFromRow.
	Mode string
	// Session is the page's `claude_session_id`.
	Session string
	// MetricsSessionIDs are the page's `metrics_sessions[].session_id`, in file
	// order. They are kept apart from Session because the row's whole id set is
	// their union, and an index that served only one of the two would silently
	// drop every session recorded in the other.
	MetricsSessionIDs []string
	// Goals are the page's `goals:` entries, already reduced to names.
	Goals []string
	// BlockedBy are the page's `blocked_by:` entries, already reduced to names.
	BlockedBy []string
	// DeferDate and DeclaredWait are the page's frontmatter scalars, unquoted.
	DeferDate    string
	DeclaredWait string
	// ProgressHash and Met are the two body-derived fields. They are populated
	// only when the index serves them on the list projection, which BodyDerived
	// reports.
	//
	// ⚠️ BodyDerived is a SEPARATE flag rather than "ProgressHash != \"\"" because
	// an empty ProgressHash is a real value — the hash of a page with no
	// `# Progress` — and an empty Met would mean "no checkboxes", which the text
	// path spells "—". Inferring completeness from the values would read an
	// index that does not serve them as one that does, and the row would arrive
	// with two blank fields and no body fetch to fill them.
	ProgressHash string
	Met          string
	// BodyDerived reports that this row already carries every field a body read
	// would supply, so a caller need not fetch the page.
	BodyDerived bool
	// Mtime is when the page was last modified.
	//
	// ⚠️ From an index it is the index's COPY of the file mtime, so a stale index
	// reports an older instant — which reads a page as stuck LONGER, never
	// shorter. That direction is the safe one for a stuck verdict, and it is
	// called out here because it is the one field the port can change without any
	// test noticing.
	Mtime time.Time
}

// TaskFromRow builds a shallow Task from one list row.
//
// It is the map-side twin of ParseTaskFrontmatter: same fields, same page, read
// through the index instead of the raw text. The two must agree field for field
// (SC2 diffs them row by row), so the two rules that could drift — mode
// normalisation and the operator-flag predicate — are shared value-level
// functions rather than restated here.
//
// ProgressHash and Met are left zero: they are body-derived, and a list row
// carries no body. A caller that needs them reads the page by ID.
func TaskFromRow(row TaskRow) Task {
	return Task{
		ID:              row.ID,
		Name:            row.Name,
		Status:          row.Status,
		Phase:           row.Phase,
		OperatorFlagged: OperatorFlaggedValue(strconv.FormatBool(row.Flag), row.FlagSetBy),
		Role:            row.Role,
		Mode:            SpawnModeValue(row.Mode),
		Session:         row.Session,
		SessionIDs:      sessionIDSet(row.Session, row.MetricsSessionIDs),
		Goals:           row.Goals,
		BlockedBy:       row.BlockedBy,
		DeferDate:       row.DeferDate,
		DeclaredWait:    row.DeclaredWait,
		ProgressHash:    row.ProgressHash,
		Met:             row.Met,
		BodyDerived:     row.BodyDerived,
		Mtime:           row.Mtime,
	}
}

// TaskWithBody completes a shallow Task with the two body-derived fields a list
// projection may not carry: ProgressHash and Met.
//
// The frontmatter-derived fields stay exactly as the row carried them, so a
// completed row and its shallow form cannot disagree about a field the list
// already answered — the row is the one typed projection, the body only fills
// what the projection omits.
func TaskWithBody(shallow Task, body string) Task {
	shallow.ProgressHash = ProgressHash(body)
	shallow.Met = CheckboxCount(body, "")
	shallow.BodyDerived = true
	return shallow
}

// TaskFromPage builds a complete Task from one page's decoded frontmatter and
// body.
//
// The frontmatter is the YAML map the record endpoint serves, not the raw text,
// so every list-valued field arrives already decoded and every name has to be
// reduced the way FMWikilinks reduces it — see WikilinkTarget, the map-side twin
// of that per-entry handling. A raw map read would compare `[[Name]]` against
// `Name`, match nothing, and drop every row.
//
// name is the page's filename without `.md` (see TaskRow.Name).
func TaskFromPage(name string, frontmatter map[string]any, body string, mtime time.Time) Task {
	return Task{
		ID:              mapScalar(frontmatter, "id"),
		Name:            name,
		Status:          mapScalar(frontmatter, "status"),
		Phase:           mapScalar(frontmatter, "phase"),
		OperatorFlagged: OperatorFlaggedValue(mapScalar(frontmatter, "flag"), mapScalar(frontmatter, "flag_set_by")),
		Role:            mapScalar(frontmatter, "role"),
		Mode:            SpawnModeValue(mapScalar(frontmatter, "mode")),
		Session:         mapSessionID(frontmatter, "claude_session_id"),
		SessionIDs:      sessionIDSet(mapSessionID(frontmatter, "claude_session_id"), mapMetricsSessionIDs(frontmatter)),
		Goals:           mapWikilinks(frontmatter, "goals"),
		BlockedBy:       mapList(frontmatter, "blocked_by"),
		DeferDate:       normaliseDeferDate(mapScalar(frontmatter, "defer_date")),
		DeclaredWait:    trimQuotes(mapScalar(frontmatter, "declared_wait")),
		ProgressHash:    ProgressHash(body),
		Met:             CheckboxCount(body, ""),
		Mtime:           mtime,
	}
}

// SpawnModeValue normalises a row's spawn mode to the two the spawn layer
// accepts.
//
// It is value-level so the text path (`spawnMode`) and the map paths
// (`TaskFromRow`, `TaskFromPage`) cannot become two definitions of one rule.
func SpawnModeValue(raw string) string {
	switch mode := trimQuotes(raw); mode {
	case "headless", "interactive":
		return mode
	default:
		return "interactive"
	}
}

// OperatorFlaggedValue reports whether a row carries the operator's approval.
//
// flag is the raw `flag:` value as text ("true", "True", ""); setBy is
// `flag_set_by:`. Both are value-level so the text and map paths share one
// predicate — the same split SpawnModeValue makes, and for the same reason.
func OperatorFlaggedValue(flag, setBy string) bool {
	truthy := map[string]bool{
		"true": true, "True": true, "TRUE": true,
		"yes": true, "Yes": true, "YES": true,
		"on": true, "On": true, "ON": true, "y": true, "Y": true,
	}
	by := trimQuotes(strings.TrimSpace(setBy))
	return truthy[strings.TrimSpace(flag)] && (by == "operator" || by == "legacy")
}

// sessionIDSet is the row's whole id set: its own `claude_session_id` first,
// then every `metrics_sessions[].session_id`, de-duplicated in first-seen order.
func sessionIDSet(own string, metrics []string) []string {
	out := make([]string, 0, len(metrics)+1)
	seen := make(map[string]bool, len(metrics)+1)
	candidates := metrics
	if own != "" {
		candidates = append([]string{own}, metrics...)
	}
	for _, sid := range candidates {
		if sid == "" || seen[sid] {
			continue
		}
		seen[sid] = true
		out = append(out, sid)
	}
	return out
}

// mapScalar returns one frontmatter value as text.
//
// A decoded YAML map is not a string map: `flag: true` decodes to a bool, a
// `priority: 3` to a float64, an absent key to nil. Rendering each to the text
// the raw-text reader would have seen keeps the two paths comparable — and a nil
// never renders as the string "<nil>", which would compare unequal to every real
// value and read as a field the page does not carry.
func mapScalar(frontmatter map[string]any, key string) string {
	switch value := frontmatter[key].(type) {
	case nil:
		return ""
	case string:
		return value
	case bool:
		return strconv.FormatBool(value)
	case float64:
		return strconv.FormatFloat(value, 'f', -1, 64)
	case int:
		return strconv.Itoa(value)
	case int64:
		return strconv.FormatInt(value, 10)
	case time.Time:
		return value.Format(time.RFC3339)
	default:
		return ""
	}
}

// mapSessionID returns a session id, treating a YAML null as "no id".
func mapSessionID(frontmatter map[string]any, key string) string {
	value := trimQuotes(mapScalar(frontmatter, key))
	if yamlNulls[value] {
		return ""
	}
	return value
}

// mapMetricsSessionIDs returns every `session_id` under `metrics_sessions`.
func mapMetricsSessionIDs(frontmatter map[string]any) []string {
	entries := mapEntries(frontmatter["metrics_sessions"])
	out := make([]string, 0, len(entries))
	for _, entry := range entries {
		if value := mapSessionID(entry, "session_id"); value != "" {
			out = append(out, value)
		}
	}
	return out
}

// mapEntries normalises a decoded YAML list of maps to a slice of maps.
func mapEntries(value any) []map[string]any {
	switch typed := value.(type) {
	case []map[string]any:
		return typed
	case []any:
		out := make([]map[string]any, 0, len(typed))
		for _, entry := range typed {
			if asMap, ok := entry.(map[string]any); ok {
				out = append(out, asMap)
			}
		}
		return out
	default:
		return nil
	}
}

// mapWikilinks returns every entry under key reduced to the name it names.
//
// A scalar value is a shape the vault writes as well as a list: `goals:
// '[[Name]]'` decodes to a plain string, and reading only []any/[]string drops
// every goal on such a page — the map-side twin of FMWikilinks' quoted-scalar
// branch.
func mapWikilinks(frontmatter map[string]any, key string) []string {
	if scalar, ok := frontmatter[key].(string); ok {
		if found := wikilinkRe.FindAllStringSubmatch(scalar, -1); len(found) > 0 {
			return collectGroups(found)
		}
		return splitScalarList(scalar)
	}
	entries := mapStrings(frontmatter[key])
	out := make([]string, 0, len(entries))
	for _, entry := range entries {
		if name := WikilinkTarget(entry); name != "" {
			out = append(out, name)
		}
	}
	return out
}

// mapList returns every entry under key as a plain name.
//
// It mirrors FMList, whose block-list branch strips the quotes and the wikilink
// brackets and then unescapes apostrophes; the decoded map has already lost the
// quotes, so only the bracket and escape handling remains. A scalar value
// (`blocked_by: '[[Name]]'`) is handled the same way FMWikilinks handles it.
func mapList(frontmatter map[string]any, key string) []string {
	if scalar, ok := frontmatter[key].(string); ok {
		if found := wikilinkRe.FindAllStringSubmatch(scalar, -1); len(found) > 0 {
			return collectGroups(found)
		}
		return splitScalarList(scalar)
	}
	entries := mapStrings(frontmatter[key])
	out := make([]string, 0, len(entries))
	for _, entry := range entries {
		item := trimQuotes(strings.TrimSpace(entry))
		if hit := wikilinkRe.FindStringSubmatch(item); hit != nil {
			item = strings.TrimSpace(hit[1])
		}
		if item = UnescapeApostrophes(item); item != "" {
			out = append(out, item)
		}
	}
	return out
}

// mapStrings normalises a decoded YAML list to its string entries.
func mapStrings(value any) []string {
	switch typed := value.(type) {
	case []string:
		return typed
	case []any:
		out := make([]string, 0, len(typed))
		for _, entry := range typed {
			if text, ok := entry.(string); ok {
				out = append(out, text)
			}
		}
		return out
	default:
		return nil
	}
}

// trimQuotes strips the surrounding single or double quotes a YAML scalar may
// carry, which is what every text-path reader does before comparing a value.
func trimQuotes(value string) string {
	return strings.Trim(strings.TrimSpace(value), `'"`)
}

// normaliseDeferDate puts both readers' defer_date on one canonical form.
//
// A bare `defer_date: 2099-01-01` is a STRING to the text reader and a
// `time.Time` to a YAML decoder, so the same page arrives as `2099-01-01` on one
// path and `2099-01-01T00:00:00Z` on the other. The sweep's bucket logic already
// treats the two as one instant (bucket.go strips the date prefix), so the
// difference is invisible to the verdict — but it is visible to the row
// comparison, and a parity criterion that only matched after excluding the field
// would be hiding a real divergence rather than excluding a live-state one.
//
// Only a UTC midnight collapses to the date: a value carrying an offset is a
// real instant the operator wrote, and shortening it would lose the offset that
// distinguishes an hour-precision wait from a whole day.
func normaliseDeferDate(raw string) string {
	trimmed := trimQuotes(raw)
	instant, err := time.Parse(time.RFC3339, trimmed)
	if err != nil {
		return trimmed
	}
	if instant.Equal(instant.Truncate(24*time.Hour)) && instant.Location() == time.UTC {
		return instant.Format("2006-01-02")
	}
	return trimmed
}
