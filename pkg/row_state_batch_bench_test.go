// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/bborbe/claude-supervisor/pkg/sessionholds"
)

// benchLaunchSupervisor answers LaunchStateWith from the hold lookup alone.
type benchLaunchSupervisor struct{}

func (benchLaunchSupervisor) LaunchStateWith(
	ctx context.Context, id string, hold ResumeHold,
) LaunchState {
	state, _ := hold(ctx, id)
	return launchStateOf(state)
}

// BenchmarkServeBatchManyRows measures one batch row-state read of 500 rows
// over a 5,000-row vault group with 30 WezTerm panes: the shape the board's
// batch route serves. It exists so the per-row lookup cuts have a before/after
// number.
func BenchmarkServeBatchManyRows(b *testing.B) {
	dir := b.TempDir()
	group := make([]VaultAPIRow, 0, 5000)
	for i := 0; i < 5000; i++ {
		group = append(group, VaultAPIRow{
			ID:        fmt.Sprintf("id-%d", i),
			Title:     fmt.Sprintf("Task %d", i),
			Status:    "in_progress",
			Vault:     "private-personal",
			SessionID: fmt.Sprintf("session-%d", i),
			Running:   false,
		})
	}
	rows := &fakeRowStateRowsSource{rows: map[string][]VaultAPIRow{
		"task|private-personal": group,
	}}
	store := filepath.Join(dir, "session-holds.json")
	if err := os.WriteFile(store, []byte(`{"version":1,"holds":{}}`), 0o600); err != nil {
		b.Fatal(err)
	}
	roleMap := filepath.Join(dir, "role-map.json")
	if err := os.WriteFile(roleMap, []byte(`{"Hold":{"window_id":2}}`), 0o600); err != nil {
		b.Fatal(err)
	}
	window := 2
	panes := make([]sessionholds.Pane, 0, 30)
	names := make(map[string]string, 30)
	for i := 0; i < 30; i++ {
		panes = append(panes, sessionholds.Pane{
			PaneID:   fmt.Sprintf("%d", i+1),
			WindowID: &window,
			Title:    fmt.Sprintf("✳ Session %d", i),
		})
		names[fmt.Sprintf("Session %d", i)] = fmt.Sprintf("session-%d", i)
	}
	now := time.Date(2026, 12, 23, 12, 0, 0, 0, time.UTC)
	deps := sessionholds.Deps{
		StorePath:   store,
		LockPath:    store + ".lock",
		RoleMapPath: roleMap,
		RegistryDir: filepath.Join(dir, "sessions"),
		Environ:     func(string) string { return "" },
		Panes:       func(context.Context) ([]sessionholds.Pane, error) { return panes, nil },
		RegistryNames: func(context.Context) (map[string]string, error) {
			return names, nil
		},
	}
	launch := NewCachedLaunchState(
		benchLaunchSupervisor{}, deps, 2*time.Second, func() time.Time { return now },
	)
	surface := &RowStateBatchSurface{
		Vaults:      fixedVaultLister{vaults: []Vault{{Name: "private-personal", Path: dir}}},
		OwnVault:    DaemonVault{Name: "private-personal", Path: dir},
		Rows:        rows,
		Registry:    &fakeFleetRegistry{},
		Children:    func(context.Context) ([]Session, error) { return nil, nil },
		Heartbeats:  func(context.Context) ([]HeartbeatRow, error) { return nil, nil },
		LaunchState: launch.LaunchState,
		Now:         fixedNow(now),
	}
	request := RowStateBatchRequest{Rows: make([]RowStateRequest, 0, 500)}
	for i := 0; i < 500; i++ {
		request.Rows = append(request.Rows, RowStateRequest{
			Vault: "private-personal", Kind: "task", Name: fmt.Sprintf("Task %d", i),
		})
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
