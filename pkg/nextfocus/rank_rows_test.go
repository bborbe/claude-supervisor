// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package nextfocus_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/bborbe/claude-supervisor/pkg"
	"github.com/bborbe/claude-supervisor/pkg/nextfocus"
)

// scopedVaultAPI implements the vault-scoped lister and records the vault asked
// for. ListAll fails so a call to the unscoped list is visible.
type scopedVaultAPI struct {
	rows   map[string][]pkg.VaultAPIRow
	vaults []string
}

func (s *scopedVaultAPI) List(_ context.Context, kind string) ([]pkg.VaultAPIRow, error) {
	return s.rows[kind], nil
}

func (s *scopedVaultAPI) ListAll(_ context.Context, _ string) ([]pkg.VaultAPIRow, error) {
	return nil, errUnexpectedListAll
}

func (s *scopedVaultAPI) ListFields(
	_ context.Context,
	kind string,
	_ []string,
) ([]pkg.VaultAPIRow, error) {
	return s.rows[kind], nil
}

func (s *scopedVaultAPI) ListRunning(_ context.Context, _ string) ([]pkg.VaultAPIRow, error) {
	return nil, nil
}

func (s *scopedVaultAPI) Page(_ context.Context, _, _, _ string) (pkg.VaultAPIPage, error) {
	return pkg.VaultAPIPage{}, nil
}

func (s *scopedVaultAPI) ListVault(
	_ context.Context,
	kind string,
	vault string,
) ([]pkg.VaultAPIRow, error) {
	s.vaults = append(s.vaults, vault)
	return s.rows[kind], nil
}

var errUnexpectedListAll = errors.New("ListAll must not be called when ListVault is available")

// staticVaultAPI serves a fixed row set per kind, so a spec can make the rows
// contradict the on-disk pages.
type staticVaultAPI struct {
	rows map[string][]pkg.VaultAPIRow
}

func (s staticVaultAPI) List(_ context.Context, kind string) ([]pkg.VaultAPIRow, error) {
	return s.rows[kind], nil
}

func (s staticVaultAPI) ListAll(_ context.Context, kind string) ([]pkg.VaultAPIRow, error) {
	return s.rows[kind], nil
}

func (s staticVaultAPI) ListFields(
	_ context.Context,
	kind string,
	_ []string,
) ([]pkg.VaultAPIRow, error) {
	return s.rows[kind], nil
}

func (s staticVaultAPI) ListRunning(_ context.Context, _ string) ([]pkg.VaultAPIRow, error) {
	return nil, nil
}

func (s staticVaultAPI) Page(_ context.Context, _, _, _ string) (pkg.VaultAPIPage, error) {
	return pkg.VaultAPIPage{}, nil
}

// fixtureVaultAPI serves a fixture vault's pages as the typed VaultAPIRow set
// vault-api projects, so the ranking path reads rows, never page files. The
// frontmatter parse below is test-only: production reads these rows from vault-api.
type fixtureVaultAPI struct {
	vault string
}

// extraRowsVaultAPI serves the fixture vault plus rows with no page on disk — a
// board row whose page is missing, which is a failed auto-add with no other cause.
type extraRowsVaultAPI struct {
	*fixtureVaultAPI
	extra map[string][]pkg.VaultAPIRow
}

func (e *extraRowsVaultAPI) ListAll(ctx context.Context, kind string) ([]pkg.VaultAPIRow, error) {
	rows, err := e.fixtureVaultAPI.ListAll(ctx, kind)
	return append(rows, e.extra[kind]...), err
}

func (e *extraRowsVaultAPI) List(ctx context.Context, kind string) ([]pkg.VaultAPIRow, error) {
	return e.ListAll(ctx, kind)
}

func (e *extraRowsVaultAPI) ListFields(
	ctx context.Context,
	kind string,
	_ []string,
) ([]pkg.VaultAPIRow, error) {
	return e.ListAll(ctx, kind)
}

var fixtureKindDirs = map[string]string{
	"task":      "25 Tasks",
	"goal":      "24 Goals",
	"objective": "22 Objectives",
	"topic":     "23 Topics",
}

func (f *fixtureVaultAPI) List(ctx context.Context, kind string) ([]pkg.VaultAPIRow, error) {
	return f.ListAll(ctx, kind)
}

func (f *fixtureVaultAPI) ListAll(_ context.Context, kind string) ([]pkg.VaultAPIRow, error) {
	dir := fixtureKindDirs[kind]
	if dir == "" {
		return nil, nil
	}
	entries, err := os.ReadDir(filepath.Join(f.vault, dir))
	if err != nil {
		return nil, nil
	}
	names := make([]string, 0, len(entries))
	for _, entry := range entries {
		if strings.HasSuffix(entry.Name(), ".md") {
			names = append(names, entry.Name())
		}
	}
	sort.Strings(names)
	rows := make([]pkg.VaultAPIRow, 0, len(names))
	for _, name := range names {
		raw, readErr := os.ReadFile(filepath.Join(f.vault, dir, name))
		if readErr != nil {
			continue
		}
		stem := strings.TrimSuffix(name, ".md")
		rows = append(rows, fixtureRow(dir+"/"+name, stem, string(raw)))
	}
	return rows, nil
}

func (f *fixtureVaultAPI) ListFields(
	ctx context.Context,
	kind string,
	_ []string,
) ([]pkg.VaultAPIRow, error) {
	return f.ListAll(ctx, kind)
}

func (f *fixtureVaultAPI) ListRunning(
	_ context.Context,
	_ string,
) ([]pkg.VaultAPIRow, error) {
	return nil, nil
}

func (f *fixtureVaultAPI) Page(
	_ context.Context,
	_, _, _ string,
) (pkg.VaultAPIPage, error) {
	return pkg.VaultAPIPage{}, nil
}

// fixtureRow projects one fixture page's frontmatter the way vault-api does.
func fixtureRow(relPath, stem, text string) pkg.VaultAPIRow {
	scalars := map[string]string{}
	lists := map[string][]string{}
	block := ""
	if strings.HasPrefix(text, "---\n") {
		if end := strings.Index(text[4:], "\n---"); end >= 0 {
			block = text[4 : 4+end]
		}
	}
	pending := ""
	for _, line := range strings.Split(block, "\n") {
		if strings.HasPrefix(line, " ") || strings.HasPrefix(line, "\t") {
			if pending != "" {
				item := strings.TrimSpace(line)
				item = strings.TrimPrefix(item, "- ")
				lists[pending] = append(lists[pending], stripQuotes(strings.TrimSpace(item)))
			}
			continue
		}
		pending = ""
		idx := strings.Index(line, ":")
		if idx < 0 {
			continue
		}
		key := strings.TrimSpace(line[:idx])
		value := strings.TrimSpace(line[idx+1:])
		if value == "" {
			pending = key
			continue
		}
		scalars[key] = stripQuotes(value)
	}
	row := pkg.VaultAPIRow{
		Title:        stem,
		Path:         relPath,
		Status:       scalars["status"],
		Phase:        scalars["phase"],
		DeferDateRaw: scalars["defer_date"],
		FlagSetBy:    scalars["flag_set_by"],
		Flag:         strings.EqualFold(scalars["flag"], "true"),
		FlagYAML:     strictYAMLFlag(block),
		Goals:        rawEntries(scalars, lists, "goals"),
		Objective:    rawEntries(scalars, lists, "objective"),
		Objectives:   rawEntries(scalars, lists, "objectives"),
		StatedShare:  scalars["stated_share"],
	}
	row.Priority, _ = strconv.Atoi(scalars["priority"])
	if due, ok := scalars["due_date"]; ok {
		row.DueDate = &due
	}
	if blocked, ok := scalars["blocked_by"]; ok && blocked != "" {
		row.BlockedByScalar = true
		row.BlockedByRaw = blocked
	}
	if list, ok := lists["blocked_by"]; ok && len(list) > 0 {
		row.BlockedBy = list
		row.BlockedByScalar = false
		row.BlockedByRaw = ""
	}
	return row
}

// rawEntries is the row's raw entry list for key: the block-list items, or a scalar
// wrapped in a one-element slice (the scalar shape vault-api projects the same way).
func rawEntries(scalars map[string]string, lists map[string][]string, key string) []string {
	if list, ok := lists[key]; ok {
		return list
	}
	if value, ok := scalars[key]; ok && value != "" {
		return []string{value}
	}
	return []string{}
}

func stripQuotes(text string) string {
	return strings.Trim(strings.Trim(strings.TrimSpace(text), `"`), `'`)
}

// strictYAMLFlag is the strict-YAML-boolean `flag:` rule: an unquoted true/yes/on/y
// spelling only. A quoted `"true"` is a string, not a boolean, and reads false.
func strictYAMLFlag(block string) bool {
	for _, line := range strings.Split(block, "\n") {
		if !strings.HasPrefix(line, "flag:") {
			continue
		}
		value := strings.TrimSpace(strings.TrimPrefix(line, "flag:"))
		if strings.HasPrefix(value, `"`) || strings.HasPrefix(value, "'") {
			return false
		}
		switch value {
		case "true", "True", "TRUE", "yes", "Yes", "YES", "on", "On", "ON", "y", "Y":
			return true
		default:
			return false
		}
	}
	return false
}

var _ = Describe("typed vault-api rows are the only board source", func() {
	It("follows the client's row over the on-disk page frontmatter", func() {
		root, err := os.MkdirTemp("", "nextfocus-rows-*")
		Expect(err).NotTo(HaveOccurred())
		DeferCleanup(func() { _ = os.RemoveAll(root) })
		vault := filepath.Join(root, "vault")
		Expect(os.MkdirAll(filepath.Join(vault, "60 Periodic Notes", "Weekly"), 0o755)).To(Succeed())
		Expect(os.MkdirAll(filepath.Join(vault, "25 Tasks"), 0o755)).To(Succeed())
		Expect(os.WriteFile(filepath.Join(vault, "60 Periodic Notes", "Weekly", rankWeek+".md"),
			[]byte("# Fixture week\n\n# Tasks\n\n### 1. Weekly first item\n\n**Task:** [[Drift Task]]\n"),
			0o644)).To(Succeed())
		// The page on disk says phase: todo; the client's row says phase: execution.
		Expect(os.WriteFile(filepath.Join(vault, "25 Tasks", "Drift Task.md"),
			[]byte("---\nstatus: in_progress\nphase: todo\n---\n\n# Drift Task\n"), 0o644)).To(Succeed())
		client := staticVaultAPI{rows: map[string][]pkg.VaultAPIRow{
			"task": {{Title: "Drift Task", Path: "25 Tasks/Drift Task.md",
				Status: "in_progress", Phase: "execution"}},
		}}
		var stdout, stderr bytes.Buffer
		rc := nextfocus.RankMain(
			[]string{"--vault", vault, "--now", rankDay, "--json", "--live", "3", "--target", "30"},
			nextfocus.MainDeps{
				Stdout: &stdout, Stderr: &stderr, IsDir: isDirectory, VaultAPI: client,
			},
		)
		Expect(rc).To(Equal(0), stderr.String())
		var result nextfocus.RankResult
		Expect(json.Unmarshal(stdout.Bytes(), &result)).To(Succeed())
		Expect(result.Candidates).NotTo(BeEmpty())
		Expect(result.Candidates[0].Name).To(Equal("Drift Task"))
		Expect(result.Candidates[0].Phase).To(Equal("execution"),
			"the client's row wins over the on-disk phase: todo")
	})

	It("reads the vault through the vault-scoped list, not ListAll", func() {
		root, err := os.MkdirTemp("", "nextfocus-scope-*")
		Expect(err).NotTo(HaveOccurred())
		DeferCleanup(func() { _ = os.RemoveAll(root) })
		vault := filepath.Join(root, "private-personal")
		Expect(os.MkdirAll(filepath.Join(vault, "60 Periodic Notes", "Weekly"), 0o755)).To(Succeed())
		Expect(os.WriteFile(filepath.Join(vault, "60 Periodic Notes", "Weekly", rankWeek+".md"),
			[]byte("# Fixture week\n\n# Tasks\n\n### 1. Weekly first item\n\n**Task:** [[Scoped Task]]\n"),
			0o644)).To(Succeed())
		client := &scopedVaultAPI{rows: map[string][]pkg.VaultAPIRow{
			"task": {{Title: "Scoped Task", Path: "25 Tasks/Scoped Task.md",
				Status: "in_progress", Phase: "execution"}},
		}}
		var stdout, stderr bytes.Buffer
		rc := nextfocus.RankMain(
			[]string{"--vault", vault, "--now", rankDay, "--json", "--live", "3", "--target", "30"},
			nextfocus.MainDeps{Stdout: &stdout, Stderr: &stderr, IsDir: isDirectory, VaultAPI: client},
		)
		Expect(rc).To(Equal(0), stderr.String())
		Expect(client.vaults).To(ContainElement("private-personal"))
		var result nextfocus.RankResult
		Expect(json.Unmarshal(stdout.Bytes(), &result)).To(Succeed())
		Expect(result.Candidates).NotTo(BeEmpty())
		Expect(result.Candidates[0].Name).To(Equal("Scoped Task"))
	})

	It("drops another vault's rows from an unscoped list", func() {
		root, err := os.MkdirTemp("", "nextfocus-scope-*")
		Expect(err).NotTo(HaveOccurred())
		DeferCleanup(func() { _ = os.RemoveAll(root) })
		vault := filepath.Join(root, "vault")
		Expect(os.MkdirAll(filepath.Join(vault, "60 Periodic Notes", "Weekly"), 0o755)).To(Succeed())
		Expect(os.WriteFile(filepath.Join(vault, "60 Periodic Notes", "Weekly", rankWeek+".md"),
			[]byte("# Fixture week\n\n# Tasks\n\n### 1. first\n\n**Task:** [[Vault Task]]\n\n"+
				"### 2. second\n\n**Task:** [[Other Vault Task]]\n"), 0o644)).To(Succeed())
		client := staticVaultAPI{rows: map[string][]pkg.VaultAPIRow{
			"task": {
				{Title: "Vault Task", Path: "25 Tasks/Vault Task.md", Vault: "vault",
					Status: "in_progress", Phase: "execution"},
				{Title: "Other Vault Task", Path: "25 Tasks/Other Vault Task.md", Vault: "other-vault",
					Status: "in_progress", Phase: "execution"},
			},
		}}
		var stdout, stderr bytes.Buffer
		rc := nextfocus.RankMain(
			[]string{"--vault", vault, "--now", rankDay, "--json", "--live", "3", "--target", "30"},
			nextfocus.MainDeps{Stdout: &stdout, Stderr: &stderr, IsDir: isDirectory, VaultAPI: client},
		)
		Expect(rc).To(Equal(0), stderr.String())
		var result nextfocus.RankResult
		Expect(json.Unmarshal(stdout.Bytes(), &result)).To(Succeed())
		Expect(candidateNames(result.Candidates)).To(ContainElement("Vault Task"))
		Expect(candidateNames(result.Candidates)).NotTo(ContainElement("Other Vault Task"))
	})
})
