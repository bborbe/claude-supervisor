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

	"go.yaml.in/yaml/v3"

	"github.com/bborbe/claude-supervisor/pkg"
	"github.com/bborbe/claude-supervisor/pkg/regressionrepair"
	"github.com/bborbe/claude-supervisor/pkg/regressionsweep"
)

type hookFixtureVaultAPI struct{ root string }
type hookFixtureFM struct {
	Status      string   `yaml:"status"`
	Goals       []string `yaml:"goals"`
	CreatedDate string   `yaml:"created_date"`
	Created     string   `yaml:"created"`
}

var hookFixtureFrontmatterRe = regexp.MustCompile(`(?s)^---\n(.*?)\n---`)
var hookFixtureGoalsSection = regexp.MustCompile(`(?ms)^## Goals\s*\n(.*?)(?:\n## |\n# |\z)`)
var hookFixtureGoalsItem = regexp.MustCompile(`^\s*-\s*\[\[(.+?)\]\]`)
var hookFixtureFolders = map[string]string{"task": "25 Tasks", "goal": "24 Goals", "topic": "23 Topics"}

func hookFixtureParse(text string) (hookFixtureFM, string) {
	text = strings.ReplaceAll(text, "\r\n", "\n")
	match := hookFixtureFrontmatterRe.FindStringSubmatchIndex(text)
	if match == nil {
		return hookFixtureFM{}, text
	}
	var fm hookFixtureFM
	if yaml.Unmarshal([]byte(text[match[2]:match[3]]), &fm) != nil {
		return hookFixtureFM{}, text[match[1]:]
	}
	return fm, text[match[1]:]
}
func (f *hookFixtureVaultAPI) ListAll(_ context.Context, kind string) ([]pkg.VaultAPIRow, error) {
	return f.ListFields(context.Background(), kind, nil)
}
func (f *hookFixtureVaultAPI) ListFields(
	_ context.Context, kind string, _ []string,
) ([]pkg.VaultAPIRow, error) {
	folder := hookFixtureFolders[kind]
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
		fm, _ := hookFixtureParse(string(raw))
		stem := strings.TrimSuffix(entry.Name(), ".md")
		row := pkg.VaultAPIRow{ID: stem, Title: stem, Path: folder + "/" + entry.Name(), Vault: "v",
			Status: fm.Status, Goals: fm.Goals}
		if fm.CreatedDate != "" {
			value := fm.CreatedDate
			row.CreatedDate = &value
		}
		rows = append(rows, row)
	}
	return rows, nil
}
func (f *hookFixtureVaultAPI) Page(_ context.Context, kind, id, _ string) (pkg.VaultAPIPage, error) {
	raw, err := os.ReadFile(filepath.Join(f.root, hookFixtureFolders[kind], id+".md"))
	if err != nil {
		return pkg.VaultAPIPage{}, errors.New("no such page")
	}
	fm, body := hookFixtureParse(string(raw))
	page := pkg.VaultAPIPage{Body: body, Created: fm.Created, Members: []string{}}
	if kind == "topic" {
		if match := hookFixtureGoalsSection.FindStringSubmatch(body); match != nil {
			for _, line := range strings.Split(match[1], "\n") {
				if hit := hookFixtureGoalsItem.FindStringSubmatch(line); hit != nil {
					page.Members = append(page.Members, strings.TrimSpace(hit[1]))
				}
			}
		}
	}
	return page, nil
}

func (f *hookFixtureVaultAPI) List(context.Context) ([]pkg.Vault, error) {
	return []pkg.Vault{{Name: "v", Path: f.root}}, nil
}

func wireHookFixture(root string) func() {
	previousSweep, previousRepair := sweepConfig, repairConfig
	sweepConfig = func() regressionsweep.Config {
		cfg := regressionsweep.DefaultConfig()
		cfg.VaultAPI, cfg.Vaults = &hookFixtureVaultAPI{root: root}, &hookFixtureVaultAPI{root: root}
		return cfg
	}
	repairConfig = func() regressionrepair.Config {
		cfg := regressionrepair.DefaultConfig()
		cfg.VaultAPI, cfg.Vaults = &hookFixtureVaultAPI{root: root}, &hookFixtureVaultAPI{root: root}
		return cfg
	}
	return func() { sweepConfig, repairConfig = previousSweep, previousRepair }
}
