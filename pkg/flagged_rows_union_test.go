// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import "testing"

// TestUnionRunning pins the selection rule for the additive half of the
// eligibility set: an unflagged row carrying `running` is not in the flag-based
// query, so the unfiltered list is the only place it can come from.
func TestUnionRunning(t *testing.T) {
	row := func(id, title, status string, running bool) VaultAPIRow {
		return VaultAPIRow{ID: id, Title: title, Status: status, Vault: "v", Running: running}
	}

	t.Run("keeps the eligible set in order and appends a running row", func(t *testing.T) {
		eligible := []VaultAPIRow{row("a", "A", "in_progress", false)}
		all := []VaultAPIRow{
			row("a", "A", "in_progress", false),
			row("b", "B", "in_progress", true),
		}
		got := unionRunning(eligible, all)
		if len(got) != 2 || got[0].ID != "a" || got[1].ID != "b" {
			t.Fatalf("want [a b], got %v", ids(got))
		}
	})

	t.Run("does not append a row that is not running", func(t *testing.T) {
		got := unionRunning(nil, []VaultAPIRow{row("c", "C", "in_progress", false)})
		if len(got) != 0 {
			t.Fatalf("want none, got %v", ids(got))
		}
	})

	t.Run("does not append a terminal row even when running is still set", func(t *testing.T) {
		got := unionRunning(nil, []VaultAPIRow{
			row("d", "D", "completed", true),
			row("e", "E", "aborted", true),
		})
		if len(got) != 0 {
			t.Fatalf("want none, got %v", ids(got))
		}
	})

	t.Run("never duplicates a row already in the eligible set", func(t *testing.T) {
		r := row("f", "F", "in_progress", true)
		got := unionRunning([]VaultAPIRow{r}, []VaultAPIRow{r})
		if len(got) != 1 {
			t.Fatalf("want one row, got %v", ids(got))
		}
	})

	t.Run("dedupes by vault and title when the index served no id", func(t *testing.T) {
		eligible := []VaultAPIRow{{Title: "G", Status: "in_progress", Vault: "v"}}
		all := []VaultAPIRow{{Title: "G", Status: "in_progress", Vault: "v", Running: true}}
		got := unionRunning(eligible, all)
		if len(got) != 1 {
			t.Fatalf("want one row, got %v", ids(got))
		}
	})

	t.Run("the same title in two vaults is two rows", func(t *testing.T) {
		all := []VaultAPIRow{
			{ID: "1", Title: "H", Status: "in_progress", Vault: "v1", Running: true},
			{ID: "2", Title: "H", Status: "in_progress", Vault: "v2", Running: true},
		}
		if got := unionRunning(nil, all); len(got) != 2 {
			t.Fatalf("want two rows, got %v", ids(got))
		}
	})
}

func ids(rows []VaultAPIRow) []string {
	out := make([]string, 0, len(rows))
	for _, r := range rows {
		out = append(out, r.Vault+"/"+r.ID+"/"+r.Title)
	}
	return out
}
