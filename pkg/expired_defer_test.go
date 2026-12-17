// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"context"
	"testing"
	"time"
)

// expiredDeferLister is a VaultScopedTaskLister over a fixed per-vault row set, so the
// scan's rules are tested without a running vault-api.
type expiredDeferLister struct {
	rows map[string][]VaultAPIRow
	err  error
}

func (f *expiredDeferLister) ListVault(
	_ context.Context, _, vault string,
) ([]VaultAPIRow, error) {
	if f.err != nil {
		return nil, f.err
	}
	return f.rows[vault], nil
}

func (f *expiredDeferLister) Page(context.Context, string, string, string) (VaultAPIPage, error) {
	return VaultAPIPage{}, nil
}

func expiredDeferTestToday(t *testing.T) time.Time {
	t.Helper()
	return time.Date(2026, 12, 8, 0, 0, 0, 0, time.UTC)
}

func TestExpiredDeferExpired(t *testing.T) {
	today := expiredDeferTestToday(t)
	cases := []struct {
		name string
		row  VaultAPIRow
		want string
	}{
		{"expired", VaultAPIRow{Status: "in_progress", DeferDate: "2026-12-01"}, "2026-12-01"},
		{"future", VaultAPIRow{Status: "in_progress", DeferDate: "2026-12-31"}, ""},
		{"today is not expired", VaultAPIRow{Status: "in_progress", DeferDate: "2026-12-08"}, ""},
		{"not in_progress", VaultAPIRow{Status: "next", DeferDate: "2026-12-01"}, ""},
		{"recurring creator exempt",
			VaultAPIRow{Status: "in_progress", DeferDate: "2026-12-01", CreatedBy: ExpiredDeferRecurringCreator}, ""},
		{"recurring exempt",
			VaultAPIRow{Status: "in_progress", DeferDate: "2026-12-01", Recurring: "weekly"}, ""},
		{"no defer", VaultAPIRow{Status: "in_progress"}, ""},
		{"unparseable", VaultAPIRow{Status: "in_progress", DeferDate: "not-a-date"}, ""},
		{"rfc3339 truncates to the day",
			VaultAPIRow{Status: "in_progress", DeferDate: "2026-12-01T10:00:00Z"}, "2026-12-01"},
	}
	for _, testCase := range cases {
		if got := ExpiredDeferExpired(testCase.row, today); got != testCase.want {
			t.Errorf("%s: expired = %q, want %q", testCase.name, got, testCase.want)
		}
	}
}

func TestExpiredDeferScan(t *testing.T) {
	root := t.TempDir()
	lister := &expiredDeferLister{rows: map[string][]VaultAPIRow{
		"v": {
			{Path: "Expired Task.md", Status: "in_progress", DeferDate: "2026-12-01"},
			{Path: "Future Task.md", Status: "in_progress", DeferDate: "2026-12-31"},
		},
	}}
	vaultLister := &countingVaultLister{vaults: []Vault{{Name: "v", Path: root}}}

	rows, problems := ExpiredDeferScan(t.Context(), ExpiredDeferConfig{
		Roots: []string{root}, Lister: lister, VaultLister: vaultLister,
	}, expiredDeferTestToday(t))

	if len(problems) != 0 {
		t.Fatalf("problems = %v, want none", problems)
	}
	if len(rows) != 1 {
		t.Fatalf("rows = %v, want one", rows)
	}
	if rows[0].Path != "Expired Task.md" || rows[0].DeferDate != "2026-12-01" {
		t.Errorf("row = %+v, want Expired Task.md/2026-12-01", rows[0])
	}
}

// TestExpiredDeferScanCountsOneVaultOnce pins the double-count guard: two roots under
// one vault (`25 Tasks` and `24 Goals`) must not list it twice.
func TestExpiredDeferScanCountsOneVaultOnce(t *testing.T) {
	root := t.TempDir()
	lister := &expiredDeferLister{rows: map[string][]VaultAPIRow{
		"v": {{Path: "Expired Task.md", Status: "in_progress", DeferDate: "2026-12-01"}},
	}}
	vaultLister := &countingVaultLister{vaults: []Vault{{Name: "v", Path: root}}}

	rows, problems := ExpiredDeferScan(t.Context(), ExpiredDeferConfig{
		Roots: []string{root, root}, Lister: lister, VaultLister: vaultLister,
	}, expiredDeferTestToday(t))

	if len(problems) != 0 {
		t.Fatalf("problems = %v, want none", problems)
	}
	if len(rows) != 1 {
		t.Fatalf("rows = %v, want one — a shared vault was counted twice", rows)
	}
}

// TestExpiredDeferScanTreatsACancellationAsAProblem pins the false-clean guard: an
// interrupted scan must report a problem (so the caller prints `UNKNOWN (read failed)`
// and exits 3), never a complete count of whatever it reached.
func TestExpiredDeferScanTreatsACancellationAsAProblem(t *testing.T) {
	root := t.TempDir()
	ctx, cancel := context.WithCancel(t.Context())
	cancel()

	_, problems := ExpiredDeferScan(ctx, ExpiredDeferConfig{
		Roots:       []string{root},
		Lister:      &expiredDeferLister{},
		VaultLister: &countingVaultLister{vaults: []Vault{{Name: "v", Path: root}}},
	}, expiredDeferTestToday(t))
	if len(problems) == 0 {
		t.Fatal("a cancelled scan reported no problem — it would render a false clean count")
	}
}

// TestExpiredDeferScanReportsAListFailure pins that an outage is a problem, never an
// empty scan.
func TestExpiredDeferScanReportsAListFailure(t *testing.T) {
	root := t.TempDir()
	rows, problems := ExpiredDeferScan(t.Context(), ExpiredDeferConfig{
		Roots:       []string{root},
		Lister:      &expiredDeferLister{err: ErrVaultAPIUnavailable},
		VaultLister: &countingVaultLister{vaults: []Vault{{Name: "v", Path: root}}},
	}, expiredDeferTestToday(t))
	if len(rows) != 0 {
		t.Fatalf("rows = %v, want none", rows)
	}
	if len(problems) != 1 {
		t.Fatalf("problems = %v, want one", problems)
	}
}
