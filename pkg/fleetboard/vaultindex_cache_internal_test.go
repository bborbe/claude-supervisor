// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package fleetboard

import (
	"context"
	"sync"
	"testing"
	"time"
)

func TestVaultIndexCacheReusesWithinTTLAndReloadsAfter(t *testing.T) {
	now := time.Date(2026, 12, 22, 20, 0, 0, 0, time.UTC)
	loads := 0
	cache := &VaultIndexCache{
		ttl:  5 * time.Second,
		now:  func() time.Time { return now },
		load: func(context.Context, string) *VaultIndex { loads++; return &VaultIndex{} },
	}
	ctx := context.Background()

	first := cache.For(ctx, "/vaults/a")
	second := cache.For(ctx, "/vaults/a")
	if first != second {
		t.Fatal("a cache hit must return the same index instance")
	}
	if loads != 1 {
		t.Fatalf("loads = %d, want 1 inside the TTL", loads)
	}

	now = now.Add(6 * time.Second)
	_ = cache.For(ctx, "/vaults/a")
	if loads != 2 {
		t.Fatalf("loads = %d, want 2 after the TTL", loads)
	}
}

// An unreadable index (nil) must never be cached: the next call retries.
func TestVaultIndexCacheDoesNotCacheNil(t *testing.T) {
	loads := 0
	cache := &VaultIndexCache{
		ttl: time.Minute,
		now: time.Now,
		load: func(context.Context, string) *VaultIndex {
			loads++
			if loads == 1 {
				return nil
			}
			return &VaultIndex{}
		},
	}
	ctx := context.Background()
	if got := cache.For(ctx, "/vaults/a"); got != nil {
		t.Fatalf("first For = %v, want nil", got)
	}
	if got := cache.For(ctx, "/vaults/a"); got == nil {
		t.Fatal("second For must retry after a nil result")
	}
	if loads != 2 {
		t.Fatalf("loads = %d, want 2", loads)
	}
}

// Concurrent misses for one vault collapse to one build; waiters receive the
// same index.
func TestVaultIndexCacheCollapsesConcurrentMisses(t *testing.T) {
	release := make(chan struct{})
	var loads int
	var mu sync.Mutex
	cache := &VaultIndexCache{
		ttl: time.Minute,
		now: time.Now,
		load: func(context.Context, string) *VaultIndex {
			mu.Lock()
			loads++
			mu.Unlock()
			<-release
			return &VaultIndex{}
		},
	}
	ctx := context.Background()
	var wg sync.WaitGroup
	results := make([]*VaultIndex, 8)
	for i := range results {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			results[i] = cache.For(ctx, "/vaults/a")
		}(i)
	}
	time.Sleep(20 * time.Millisecond)
	close(release)
	wg.Wait()
	mu.Lock()
	defer mu.Unlock()
	if loads != 1 {
		t.Fatalf("loads = %d, want 1 (concurrent misses collapse)", loads)
	}
	for i := range results {
		if results[i] == nil || results[i] != results[0] {
			t.Fatalf("result[%d] = %v, want the shared index", i, results[i])
		}
	}
}

// An eagerly built index is read-only: reading it from several goroutines must
// not mutate its loaded map (a shared cached index is read concurrently).
func TestEagerVaultIndexIsReadOnly(t *testing.T) {
	index := NewVaultIndex(VaultIndexInput{
		TaskTitles: []string{"Some Task"},
		TaskGoals:  map[string][]string{"some task": {"Goal A"}},
	})
	var wg sync.WaitGroup
	for range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for range 100 {
				_ = index.GoalsOf("Some Task")
				_, _ = index.ManagedByOf("Some Task")
			}
		}()
	}
	wg.Wait()
	if len(index.loaded) != 0 {
		t.Fatalf("eager index mutated its loaded map: %v", index.loaded)
	}
}
