// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package main

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/bborbe/claude-supervisor/pkg"
	"github.com/bborbe/claude-supervisor/pkg/regressionrepair"
	"github.com/bborbe/claude-supervisor/pkg/regressionsweep"
)

// hookFixtureVaultAPI serves a temp vault tree through the vault-api shapes the
// regression readers consume. It is test code: the fixture pages are parsed
// here, in a _test.go file.
type hookFixtureVaultAPI struct{ root string }

var hookFixtureFrontmatterRe = regexp.MustCompile(`(?s)^---\n(.*?)\n---`)

func (f *hookFixtureVaultAPI) ListAll(
	_ context.Context, kind string,
) ([]pkg.VaultAPIRow, error) {
	return f.ListFields(context.Background(), kind, nil)
}

func (f *hookFixtureVaultAPI) ListFields(
	_ context.Context, kind string, _ []string,
) ([]pkg.VaultAPIRow, error) {
	folder := map[string]string{"task": "25 Tasks", "goal": "24 Goals", "topic": "23 Topics"}[kind]
	entries, err := os.ReadDir(filepath.Join(f.root, folder))
	if err != nil {
		return []pkg.VaultAPIRow{}, nil
	}
	rows := []pkg.VaultAPIRow{}
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".md") {
			continue
		}
		raw, readErr := os.ReadFile(filepath.Join(f.root, folder, entry.Name()))
		if readErr != nil {
			continue
		}
		fm, _ := hookFixtureSplit(string(raw))
		stem := strings.TrimSuffix(entry.Name(), ".md")
		row := pkg.VaultAPIRow{
			ID:     stem,
			Title:  stem,
			Path:   folder + "/" + entry.Name(),
			Vault:  "v",
			Status: hookFixtureScalar(fm, "status"),
			Goals:  hookFixtureList(fm, "goals"),
		}
		if createdDate := hookFixtureScalar(fm, "created_date"); createdDate != "" {
			value := createdDate
			row.CreatedDate = &value
		}
		rows = append(rows, row)
	}
	return rows, nil
}

func (f *hookFixtureVaultAPI) Page(
	_ context.Context, kind, id, _ string,
) (pkg.VaultAPIPage, error) {
	folder := map[string]string{"task": "25 Tasks", "goal": "24 Goals", "topic": "23 Topics"}[kind]
	raw, err := os.ReadFile(filepath.Join(f.root, folder, id+".md"))
	if err != nil {
		return pkg.VaultAPIPage{}, errors.New("no such page")
	}
	text := strings.ReplaceAll(string(raw), "\r\n", "\n")
	fm, body := hookFixtureSplit(text)
	page := pkg.VaultAPIPage{Body: body}
	if kind == "topic" {
		page.Members = hookFixtureMembers(body)
	}
	page.Created = hookFixtureScalar(fm, "created")
	return page, nil
}

type hookFixtureVaultLister struct{ root string }

func (l hookFixtureVaultLister) List(context.Context) ([]pkg.Vault, error) {
	return []pkg.Vault{{Name: "v", Path: l.root}}, nil
}

func hookFixtureSplit(text string) (string, string) {
	match := hookFixtureFrontmatterRe.FindStringSubmatchIndex(text)
	if match == nil {
		return "", text
	}
	return text[match[2]:match[3]], text[match[1]:]
}

func hookFixtureScalar(block, key string) string {
	match := regexp.MustCompile(`(?m)^` + regexp.QuoteMeta(key) + `:\s*(.+)$`).FindStringSubmatch(block)
	if match == nil {
		return ""
	}
	value := strings.TrimSpace(match[1])
	value = strings.Trim(value, `"`)
	value = strings.Trim(value, `'`)
	return value
}

func hookFixtureList(block, key string) []string {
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
	hookFixtureGoalsSection = regexp.MustCompile(`(?ms)^## Goals\s*\n(.*?)(?:\n## |\n# |\z)`)
	hookFixtureGoalsItem    = regexp.MustCompile(`^\s*-\s*\[\[(.+?)\]\]`)
)

func hookFixtureMembers(body string) []string {
	match := hookFixtureGoalsSection.FindStringSubmatch(body)
	if match == nil {
		return []string{}
	}
	members := []string{}
	for _, line := range strings.Split(match[1], "\n") {
		if hit := hookFixtureGoalsItem.FindStringSubmatch(line); hit != nil {
			members = append(members, strings.TrimSpace(hit[1]))
		}
	}
	return members
}

// wireHookFixture points the round's configs at the fixture vault root.
func wireHookFixture(root string) func() {
	previousSweep, previousRepair := sweepConfig, repairConfig
	sweepConfig = func() regressionsweep.Config {
		cfg := regressionsweep.DefaultConfig()
		cfg.VaultAPI = &hookFixtureVaultAPI{root: root}
		cfg.Vaults = hookFixtureVaultLister{root: root}
		return cfg
	}
	repairConfig = func() regressionrepair.Config {
		cfg := regressionrepair.DefaultConfig()
		cfg.VaultAPI = &hookFixtureVaultAPI{root: root}
		cfg.Vaults = hookFixtureVaultLister{root: root}
		return cfg
	}
	return func() { sweepConfig, repairConfig = previousSweep, previousRepair }
}
