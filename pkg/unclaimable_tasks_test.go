// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"bytes"
	"context"
	"testing"
)

// unclaimableLister is a VaultScopedTaskLister over a fixed per-vault row set.
type unclaimableLister struct {
	rows map[string][]VaultAPIRow
	err  error
}

func (f *unclaimableLister) ListVault(
	_ context.Context, _, vault string,
) ([]VaultAPIRow, error) {
	if f.err != nil {
		return nil, f.err
	}
	return f.rows[vault], nil
}

func (f *unclaimableLister) Page(context.Context, string, string, string) (VaultAPIPage, error) {
	return VaultAPIPage{}, nil
}

func unclaimablePtr(value string) *string { return &value }

func TestUnclaimableWindowDate(t *testing.T) {
	cases := []struct {
		name string
		row  VaultAPIRow
		want string
	}{
		{"created_date", VaultAPIRow{CreatedDate: unclaimablePtr("2026-12-01")}, "2026-12-01"},
		{"created_date truncated",
			VaultAPIRow{CreatedDate: unclaimablePtr("2026-12-01T10:00:00Z")}, "2026-12-01"},
		{"job_started_at", VaultAPIRow{JobStartedAt: unclaimablePtr("2026-12-05")}, "2026-12-05"},
		{"created_date wins",
			VaultAPIRow{CreatedDate: unclaimablePtr("2026-12-01"), JobStartedAt: unclaimablePtr("2026-12-05")}, "2026-12-01"},
		{"neither", VaultAPIRow{}, ""},
	}
	for _, testCase := range cases {
		if got := unclaimableWindowDate(testCase.row); got != testCase.want {
			t.Errorf("%s: window = %q, want %q", testCase.name, got, testCase.want)
		}
	}
}

func TestUnclaimableScan(t *testing.T) {
	root := t.TempDir()
	lister := &unclaimableLister{rows: map[string][]VaultAPIRow{"v": {
		{Path: "Recent Task.md", TaskType: "build-fix", ID: "1", Status: "backlog",
			CreatedDate: unclaimablePtr("2026-12-01T10:00:00Z")},
		{Path: "Claimed Task.md", TaskType: "build-fix", TargetVault: "private-agent",
			CreatedDate: unclaimablePtr("2026-12-01")},
		{Path: "No Task Type.md", CreatedDate: unclaimablePtr("2026-12-01")},
		{Path: "Undated Task.md", TaskType: "dark-factory-implement", ID: "4"},
	}}}
	vaultLister := &countingVaultLister{vaults: []Vault{{Name: "v", Path: root}}}

	found, unreadable, cancelled := UnclaimableScan(t.Context(), UnclaimableConfig{
		Roots: []string{root}, Lister: lister, VaultLister: vaultLister,
	})
	if cancelled {
		t.Fatal("an uncancelled scan reported cancelled")
	}
	if unreadable != 0 {
		t.Fatalf("unreadable = %d, want 0", unreadable)
	}
	// A claimed row and a row with no task_type are both out of scope.
	if len(found) != 2 {
		t.Fatalf("found = %+v, want two rows", found)
	}
	// The dated row sorts before the undated one.
	if found[0].File != "Recent Task.md" || found[0].Touched != "2026-12-01" {
		t.Errorf("found[0] = %+v, want Recent Task.md/2026-12-01", found[0])
	}
	if found[1].File != "Undated Task.md" || found[1].Touched != "" {
		t.Errorf("found[1] = %+v, want Undated Task.md/empty", found[1])
	}
}

// TestUnclaimableScanReportsCancellation pins the false-clean guard: a cancelled scan
// must be reported as cancelled so the caller renders UNKNOWN instead of a partial count.
func TestUnclaimableScanReportsCancellation(t *testing.T) {
	root := t.TempDir()
	ctx, cancel := context.WithCancel(t.Context())
	cancel()

	_, _, cancelled := UnclaimableScan(ctx, UnclaimableConfig{
		Roots:       []string{root},
		Lister:      &unclaimableLister{},
		VaultLister: &countingVaultLister{vaults: []Vault{{Name: "v", Path: root}}},
	})
	if !cancelled {
		t.Fatal("a cancelled scan reported complete — it would render a partial count as clean")
	}
}

// TestUnclaimableScanCountsAnUnresolvableRootAsUnreadable pins the refuse-don't-skip
// rule: a root that resolves to no configured vault fails the read rather than
// silently shrinking the count.
func TestUnclaimableScanCountsAnUnresolvableRootAsUnreadable(t *testing.T) {
	root := t.TempDir()
	_, unreadable, cancelled := UnclaimableScan(t.Context(), UnclaimableConfig{
		Roots:       []string{"/definitely/not/a/vault"},
		Lister:      &unclaimableLister{},
		VaultLister: &countingVaultLister{vaults: []Vault{{Name: "v", Path: root}}},
	})
	if cancelled {
		t.Fatal("an uncancelled scan reported cancelled")
	}
	if unreadable != 1 {
		t.Fatalf("unreadable = %d, want 1", unreadable)
	}
}

func TestRunUnclaimableTasksRendersTheSection(t *testing.T) {
	root := t.TempDir()
	var stdout, stderr bytes.Buffer
	code := RunUnclaimableTasks(t.Context(), UnclaimableConfig{
		Since: "2026-11-01",
		Limit: 10,
		Roots: []string{root},
		Lister: &unclaimableLister{rows: map[string][]VaultAPIRow{"v": {
			{Path: "Recent Task.md", TaskType: "build-fix", ID: "1", Status: "backlog",
				CreatedDate: unclaimablePtr("2026-12-01")},
		}}},
		VaultLister: &countingVaultLister{vaults: []Vault{{Name: "v", Path: root}}},
	}, &stdout, &stderr)
	if code != UnclaimableExitOK {
		t.Fatalf("exit = %d, want %d (%s)", code, UnclaimableExitOK, stderr.String())
	}
	if !bytes.Contains(stdout.Bytes(), []byte("unclaimable:")) {
		t.Errorf("stdout = %q, want the section header", stdout.String())
	}
	if !bytes.Contains(stdout.Bytes(), []byte("recent: 1")) {
		t.Errorf("stdout = %q, want recent: 1", stdout.String())
	}
}
