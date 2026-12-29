// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package managerpredispatch

import (
	"context"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"

	"github.com/bborbe/claude-supervisor/pkg"
	"github.com/bborbe/claude-supervisor/pkg/goalsdeclaration"
	"github.com/bborbe/claude-supervisor/pkg/sweepgate"
)

// VaultAPI is the vault-api read seam the page readers use.
type VaultAPI interface {
	ListVault(ctx context.Context, kind, vault string) ([]pkg.VaultAPIRow, error)
	Page(ctx context.Context, kind, id, vault string) (pkg.VaultAPIPage, error)
}

// VaultAPIClient is the seam the readers use.
//
// nil means the default client (VaultAPIClientFromEnv at DefaultVaultAPIURL); a
// spec sets a fake so it can drive a fixture vault without a running service.
var VaultAPIClient VaultAPI

// vaultAPIClient returns the wired client.
func vaultAPIClient() VaultAPI {
	if VaultAPIClient != nil {
		return VaultAPIClient
	}
	return pkg.VaultAPIClientFromEnv(pkg.VaultAPIURL())
}

// vaultNameOf is the vault's configured name: the root directory's basename,
// the convention vault-api's list filter and vault-cli share.
func vaultNameOf(vaultPath string) string {
	return filepath.Base(filepath.Clean(vaultPath))
}

// taskNameFromRow is the page's filename without `.md`, falling back to title.
func taskNameFromRow(row pkg.VaultAPIRow) string {
	if row.Path != "" {
		return strings.TrimSuffix(filepath.Base(row.Path), ".md")
	}
	return row.Title
}

// rowNamed returns the row whose filename or title is name.
func rowNamed(rows []pkg.VaultAPIRow, name string) *pkg.VaultAPIRow {
	for i := range rows {
		if taskNameFromRow(rows[i]) == name || rows[i].Title == name {
			return &rows[i]
		}
	}
	return nil
}

// sessionIDSetFromRow mirrors session_id_set over a typed row: the primary
// claude_session_id plus every metrics_sessions id, deduped, primary first.
func sessionIDSetFromRow(row pkg.VaultAPIRow) []string {
	ids := []string{}
	primary := strings.Trim(row.SessionID, `'"`)
	if primary != "" {
		ids = append(ids, primary)
	}
	for _, raw := range row.MetricsSessions {
		sid := strings.Trim(raw, `'"`)
		if sid == "" || containsString(ids, sid) {
			continue
		}
		ids = append(ids, sid)
	}
	return ids
}

// blockedByText renders a row's typed blocked_by entries as the single string
// the digest and the API output carry. Empty when the page declares none.
func blockedByText(entries []string) string {
	if len(entries) == 0 {
		return ""
	}
	return strings.Join(entries, "\n")
}

// flagText is the task's flag as the raw scalar the digest carries.
func flagText(flag bool) string {
	if flag {
		return "true"
	}
	return ""
}

// taskFromRow builds the gate's task from one vault-api task row.
//
// The two body-derived fields come off the row when the list projection serves
// them; otherwise the page body is read by id. An unreadable page is false, the
// same answer the disk reader gave for an unreadable file.
//
// Mtime is the page file's own mtime, stat-ed here, NOT the row's `updated_at`:
// vault-api's UpdatedAt is the index-build stamp (every row of a vault can
// carry the same few seconds while the pages' mtimes span days — measured
// 2026-12-14), and using it as the page mtime silently breaks idle-stuck
// detection and the frozen quiet-clock. The disk reader stat-ed the file; the
// converted reader keeps that answer.
func taskFromRow(
	ctx context.Context,
	client VaultAPI,
	vault string,
	row pkg.VaultAPIRow,
) (*task, bool) {
	vaultName := vaultNameOf(vault)
	hash := ""
	met := ""
	body := ""
	lastAutoResume := ""
	pageLoaded := false
	if row.ProgressHash != nil && row.Met != nil {
		hash = *row.ProgressHash
		met = *row.Met
	} else {
		page, err := client.Page(ctx, "task", row.ID, vaultName)
		if err != nil {
			return nil, false
		}
		hash = progressHash(page.Body)
		met = checkboxCount(page.Body, "")
		body = page.Body
		lastAutoResume = page.LastAutoResume
		pageLoaded = true
	}
	// A page file that cannot be stat-ed is an unreadable page: false, the same
	// answer the disk reader gave for an unreadable file. A zero mtime would read
	// as "last modified at the epoch" and make idleStuck flag the task at once.
	if row.Path == "" {
		return nil, false
	}
	info, err := os.Stat(filepath.Join(vault, filepath.FromSlash(row.Path)))
	if err != nil {
		return nil, false
	}
	mtime := float64(info.ModTime().UnixNano()) / 1e9
	// A task's log file, when one exists, is the change signal: the progress hash
	// is the log's dated entry body and the change instant is the log file's own
	// mtime, so a worker that logs to its log file no longer looks unchanged.
	name := taskNameFromRow(row)
	logContent, logMtime, hasLog, logErr := pkg.ReadTaskLogFile(vault, name)
	if logErr != nil {
		return nil, false
	}
	if hasLog {
		hash = sweepgate.LogProgressHash(logContent)
		if !logMtime.IsZero() {
			mtime = float64(logMtime.UnixNano()) / 1e9
		}
	}
	return &task{
		ID:             row.ID,
		Name:           name,
		Status:         row.Status,
		Phase:          row.Phase,
		DeferDate:      row.DeferDate,
		Session:        strings.Trim(row.SessionID, `'"`),
		Sessions:       sessionIDSetFromRow(row),
		Goals:          goalsdeclaration.GoalNamesFromEntries(row.Goals),
		ProgressHash:   hash,
		HasLog:         hasLog,
		BlockedBy:      blockedByText(row.BlockedBy),
		Met:            met,
		Flag:           flagText(row.Flag),
		FlagSetBy:      row.FlagSetBy,
		ApprovedAt:     row.ApprovedAt,
		Assignee:       row.Assignee,
		Mtime:          mtime,
		Stopped:        row.Stopped,
		Body:           body,
		LastAutoResume: lastAutoResume,
		PageLoaded:     pageLoaded,
	}, true
}

// goalsSectionRe matches a topic page's `## Goals` heading. A topic whose body
// carries no such section cannot have its membership read — the error the
// subject resolution reports.
var goalsSectionRe = regexp.MustCompile(`(?m)^## Goals\s*$`)

// resolveSubjectFromRows mirrors resolve_subject over typed rows: a goal is a
// row in 24 Goals/, a topic is a row in 23 Topics/ whose page_type is "topic".
func resolveSubjectFromRows(
	ctx context.Context,
	client VaultAPI,
	vault, vaultName, subject string,
) (string, []string, error) {
	goalPath := filepath.Join(vault, "24 Goals", subject+".md")
	topicPath := filepath.Join(vault, "23 Topics", subject+".md")
	goals, err := client.ListVault(ctx, "goal", vaultName)
	if err != nil {
		return "", nil, err
	}
	topics, err := client.ListVault(ctx, "topic", vaultName)
	if err != nil {
		return "", nil, err
	}
	isGoal := rowNamed(goals, subject) != nil
	topicRow := rowNamed(topics, subject)
	isTopic := topicRow != nil && topicRow.PageType == "topic"
	if isGoal && isTopic {
		return "", nil, &subjectError{
			message: "ambiguous subject: both " + goalPath + " and " + topicPath + " resolve",
		}
	}
	if isGoal {
		return "goal", []string{subject}, nil
	}
	if isTopic {
		page, pageErr := client.Page(ctx, "topic", topicRow.ID, vaultName)
		if pageErr != nil {
			return "", nil, pageErr
		}
		if !goalsSectionRe.MatchString(page.Body) {
			return "", nil, &subjectError{message: "no `## Goals` section in " + topicPath}
		}
		members := page.Members
		if members == nil {
			members = []string{}
		}
		return "topic", members, nil
	}
	return "", nil, &subjectError{
		message: "no subject page for " + pyRepr(subject) + " in 24 Goals/ or 23 Topics/",
	}
}

// blockedEntriesFromRow extracts the wikilink targets of a row's blocked_by
// entries, the typed twin of the raw-text reader's blocked_by list parse.
func blockedEntriesFromRow(row pkg.VaultAPIRow) []string {
	out := []string{}
	for _, entry := range row.BlockedBy {
		if hit := wikilinkRe.FindStringSubmatch(entry); hit != nil {
			out = append(out, unescapeScalar(strings.TrimSpace(hit[1])))
		}
	}
	return out
}

// blockedByVerdictFromRow is blocked_by_verdict over typed rows: the blocker's
// status is read off its row instead of parsing the blocker page.
func blockedByVerdictFromRow(
	row pkg.VaultAPIRow,
	byLowerName map[string]pkg.VaultAPIRow,
) blockedVerdict {
	entries := blockedEntriesFromRow(row)
	if len(entries) == 0 && len(row.BlockedBy) > 0 {
		return blockedVerdict{Entries: []string{}, Unmet: []string{unparsedBlocker}, Blocked: true}
	}
	unmet := []string{}
	for _, name := range entries {
		status := ""
		if blocker, ok := byLowerName[strings.ToLower(name+".md")]; ok {
			status = blocker.Status
		} else if blocker, ok := byLowerName[strings.ToLower(name)]; ok {
			status = blocker.Status
		}
		if status != "completed" {
			unmet = append(unmet, name)
		}
	}
	return blockedVerdict{Entries: entries, Unmet: unmet, Blocked: len(unmet) > 0}
}

// taskRowsByName indexes rows by their page filename (with and without `.md`,
// lowercased) the way the old taskIndex indexed the task directory.
func taskRowsByName(rows []pkg.VaultAPIRow) map[string]pkg.VaultAPIRow {
	out := make(map[string]pkg.VaultAPIRow, len(rows)*2)
	for _, row := range rows {
		name := taskNameFromRow(row)
		out[strings.ToLower(name+".md")] = row
		out[strings.ToLower(name)] = row
	}
	return out
}

// sortedTaskNames is the rows' page names, sorted, the order the disk scan
// walked the directory in.
func sortedTaskNames(rows []pkg.VaultAPIRow) []string {
	names := make([]string, 0, len(rows))
	for _, row := range rows {
		names = append(names, taskNameFromRow(row))
	}
	sort.Strings(names)
	return names
}
