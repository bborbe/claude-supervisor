// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"context"
	"fmt"
	"os"
	"testing"
	"time"
)

// BenchmarkServeBatchManyRows measures one batch row-state read of 500 rows
// over a 5,000-row vault group: the shape the board's batch route serves. It
// exists so the per-row lookup cuts have a before/after number.
func BenchmarkServeBatchManyRows(b *testing.B) {
	dir := b.TempDir()
	group := make([]VaultAPIRow, 0, 5000)
	for i := 0; i < 5000; i++ {
		group = append(group, VaultAPIRow{
			ID:      fmt.Sprintf("id-%d", i),
			Title:   fmt.Sprintf("Task %d", i),
			Status:  "in_progress",
			Vault:   "private-personal",
			Running: false,
		})
	}
	rows := &fakeRowStateRowsSource{rows: map[string][]VaultAPIRow{
		"task|private-personal": group,
	}}
	surface := &RowStateBatchSurface{
		Vaults:   fixedVaultLister{vaults: []Vault{{Name: "private-personal", Path: dir}}},
		OwnVault: DaemonVault{Name: "private-personal", Path: dir},
		Rows:     rows,
		Registry: &fakeFleetRegistry{},
		Children: func(context.Context) ([]Session, error) { return nil, nil },
		Heartbeats: func(context.Context) ([]HeartbeatRow, error) {
			return nil, nil
		},
		Now: fixedNow(time.Date(2026, 12, 23, 12, 0, 0, 0, time.UTC)),
	}
	request := RowStateBatchRequest{Rows: make([]RowStateRequest, 0, 500)}
	for i := 0; i < 500; i++ {
		request.Rows = append(request.Rows, RowStateRequest{
			Vault: "private-personal", Kind: "task", Name: fmt.Sprintf("Task %d", i),
		})
	}
	if _, err := os.Stat(dir); err != nil {
		b.Fatal(err)
	}
	ctx := context.Background()
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := surface.ServeBatch(ctx, request); err != nil {
			b.Fatal(err)
		}
	}
}
