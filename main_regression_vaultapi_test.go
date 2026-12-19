// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package main

import (
	"context"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"

	"github.com/bborbe/claude-supervisor/pkg"
)

// regressionFixtureVaultAPI serves a parity-fixture vault tree on disk through
// the vault-api row and page shapes the converted regression readers consume.
// It is test code: the fixture pages are parsed here, in a _test.go file.
type regressionFixtureVaultAPI struct {
	roots map[string]string // vault name -> vault root path
}

func newRegressionFixtureVaultAPI(roots map[string]string) *regressionFixtureVaultAPI {
	return &regressionFixtureVaultAPI{roots: roots}
}

func (f *regressionFixtureVaultAPI) ListAll(
	_ context.Context, kind string,
) ([]pkg.VaultAPIRow, error) {
	return f.rows(kind), nil
}

func (f *regressionFixtureVaultAPI) ListFields(
	_ context.Context, kind string, _ []string,
) ([]pkg.VaultAPIRow, error) {
	return f.rows(kind), nil
}

func (f *regressionFixtureVaultAPI) Page(
	_ context.Context, kind, id, vault string,
) (pkg.VaultAPIPage, error) {
	folder := map[string]string{"task": "25 Tasks", "goal": "24 Goals", "topic": "23 Topics"}[kind]
	root, ok := f.roots[vault]
	if !ok {
		return pkg.VaultAPIPage{}, nil
	}
	entries, err := os.ReadDir(filepath.Join(root, folder))
	if err != nil {
		return pkg.VaultAPIPage{}, nil
	}
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".md") {
			continue
		}
		if strings.TrimSuffix(entry.Name(), ".md") != id {
			continue
		}
		raw, readErr := os.ReadFile(filepath.Join(root, folder, entry.Name()))
		if readErr != nil {
			continue
		}
		text := strings.ReplaceAll(string(raw), "\r\n", "\n")
		fm, body := regressionFixtureSplit(text)
		page := pkg.VaultAPIPage{Body: body}
		if kind == "topic" {
			page.Members = regressionFixtureMembers(body)
		}
		page.Created = regressionFixtureScalar(fm, "created")
		page.ManagerSessionID = regressionFixtureScalar(fm, "manager_session_id")
		return page, nil
	}
	return pkg.VaultAPIPage{}, nil
}

func (f *regressionFixtureVaultAPI) rows(kind string) []pkg.VaultAPIRow {
	folder := map[string]string{"task": "25 Tasks", "goal": "24 Goals", "topic": "23 Topics"}[kind]
	out := []pkg.VaultAPIRow{}
	names := make([]string, 0, len(f.roots))
	for name := range f.roots {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, vault := range names {
		root := f.roots[vault]
		entries, err := os.ReadDir(filepath.Join(root, folder))
		if err != nil {
			continue
		}
		for _, entry := range entries {
			if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".md") {
				continue
			}
			raw, readErr := os.ReadFile(filepath.Join(root, folder, entry.Name()))
			if readErr != nil {
				continue
			}
			text := strings.ReplaceAll(string(raw), "\r\n", "\n")
			fm, _ := regressionFixtureSplit(text)
			stem := strings.TrimSuffix(entry.Name(), ".md")
			row := pkg.VaultAPIRow{
				ID:              stem,
				Title:           stem,
				Path:            folder + "/" + entry.Name(),
				Vault:           vault,
				Status:          regressionFixtureScalar(fm, "status"),
				SessionID:       regressionFixtureScalar(fm, "claude_session_id"),
				MetricsSessions: regressionFixtureMetricsSessions(fm),
				Goals:           regressionFixtureList(fm, "goals"),
				Topics:          regressionFixtureList(fm, "topics"),
				BlockedBy:       regressionFixtureList(fm, "blocked_by"),
			}
			if createdDate := regressionFixtureScalar(fm, "created_date"); createdDate != "" {
				value := createdDate
				row.CreatedDate = &value
			}
			out = append(out, row)
		}
	}
	return out
}

// regressionFixtureVaultLister returns the fixture vaults the fake serves.
type regressionFixtureVaultLister struct{ vaults []pkg.Vault }

func (l regressionFixtureVaultLister) List(context.Context) ([]pkg.Vault, error) {
	return l.vaults, nil
}

var regressionFixtureFrontmatterRe = regexp.MustCompile(`(?s)^---\n(.*?)\n---`)

func regressionFixtureSplit(text string) (string, string) {
	match := regressionFixtureFrontmatterRe.FindStringSubmatchIndex(text)
	if match == nil {
		return "", text
	}
	return text[match[2]:match[3]], text[match[1]:]
}

func regressionFixtureScalar(block, key string) string {
	match := regexp.MustCompile(`(?m)^` + regexp.QuoteMeta(key) + `:\s*(.+)$`).FindStringSubmatch(block)
	if match == nil {
		return ""
	}
	value := strings.TrimSpace(match[1])
	value = strings.Trim(value, `"`)
	value = strings.Trim(value, `'`)
	return value
}

func regressionFixtureList(block, key string) []string {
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

var (
	regressionFixtureGoalsSection = regexp.MustCompile(`(?ms)^## Goals\s*\n(.*?)(?:\n## |\n# |\z)`)
	regressionFixtureGoalsItem    = regexp.MustCompile(`^\s*-\s*\[\[(.+?)\]\]`)
	regressionFixtureSessionRe    = regexp.MustCompile(`(?m)^\s*-\s*session_id:\s*(\S+)`)
)

func regressionFixtureMetricsSessions(block string) []string {
	start := strings.Index(block, "metrics_sessions:")
	if start < 0 {
		return nil
	}
	rest := block[start:]
	out := []string{}
	for _, match := range regressionFixtureSessionRe.FindAllStringSubmatch(rest, -1) {
		sid := strings.Trim(match[1], `'"`)
		if sid != "" {
			out = append(out, sid)
		}
	}
	return out
}

func regressionFixtureMembers(body string) []string {
	match := regressionFixtureGoalsSection.FindStringSubmatch(body)
	if match == nil {
		return []string{}
	}
	members := []string{}
	for _, line := range strings.Split(match[1], "\n") {
		if hit := regressionFixtureGoalsItem.FindStringSubmatch(line); hit != nil {
			members = append(members, strings.TrimSpace(hit[1]))
		}
	}
	return members
}
