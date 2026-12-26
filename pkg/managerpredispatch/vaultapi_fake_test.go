// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package managerpredispatch_test

import (
	"context"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/bborbe/claude-supervisor/pkg"
	"github.com/bborbe/claude-supervisor/pkg/managerpredispatch"
)

// diskVaultAPI serves a fixture vault on disk through the vault-api row shape,
// so a parity case can drive the readers without a running service. It is test
// code: the fixture pages are parsed here, in a _test.go file.
type diskVaultAPI struct {
	root string
}

// wireDiskVaultAPI points the manager-predispatch readers at the fixture vault
// under root for the duration of the test.
func wireDiskVaultAPI(root string) func() {
	previous := managerpredispatch.VaultAPIClient
	managerpredispatch.VaultAPIClient = &diskVaultAPI{root: root}
	return func() { managerpredispatch.VaultAPIClient = previous }
}

var (
	fixtureFrontmatterRe = regexp.MustCompile(`(?s)^---\n(.*?)\n---`)
	fixtureGoalsSection  = regexp.MustCompile(`(?ms)^## Goals\s*\n(.*?)(?:\n## |\n# |\z)`)
	fixtureGoalsItem     = regexp.MustCompile(`^\s*-\s*\[\[(.+?)\]\]`)
	fixtureSessionRe     = regexp.MustCompile(`(?m)^\s*-\s*session_id:\s*(\S+)`)
)

func (d *diskVaultAPI) ListVault(
	_ context.Context,
	kind, vault string,
) ([]pkg.VaultAPIRow, error) {
	folder := map[string]string{"task": "25 Tasks", "goal": "24 Goals", "topic": "23 Topics"}[kind]
	dir := filepath.Join(d.root, vault, folder)
	entries, err := os.ReadDir(dir)
	if err != nil {
		// A missing tasks dir is the fixture's "unreadable tracked set": the
		// disk reader failed open on it, so the fake returns the error too.
		return nil, err
	}
	rows := make([]pkg.VaultAPIRow, 0, len(entries))
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".md") {
			continue
		}
		raw, readErr := os.ReadFile(filepath.Join(dir, entry.Name()))
		if readErr != nil {
			continue
		}
		block := fixtureBlock(string(raw))
		if block == "" {
			// A page with no frontmatter is not a vault page; the index drops it.
			continue
		}
		name := strings.TrimSuffix(entry.Name(), ".md")
		info, statErr := os.Stat(filepath.Join(dir, entry.Name()))
		var updatedAt *time.Time
		if statErr == nil {
			mtime := info.ModTime()
			updatedAt = &mtime
		}
		row := pkg.VaultAPIRow{
			ID:              name,
			Title:           name,
			Path:            folder + "/" + entry.Name(),
			Vault:           vault,
			Status:          fixtureScalar(block, "status"),
			Phase:           fixtureScalar(block, "phase"),
			DeferDate:       fixtureDeferDate(block),
			SessionID:       strings.Trim(fixtureScalar(block, "claude_session_id"), `'"`),
			Goals:           fixtureList(block, "goals"),
			BlockedBy:       fixtureList(block, "blocked_by"),
			Flag:            fixtureFlag(block),
			FlagSetBy:       fixtureScalar(block, "flag_set_by"),
			ApprovedAt:      fixtureScalar(block, "approved_at"),
			Assignee:        fixtureScalar(block, "assignee"),
			PageType:        fixtureScalar(block, "page_type"),
			MetricsSessions: fixtureMetricsSessions(block),
			UpdatedAt:       updatedAt,
		}
		rows = append(rows, row)
	}
	return rows, nil
}

func (d *diskVaultAPI) Page(
	_ context.Context,
	kind, id, vault string,
) (pkg.VaultAPIPage, error) {
	folder := map[string]string{"task": "25 Tasks", "goal": "24 Goals", "topic": "23 Topics"}[kind]
	dir := filepath.Join(d.root, vault, folder)
	entries, err := os.ReadDir(dir)
	if err != nil {
		return pkg.VaultAPIPage{}, nil
	}
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".md") {
			continue
		}
		title := strings.TrimSuffix(entry.Name(), ".md")
		if title != id && title != strings.TrimSuffix(filepath.Base(id), ".md") {
			continue
		}
		raw, readErr := os.ReadFile(filepath.Join(dir, entry.Name()))
		if readErr != nil {
			continue
		}
		text := string(raw)
		return pkg.VaultAPIPage{
			Body:           text,
			Members:        fixtureMembers(text),
			LastAutoResume: fixtureScalar(fixtureBlock(text), "last_auto_resume"),
		}, nil
	}
	return pkg.VaultAPIPage{}, nil
}

func fixtureBlock(text string) string {
	text = strings.ReplaceAll(text, "\r\n", "\n")
	text = strings.ReplaceAll(text, "\r", "\n")
	match := fixtureFrontmatterRe.FindStringSubmatch(text)
	if match == nil {
		return ""
	}
	return match[1]
}

// fixtureDeferDate renders the page's defer_date the way vault-api's TaskItem
// does: a *time.Time marshalled as RFC3339.
func fixtureDeferDate(block string) string {
	raw := fixtureScalar(block, "defer_date")
	if raw == "" {
		return ""
	}
	for _, layout := range []string{"2006-01-02", time.RFC3339, time.RFC3339Nano} {
		if parsed, err := time.Parse(layout, raw); err == nil {
			return parsed.UTC().Format(time.RFC3339)
		}
	}
	return raw
}

func fixtureScalar(block, key string) string {
	match := regexp.MustCompile(`(?m)^` + regexp.QuoteMeta(key) + `:\s*(.+)$`).FindStringSubmatch(block)
	if match == nil {
		return ""
	}
	value := strings.TrimSpace(match[1])
	value = strings.Trim(value, `"`)
	value = strings.Trim(value, `'`)
	return value
}

func fixtureFlag(block string) bool {
	switch fixtureScalar(block, "flag") {
	case "true", "True", "TRUE", "yes", "Yes", "YES", "on", "On", "ON", "y", "Y":
		return true
	}
	return false
}

func fixtureList(block, key string) []string {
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

func fixtureMetricsSessions(block string) []string {
	start := strings.Index(block, "metrics_sessions:")
	if start < 0 {
		return nil
	}
	rest := block[start:]
	out := []string{}
	for _, match := range fixtureSessionRe.FindAllStringSubmatch(rest, -1) {
		sid := strings.Trim(match[1], `'"`)
		if sid != "" {
			out = append(out, sid)
		}
	}
	return out
}

func fixtureMembers(text string) []string {
	match := fixtureGoalsSection.FindStringSubmatch(text)
	if match == nil {
		return []string{}
	}
	members := []string{}
	for _, line := range strings.Split(match[1], "\n") {
		if hit := fixtureGoalsItem.FindStringSubmatch(line); hit != nil {
			members = append(members, strings.TrimSpace(hit[1]))
		}
	}
	return members
}
