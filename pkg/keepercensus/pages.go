// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

// Package keepercensus is the Go home of `scripts/keeper-census.py` — the fleet
// round's keeper census (every live session has exactly one keeper).
//
// This file is slice 1: the page reads (`_read`, `page_dirs`, `scan`) through
// vault-api's typed rows. The parity rows in testdata/pages_golden.jsonl were
// captured from the Python by testdata/capture_pages.py before the port existed.
package keepercensus

import (
	"context"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"

	"github.com/bborbe/errors"

	"github.com/bborbe/claude-supervisor/pkg"
)

// VaultAPI is the vault-api surface the census reads pages through: a vault's
// topic, goal and task rows and a topic's declared goal members.
// HTTPVaultAPIClient satisfies it.
type VaultAPI interface {
	ListVault(ctx context.Context, kind, vault string) ([]pkg.VaultAPIRow, error)
	Page(ctx context.Context, kind, id, vault string) (pkg.VaultAPIPage, error)
}

// Page directory names, newest naming first — the satellite vaults still carry
// the pre-2026-09-13 layer names.
var (
	// TopicDirs are the topic page directories.
	TopicDirs = []string{"23 Topics", "22 Topics"}
	// GoalDirs are the goal page directories.
	GoalDirs = []string{"24 Goals", "23 Goals"}
	// TaskDirs are the task page directories.
	TaskDirs = []string{"25 Tasks", "24 Tasks"}
)

// pageKinds are the page kinds the census scans, in scan order, with the page
// directories each kind lives under.
var pageKinds = []struct {
	kind string
	dirs []string
}{
	{"topic", TopicDirs},
	{"goal", GoalDirs},
	{"task", TaskDirs},
}

// TerminalStatuses are the page statuses a census skips.
var TerminalStatuses = map[string]bool{"completed": true, "aborted": true}

// nullValues are YAML's spellings of "nothing" — read as a literal, `null` joins
// every such page into one row.
var nullValues = map[string]bool{"": true, "~": true, "null": true, "none": true, "nil": true}

// Read returns a file's text, or "" when it cannot be read — the port of
// `keeper-census.py`'s `_read()`.
func Read(path string) string {
	raw, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	return string(raw)
}

var linkTargetRE = regexp.MustCompile(`\[\[([^\]|#]+)`)

// linkNames returns the wikilink targets of a list of frontmatter entries —
// the `topics:` entries a vault-api row carries.
func linkNames(entries []string) []string {
	out := []string{}
	for _, entry := range entries {
		for _, match := range linkTargetRE.FindAllStringSubmatch(entry, -1) {
			out = append(out, match[1])
		}
	}
	return out
}

// PageDirs returns the page directories that exist under `vault` — the census's
// own layout probe. The port of `keeper-census.py`'s `page_dirs()`.
func PageDirs(vault string) []string {
	names := make([]string, 0, len(TopicDirs)+len(GoalDirs)+len(TaskDirs))
	names = append(names, TopicDirs...)
	names = append(names, GoalDirs...)
	names = append(names, TaskDirs...)
	out := make([]string, 0, len(names))
	for _, name := range names {
		path := filepath.Join(vault, name)
		if info, err := os.Stat(path); err == nil && info.IsDir() {
			out = append(out, path)
		}
	}
	return out
}

// PageKey identifies a page by kind and name.
type PageKey struct {
	Kind string
	Name string
}

// Page is one non-terminal vault page as the census reads it.
type Page struct {
	Kind   string
	Name   string
	Sids   []string
	Status string
	Phase  string
	Goals  []string
	Topics []string
	// Row is the vault-api row the page was read from — the flag and defer
	// predicates read its typed fields rather than the page's text.
	Row pkg.VaultAPIRow
}

// ScanResult is what `Scan` returns.
type ScanResult struct {
	Pages     []*Page
	BySession map[string][]*Page
	// BySessionOrder is the order sessions were first seen while scanning —
	// Python's `by_session` dict insertion order.
	BySessionOrder []string
	ByName         map[PageKey]*Page
	GoalTopics     map[string][]string
}

// Scan reads every non-terminal page of `vault` through vault-api, its session
// ids and the topic→goal edges — the port of `keeper-census.py`'s `scan()`.
//
// `ByName` indexes every non-terminal page ("no such page" must not read like "a
// page with no session id"); `BySession` indexes only pages that record one.
func Scan(
	ctx context.Context,
	vault string,
	client VaultAPI,
	vaults pkg.VaultLister,
) (ScanResult, error) {
	result := ScanResult{
		BySession:  map[string][]*Page{},
		ByName:     map[PageKey]*Page{},
		GoalTopics: map[string][]string{},
	}
	vaultConfig, err := pkg.VaultForPath(ctx, vaults, vault)
	if err != nil {
		return result, errors.Wrapf(ctx, err, "resolve vault %s", vault)
	}
	rowsByKind := map[string][]pkg.VaultAPIRow{}
	for _, kd := range pageKinds {
		rows, listErr := client.ListVault(ctx, kd.kind, vaultConfig.Name)
		if listErr != nil {
			return result, errors.Wrapf(
				ctx, listErr, "list %s rows of vault %s", kd.kind, vaultConfig.Name,
			)
		}
		rowsByKind[kd.kind] = rows
	}
	for _, kd := range pageKinds {
		for _, row := range rowsInDir(rowsByKind[kd.kind], kd.dirs) {
			page, ok := pageFromRow(kd.kind, row)
			if !ok {
				continue
			}
			result.Pages = append(result.Pages, page)
			key := PageKey{Kind: kd.kind, Name: page.Name}
			if _, exists := result.ByName[key]; !exists {
				result.ByName[key] = page
			}
			for _, sid := range page.Sids {
				if _, seen := result.BySession[sid]; !seen {
					result.BySessionOrder = append(result.BySessionOrder, sid)
				}
				result.BySession[sid] = append(result.BySession[sid], page)
			}
			if kd.kind == "topic" {
				members, pageErr := client.Page(ctx, "topic", row.ID, vaultConfig.Name)
				if pageErr != nil {
					return result, errors.Wrapf(ctx, pageErr, "read topic %s", page.Name)
				}
				for _, goal := range members.Members {
					result.GoalTopics[goal] = append(result.GoalTopics[goal], page.Name)
				}
			}
		}
	}
	// A goal's `topics:` frontmatter is the declaring side that survives its topic
	// page being archived, so it is unioned with the topic's own `## Goals` list
	// rather than replacing it.
	for _, page := range result.Pages {
		if page.Kind != "goal" {
			continue
		}
		for _, topic := range page.Topics {
			if !slices.Contains(result.GoalTopics[page.Name], topic) {
				result.GoalTopics[page.Name] = append(result.GoalTopics[page.Name], topic)
			}
		}
	}
	return result, nil
}

// rowsInDir returns the rows whose page sits directly in one of the kind's page
// directories, ordered by directory then page file name — the order a directory
// walk produced. A row with no path is placed in the kind's first directory so
// pageNameFromRow's title fallback can name it.
func rowsInDir(rows []pkg.VaultAPIRow, dirs []string) []pkg.VaultAPIRow {
	order := make(map[string]int, len(dirs))
	for i, dir := range dirs {
		order[dir] = i
	}
	out := make([]pkg.VaultAPIRow, 0, len(rows))
	for _, row := range rows {
		if _, ok := order[rowDir(row, dirs[0])]; ok {
			out = append(out, row)
		}
	}
	sort.SliceStable(out, func(i, j int) bool {
		leftDir := order[rowDir(out[i], dirs[0])]
		rightDir := order[rowDir(out[j], dirs[0])]
		if leftDir != rightDir {
			return leftDir < rightDir
		}
		left := filepath.Base(filepath.FromSlash(out[i].Path))
		right := filepath.Base(filepath.FromSlash(out[j].Path))
		return left < right
	})
	return out
}

// rowDir is the vault-relative directory a row's page sits in; a row with no
// path falls back to fallback. A leading slash is ignored.
func rowDir(row pkg.VaultAPIRow, fallback string) string {
	if row.Path == "" {
		return fallback
	}
	path := strings.TrimPrefix(row.Path, "/")
	return filepath.ToSlash(filepath.Clean(filepath.Dir(filepath.FromSlash(path))))
}

// pageNameFromRow is the page's filename without `.md`, falling back to the
// row's title when the index serves no path — the same rule the other
// row-keyed readers use.
func pageNameFromRow(row pkg.VaultAPIRow) string {
	if row.Path == "" {
		return row.Title
	}
	return strings.TrimSuffix(filepath.Base(filepath.FromSlash(row.Path)), ".md")
}

// pageFromRow turns one vault-api row into the census's Page, or ok=false when
// the page is terminal (skipped by the census).
func pageFromRow(kind string, row pkg.VaultAPIRow) (*Page, bool) {
	status := strings.TrimSpace(row.Status)
	if TerminalStatuses[status] {
		return nil, false
	}
	page := &Page{
		Kind:   kind,
		Name:   pageNameFromRow(row),
		Sids:   sessionIDsFromRow(row),
		Status: status,
		Phase:  strings.TrimSpace(row.Phase),
		Goals:  []string{},
		Topics: []string{},
		Row:    row,
	}
	if kind == "task" {
		if goals := pkg.GoalNamesFromRow(row.Goals); goals != nil {
			page.Goals = goals
		}
	}
	if kind == "goal" {
		page.Topics = linkNames(row.Topics)
	}
	return page, true
}

// sessionIDsFromRow returns every session id the page records — the row's
// `claude_session_id` plus each `metrics_sessions` entry — sorted.
//
// ⚠️ This is the JOIN (which live session is this page?), never an ownership read:
// ownership is `VerdictOf`, and the manager a goal or topic page records is
// `pageSessionID`. Do not let a second ownership decision grow here.
func sessionIDsFromRow(row pkg.VaultAPIRow) []string {
	ids := map[string]struct{}{}
	add := func(value string) {
		value = strings.Trim(strings.TrimSpace(value), `'"`)
		if value == "" || nullValues[strings.ToLower(value)] {
			return
		}
		ids[value] = struct{}{}
	}
	add(row.SessionID)
	for _, id := range row.MetricsSessions {
		add(id)
	}
	out := make([]string, 0, len(ids))
	for id := range ids {
		out = append(out, id)
	}
	sort.Strings(out)
	return out
}
