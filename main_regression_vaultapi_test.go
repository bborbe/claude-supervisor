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

	"go.yaml.in/yaml/v3"

	"github.com/bborbe/claude-supervisor/pkg"
)

// regressionFixtureVaultAPI serves a parity-fixture vault tree on disk through
// the vault-api row and page shapes the converted regression readers consume.
// Test code: fixture pages are parsed here, in a _test.go file.
type regressionFixtureVaultAPI struct {
	roots map[string]string // vault name -> vault root path
}

func newRegressionFixtureVaultAPI(roots map[string]string) *regressionFixtureVaultAPI {
	return &regressionFixtureVaultAPI{roots: roots}
}

type regressionFixtureFM struct {
	Status           string   `yaml:"status"`
	Goals            []string `yaml:"goals"`
	Topics           []string `yaml:"topics"`
	BlockedBy        []string `yaml:"blocked_by"`
	CreatedDate      string   `yaml:"created_date"`
	Created          string   `yaml:"created"`
	DeferDate        string   `yaml:"defer_date"`
	CreatedBy        string   `yaml:"created_by"`
	SessionID        string   `yaml:"claude_session_id"`
	ManagerSessionID string   `yaml:"manager_session_id"`
	MetricsSessions  []struct {
		SessionID string `yaml:"session_id"`
	} `yaml:"metrics_sessions"`
}

func regressionFixtureMetricSessions(fm regressionFixtureFM) []string {
	out := []string{}
	for _, entry := range fm.MetricsSessions {
		if entry.SessionID != "" {
			out = append(out, entry.SessionID)
		}
	}
	return out
}

var regressionFixtureFolders = map[string]string{"task": "25 Tasks", "goal": "24 Goals", "topic": "23 Topics"}
var regressionFixtureFrontmatterRe = regexp.MustCompile(`(?s)^---\n(.*?)\n---`)
var regressionFixtureGoalsSection = regexp.MustCompile(`(?ms)^## Goals\s*\n(.*?)(?:\n## |\n# |\z)`)
var regressionFixtureGoalsItem = regexp.MustCompile(`^\s*-\s*\[\[(.+?)\]\]`)

func regressionFixtureParse(text string) (regressionFixtureFM, map[string]any, string) {
	text = strings.ReplaceAll(text, "\r\n", "\n")
	match := regressionFixtureFrontmatterRe.FindStringSubmatchIndex(text)
	if match == nil {
		return regressionFixtureFM{}, nil, text
	}
	var fm regressionFixtureFM
	frontmatter := map[string]any{}
	if yaml.Unmarshal([]byte(text[match[2]:match[3]]), &fm) != nil {
		return regressionFixtureFM{}, nil, text[match[1]:]
	}
	_ = yaml.Unmarshal([]byte(text[match[2]:match[3]]), &frontmatter)
	return fm, frontmatter, text[match[1]:]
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
	root, ok := f.roots[vault]
	if !ok {
		return pkg.VaultAPIPage{}, nil
	}
	raw, err := os.ReadFile(filepath.Join(root, regressionFixtureFolders[kind], id+".md"))
	if err != nil {
		return pkg.VaultAPIPage{}, nil
	}
	fm, frontmatter, body := regressionFixtureParse(string(raw))
	page := pkg.VaultAPIPage{Body: body, Created: fm.Created, Frontmatter: frontmatter, ManagerSessionID: fm.ManagerSessionID}
	if kind == "topic" {
		page.Members = []string{}
		if match := regressionFixtureGoalsSection.FindStringSubmatch(body); match != nil {
			for _, line := range strings.Split(match[1], "\n") {
				if hit := regressionFixtureGoalsItem.FindStringSubmatch(line); hit != nil {
					page.Members = append(page.Members, strings.TrimSpace(hit[1]))
				}
			}
		}
	}
	return page, nil
}

func (f *regressionFixtureVaultAPI) rows(kind string) []pkg.VaultAPIRow {
	folder := regressionFixtureFolders[kind]
	out := []pkg.VaultAPIRow{}
	names := make([]string, 0, len(f.roots))
	for name := range f.roots {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, vault := range names {
		entries, err := os.ReadDir(filepath.Join(f.roots[vault], folder))
		if err != nil {
			continue
		}
		for _, entry := range entries {
			if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".md") {
				continue
			}
			raw, readErr := os.ReadFile(filepath.Join(f.roots[vault], folder, entry.Name()))
			if readErr != nil {
				continue
			}
			fm, _, _ := regressionFixtureParse(string(raw))
			stem := strings.TrimSuffix(entry.Name(), ".md")
			row := pkg.VaultAPIRow{
				ID: stem, Title: stem, Path: folder + "/" + entry.Name(), Vault: vault,
				Status: fm.Status, Goals: fm.Goals, Topics: fm.Topics, BlockedBy: fm.BlockedBy,
				SessionID: fm.SessionID, MetricsSessions: regressionFixtureMetricSessions(fm),
			}
			if fm.CreatedDate != "" {
				row.CreatedDate = &fm.CreatedDate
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
