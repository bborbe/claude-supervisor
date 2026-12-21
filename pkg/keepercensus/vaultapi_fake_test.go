// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package keepercensus

import (
	"context"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/bborbe/claude-supervisor/pkg"
)

// fixtureVaultAPI serves a temp vault tree through the vault-api row and page
// shapes the census reads. It is test code: the fixture pages are parsed here,
// in a _test.go file.
type fixtureVaultAPI struct {
	root  string
	vault string
	// err, when set, is returned by ListVault so a test can drive the
	// vault-api failure path.
	err error
	// pageErr, when set, is returned by Page so a test can drive the topic
	// members read failure path.
	pageErr error
	// rows, when set, are returned by ListVault instead of the files on disk, so
	// a test can serve a row that contradicts the page text. rowsKind, when set,
	// scopes them to one kind.
	rows     []pkg.VaultAPIRow
	rowsKind string
}

// fixtureVaultLister answers the configured vault list with the fixture vault.
type fixtureVaultLister struct {
	vault pkg.Vault
}

func (l fixtureVaultLister) List(context.Context) ([]pkg.Vault, error) {
	return []pkg.Vault{l.vault}, nil
}

var (
	fixtureFenceRe    = regexp.MustCompile(`(?s)\A---\r?\n(.*?)\r?\n---`)
	fixtureScalarLine = regexp.MustCompile(`(?m)^([A-Za-z_][A-Za-z0-9_]*):[ \t]*(.*)$`)
	fixtureItemLine   = regexp.MustCompile(`^[ \t]+-[ \t]+(.*)$`)
	fixtureSessionID  = regexp.MustCompile(`\bsession_id:\s*(\S+)`)
	fixtureGoalsHead  = regexp.MustCompile(`(?m)^## Goals\s*$`)
	fixtureHeadingEnd = regexp.MustCompile(`(?m)^#{1,2} `)
	fixtureGoalsItem  = regexp.MustCompile(`(?m)^[ \t]*[-*][ \t]+\[\[([^\]|#]+)`)
)

func fixtureKindDirs(kind string) []string {
	switch kind {
	case "task":
		return TaskDirs
	case "goal":
		return GoalDirs
	default:
		return TopicDirs
	}
}

func (f *fixtureVaultAPI) ListVault(
	_ context.Context, kind, vault string,
) ([]pkg.VaultAPIRow, error) {
	if f.err != nil {
		return nil, f.err
	}
	if f.rows != nil {
		if f.rowsKind != "" && f.rowsKind != kind {
			return []pkg.VaultAPIRow{}, nil
		}
		return f.rows, nil
	}
	if vault != f.vault {
		return []pkg.VaultAPIRow{}, nil
	}
	rows := []pkg.VaultAPIRow{}
	for _, dir := range fixtureKindDirs(kind) {
		entries, err := os.ReadDir(filepath.Join(f.root, dir))
		if err != nil {
			continue
		}
		for _, entry := range entries {
			if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".md") {
				continue
			}
			raw, readErr := os.ReadFile(filepath.Join(f.root, dir, entry.Name()))
			if readErr != nil {
				return nil, readErr
			}
			block := fixtureBlock(string(raw))
			stem := strings.TrimSuffix(entry.Name(), ".md")
			rows = append(rows, pkg.VaultAPIRow{
				ID:              stem,
				Title:           stem,
				Path:            dir + "/" + entry.Name(),
				Vault:           vault,
				Status:          fixtureScalar(block, "status"),
				Phase:           fixtureScalar(block, "phase"),
				SessionID:       fixtureScalar(block, "claude_session_id"),
				MetricsSessions: fixtureSessionIDs(block),
				Goals:           fixtureList(block, "goals"),
				Topics:          fixtureList(block, "topics"),
				Flag:            fixtureScalar(block, "flag") == "true",
				FlagSetBy:       fixtureScalar(block, "flag_set_by"),
				DeferDateRaw:    fixtureScalar(block, "defer_date"),
				DeferDate:       fixtureScalar(block, "defer_date"),
			})
		}
	}
	return rows, nil
}

func (f *fixtureVaultAPI) Page(
	_ context.Context, kind, id, vault string,
) (pkg.VaultAPIPage, error) {
	if f.pageErr != nil {
		return pkg.VaultAPIPage{}, f.pageErr
	}
	if vault != f.vault || kind != "topic" {
		return pkg.VaultAPIPage{}, nil
	}
	for _, dir := range TopicDirs {
		raw, err := os.ReadFile(filepath.Join(f.root, dir, id+".md"))
		if err != nil {
			continue
		}
		return pkg.VaultAPIPage{Members: fixtureMembers(fixtureBody(string(raw)))}, nil
	}
	return pkg.VaultAPIPage{}, nil
}

func fixtureBlock(text string) string {
	match := fixtureFenceRe.FindStringSubmatch(text)
	if match == nil {
		return ""
	}
	return match[1]
}

func fixtureBody(text string) string {
	match := fixtureFenceRe.FindStringSubmatch(text)
	if match == nil {
		return text
	}
	return text[len(match[0]):]
}

func fixtureScalar(block, key string) string {
	for _, match := range fixtureScalarLine.FindAllStringSubmatch(block, -1) {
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
		if match := fixtureItemLine.FindStringSubmatch(line); match != nil {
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
		if match := fixtureSessionID.FindStringSubmatch(line); match != nil {
			value := strings.Trim(strings.TrimSpace(match[1]), `'"`)
			if value != "" && !nullValues[strings.ToLower(value)] {
				out = append(out, value)
			}
		}
	}
	return out
}

func fixtureMembers(body string) []string {
	loc := fixtureGoalsHead.FindStringIndex(body)
	if loc == nil {
		return nil
	}
	rest := body[loc[1]:]
	end := len(rest)
	if term := fixtureHeadingEnd.FindStringIndex(rest); term != nil {
		end = term[0]
	}
	out := []string{}
	for _, match := range fixtureGoalsItem.FindAllStringSubmatch(rest[:end], -1) {
		out = append(out, match[1])
	}
	return out
}

// fixtureScan runs Scan against a fixture vault tree.
func fixtureScan(t *testing.T, vault string) ScanResult {
	t.Helper()
	client := &fixtureVaultAPI{root: vault, vault: "fixture-vault"}
	lister := fixtureVaultLister{vault: pkg.Vault{Name: "fixture-vault", Path: vault}}
	scan, err := Scan(context.Background(), vault, client, lister)
	if err != nil {
		t.Fatalf("scan: %v", err)
	}
	return scan
}
