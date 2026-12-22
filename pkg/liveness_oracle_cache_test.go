// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"
)

func TestOracleRequestCacheReusesWithinTTLAndRefetchesAfter(t *testing.T) {
	now := time.Date(2026, 12, 22, 21, 0, 0, 0, time.UTC)
	fetches := 0
	cache := NewOracleRequestCache(2*time.Second, func(context.Context) (OracleRequest, []string, error) {
		fetches++
		return OracleRequest{SessionIDs: []string{"s1"}}, []string{"s1"}, nil
	})
	cache.now = func() time.Time { return now }
	ctx := context.Background()

	first, ids, err := cache.Get(ctx)
	if err != nil || len(ids) != 1 || first.SessionIDs[0] != "s1" {
		t.Fatalf("first Get = (%+v, %v, %v)", first, ids, err)
	}
	if _, _, err := cache.Get(ctx); err != nil {
		t.Fatalf("second Get errored: %v", err)
	}
	if fetches != 1 {
		t.Fatalf("fetches = %d, want 1 inside the TTL", fetches)
	}

	now = now.Add(3 * time.Second)
	if _, _, err := cache.Get(ctx); err != nil {
		t.Fatalf("third Get errored: %v", err)
	}
	if fetches != 2 {
		t.Fatalf("fetches = %d, want 2 after the TTL", fetches)
	}
}

// A failed gather is never cached: the next call retries.
func TestOracleRequestCacheDoesNotCacheError(t *testing.T) {
	fetches := 0
	cache := NewOracleRequestCache(time.Minute, func(context.Context) (OracleRequest, []string, error) {
		fetches++
		if fetches == 1 {
			return OracleRequest{}, nil, errors.New("registry down")
		}
		return OracleRequest{}, []string{"s1"}, nil
	})
	ctx := context.Background()
	if _, _, err := cache.Get(ctx); err == nil {
		t.Fatal("first Get must return the error")
	}
	if _, ids, err := cache.Get(ctx); err != nil || len(ids) != 1 {
		t.Fatalf("second Get = (%v, %v), want retry success", ids, err)
	}
	if fetches != 2 {
		t.Fatalf("fetches = %d, want 2", fetches)
	}
}

// A nil or zero-TTL cache always fetches.
func TestOracleRequestCacheDisabled(t *testing.T) {
	fetches := 0
	fetch := func(context.Context) (OracleRequest, []string, error) {
		fetches++
		return OracleRequest{}, nil, nil
	}
	ctx := context.Background()
	if _, _, err := NewOracleRequestCache(0, fetch).Get(ctx); err != nil {
		t.Fatalf("zero TTL Get errored: %v", err)
	}
	if _, _, err := NewOracleRequestCache(0, fetch).Get(ctx); err != nil {
		t.Fatalf("zero TTL Get errored: %v", err)
	}
	if fetches != 2 {
		t.Fatalf("fetches = %d, want 2 with caching disabled", fetches)
	}
}

// Concurrent misses collapse to one gather; all waiters receive the same ids.
func TestOracleRequestCacheCollapsesConcurrentMisses(t *testing.T) {
	release := make(chan struct{})
	var mu sync.Mutex
	fetches := 0
	cache := NewOracleRequestCache(time.Minute, func(context.Context) (OracleRequest, []string, error) {
		mu.Lock()
		fetches++
		mu.Unlock()
		<-release
		return OracleRequest{}, []string{"s1"}, nil
	})
	ctx := context.Background()
	var wg sync.WaitGroup
	got := make([][]string, 8)
	for i := range got {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			_, ids, _ := cache.Get(ctx)
			got[i] = ids
		}(i)
	}
	time.Sleep(20 * time.Millisecond)
	close(release)
	wg.Wait()
	mu.Lock()
	defer mu.Unlock()
	if fetches != 1 {
		t.Fatalf("fetches = %d, want 1 (concurrent misses collapse)", fetches)
	}
	for i := range got {
		if len(got[i]) != 1 || got[i][0] != "s1" {
			t.Fatalf("got[%d] = %v, want [s1]", i, got[i])
		}
	}
}
