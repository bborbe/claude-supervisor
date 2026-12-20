// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package regressionsweep_test

import (
	"context"
	"os"
	"sort"
	"strings"
	"testing"

	"github.com/bborbe/claude-supervisor/pkg"
)

// TestLiveWikilinkTargets is a one-shot live probe: it reads the
// VaultAPIPage.WikilinkTargets of the task page
// "VaultAPIPage WikilinkTargets Reads Untyped Frontmatter, Leaving Capstone
// Probe 1 at One" from the live vault-api and asserts the exact target list.
// It is skipped unless CLAUDE_SUPERVISOR_LIVE=1 so ordinary test runs never
// depend on a running vault-api.
func TestLiveWikilinkTargets(t *testing.T) {
	if os.Getenv("CLAUDE_SUPERVISOR_LIVE") != "1" {
		t.Skip("set CLAUDE_SUPERVISOR_LIVE=1 to run against the live vault-api")
	}
	ctx := context.Background()
	client := pkg.VaultAPIClientFromEnv(pkg.DefaultVaultAPIURL)
	rows, err := client.ListFields(ctx, "task", []string{"id", "path"})
	if err != nil {
		t.Fatalf("list task rows: %v", err)
	}
	const pagePath = "25 Tasks/VaultAPIPage WikilinkTargets Reads Untyped Frontmatter, Leaving Capstone Probe 1 at One.md"
	id := ""
	for _, row := range rows {
		if row.Path == pagePath {
			id = row.ID
			break
		}
	}
	if id == "" {
		t.Fatalf("no task row with path %q", pagePath)
	}
	page, err := client.Page(ctx, "task", id, "private-personal")
	if err != nil {
		t.Fatalf("read page %s: %v", id, err)
	}
	got := append([]string(nil), page.WikilinkTargets()...)
	sort.Strings(got)
	want := []string{
		"Fleet Services Have One Owner Each",
		"attention-controller and claude-wrapper Share No Files and Read the Vault Only Through vault-api",
	}
	sort.Strings(want)
	t.Logf("WikilinkTargets=%q", got)
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Fatalf("WikilinkTargets = %q, want %q", got, want)
	}
}
