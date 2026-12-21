// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package unarmedgoals_test

import (
	"context"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"

	"github.com/bborbe/claude-supervisor/pkg"
)

// fixtureVaultAPI serves a temp tasks directory through the vault-api task row
// shape the report reads. It is test code: the fixture pages are parsed here,
// in a _test.go file.
type fixtureVaultAPI struct {
	root  string
	vault string
	// pathPrefix is the vault-relative directory the rows' paths name; empty
	// uses "25 Tasks/".
	pathPrefix string
	// err, when set, is returned by ListVault so a test can drive the
	// vault-api failure path.
	err error
	// rows, when set, are returned by ListVault instead of the files on disk, so
	// a test can serve a row that contradicts the page text.
	rows []pkg.VaultAPIRow
}

// fixtureVaultLister answers the configured vault list with the fixture vault.
type fixtureVaultLister struct {
	vault pkg.Vault
}

func (l fixtureVaultLister) List(context.Context) ([]pkg.Vault, error) {
	return []pkg.Vault{l.vault}, nil
}

var (
	fixtureFenceRe   = regexp.MustCompile(`(?s)\A---\r?\n(.*?)\r?\n---`)
	fixtureScalarRe  = regexp.MustCompile(`(?m)^([A-Za-z_][A-Za-z0-9_]*):[ \t]*(.*)$`)
	fixtureItemRe    = regexp.MustCompile(`^[ \t]+-[ \t]+(.*)$`)
	fixtureSessionRe = regexp.MustCompile(`\bsession_id:\s*(\S+)`)
)

func (f *fixtureVaultAPI) ListVault(
	_ context.Context, kind, vault string,
) ([]pkg.VaultAPIRow, error) {
	if f.err != nil {
		return nil, f.err
	}
	if f.rows != nil {
		return f.rows, nil
	}
	if vault != f.vault || kind != "task" {
		return []pkg.VaultAPIRow{}, nil
	}
	entries, err := os.ReadDir(f.root)
	if err != nil {
		return []pkg.VaultAPIRow{}, nil
	}
	names := make([]string, 0, len(entries))
	for _, entry := range entries {
		if !entry.IsDir() && strings.HasSuffix(entry.Name(), ".md") {
			names = append(names, entry.Name())
		}
	}
	sort.Strings(names)
	prefix := f.pathPrefix
	if prefix == "" {
		prefix = "25 Tasks/"
	}
	rows := []pkg.VaultAPIRow{}
	for _, name := range names {
		raw, readErr := os.ReadFile(filepath.Join(f.root, name))
		if readErr != nil {
			return nil, readErr
		}
		block := fixtureBlock(string(raw))
		stem := strings.TrimSuffix(name, ".md")
		rows = append(rows, pkg.VaultAPIRow{
			ID:              stem,
			Title:           stem,
			Path:            prefix + name,
			Vault:           vault,
			Status:          fixtureScalar(block, "status"),
			SessionID:       fixtureScalar(block, "claude_session_id"),
			MetricsSessions: fixtureSessionIDs(block),
			Goals:           fixtureList(block, "goals"),
			Topics:          fixtureList(block, "topics"),
		})
	}
	return rows, nil
}

func fixtureBlock(text string) string {
	match := fixtureFenceRe.FindStringSubmatch(text)
	if match == nil {
		return ""
	}
	return match[1]
}

func fixtureScalar(block, key string) string {
	for _, match := range fixtureScalarRe.FindAllStringSubmatch(block, -1) {
		if match[1] != key {
			continue
		}
		value := strings.TrimSpace(match[2])
		value = strings.Trim(value, `"`)
		value = strings.Trim(value, `'`)
		return value
	}
	return ""
}

func fixtureList(block, key string) []string {
	out := []string{}
	collecting := false
	for line := range strings.SplitSeq(block, "\n") {
		line = strings.TrimSuffix(line, "\r")
		if !strings.HasPrefix(line, " ") && !strings.HasPrefix(line, "\t") {
			collecting = strings.HasPrefix(line, key+":")
			continue
		}
		if !collecting {
			continue
		}
		if match := fixtureItemRe.FindStringSubmatch(line); match != nil {
			value := strings.Trim(strings.TrimSpace(match[1]), `'"`)
			out = append(out, value)
		}
	}
	return out
}

func fixtureSessionIDs(block string) []string {
	out := []string{}
	inBlock := false
	for line := range strings.SplitSeq(block, "\n") {
		line = strings.TrimSuffix(line, "\r")
		if line != "" && line[0] != ' ' && line[0] != '\t' {
			before, _, _ := strings.Cut(line, ":")
			inBlock = strings.TrimSpace(before) == "metrics_sessions"
			continue
		}
		if !inBlock {
			continue
		}
		if match := fixtureSessionRe.FindStringSubmatch(line); match != nil {
			value := strings.Trim(strings.TrimSpace(match[1]), `'"`)
			if value != "" {
				out = append(out, value)
			}
		}
	}
	return out
}
