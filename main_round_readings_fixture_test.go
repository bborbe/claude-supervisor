// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package main

import (
	"context"
	"os"
	"path/filepath"
	"strings"

	"github.com/bborbe/claude-supervisor/pkg"
	"github.com/bborbe/claude-supervisor/pkg/roundreadings"
)

// init installs the test seam, so the specs drive the real CLI over a fixture vault
// without a running vault-api. The root is threaded through, so a spec that builds
// its own temp dir needs no shared variable.
func init() {
	roundReadingsVaultLister = func(root string) (pkg.VaultScopedTaskLister, pkg.VaultLister) {
		return &fixtureTaskClient{root: root}, fixtureVaultLister{root: root}
	}
}

// emptyRoundReader is a roundreadings.Reader over no rows.
type emptyRoundReader struct{}

func (emptyRoundReader) ListRows(context.Context) ([]roundreadings.SourceRow, error) {
	return nil, nil
}

func (emptyRoundReader) Body(context.Context, string) (string, error) { return "", nil }

// fixtureVaultLister resolves every fixture path to one vault rooted at root.
type fixtureVaultLister struct{ root string }

func (f fixtureVaultLister) List(context.Context) ([]pkg.Vault, error) {
	return []pkg.Vault{{Name: "fixture", Path: f.root}}, nil
}

// fixtureTaskClient serves the fixture vault's rows and bodies off disk. It parses the
// `goals:` block here, in the TEST, precisely because production no longer does.
type fixtureTaskClient struct{ root string }

func (c *fixtureTaskClient) ListVault(
	_ context.Context, _, _ string,
) ([]pkg.VaultAPIRow, error) {
	tasksDir := filepath.Join(c.root, "25 Tasks")
	entries, err := os.ReadDir(tasksDir)
	if err != nil {
		return nil, err
	}
	rows := make([]pkg.VaultAPIRow, 0, len(entries))
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".md") {
			continue
		}
		body, readErr := os.ReadFile(filepath.Join(tasksDir, entry.Name()))
		if readErr != nil {
			continue
		}
		rows = append(rows, pkg.VaultAPIRow{
			ID:     entry.Name(),
			Path:   "25 Tasks/" + entry.Name(),
			Status: "in_progress",
			Phase:  "execution",
			Goals:  fixtureGoals(string(body)),
		})
	}
	return rows, nil
}

func (c *fixtureTaskClient) Page(
	_ context.Context, _, id, _ string,
) (pkg.VaultAPIPage, error) {
	body, err := os.ReadFile(filepath.Join(c.root, "25 Tasks", id))
	if err != nil {
		return pkg.VaultAPIPage{}, err
	}
	return pkg.VaultAPIPage{Body: string(body)}, nil
}

// fixtureGoals reads the `goals:` list items out of a fixture page — the test's own
// stand-in for the parse the production reader no longer performs.
func fixtureGoals(text string) []string {
	lines := strings.Split(text, "\n")
	names := make([]string, 0, 4)
	inGoals := false
	for _, line := range lines {
		if strings.HasPrefix(line, "goals:") {
			inGoals = true
			continue
		}
		if !inGoals {
			continue
		}
		trimmed := strings.TrimSpace(line)
		if !strings.HasPrefix(trimmed, "-") {
			break
		}
		value := strings.TrimSpace(strings.TrimPrefix(trimmed, "-"))
		value = strings.Trim(value, `'"`)
		value = strings.Trim(value, "[]")
		value = strings.Trim(value, `'"`)
		if value != "" {
			names = append(names, value)
		}
	}
	return names
}
