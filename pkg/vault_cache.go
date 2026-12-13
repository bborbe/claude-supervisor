// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"context"
	"sync"
	"time"
)

// VaultListCacheTTL is how long a CachingVaultLister serves one
// `vault-cli config list` result before refreshing.
//
// The vault list is the daemon's hot dependency: the open surface reads it on
// every `POST /api/1.0/open`, so an exec there puts a process spawn on the
// request path — and a spawn that starts slowly (the 2026-12-10 outage: a cold
// start killed at the 2 s vaultListTimeout) fails every open. A vault's
// configuration changes only when the operator edits it, so a five-minute
// staleness window is harmless and takes the exec off the hot path.
const VaultListCacheTTL = 5 * time.Minute

// CachingVaultLister wraps a VaultLister and serves a cached list for a TTL, so
// the daemon's hot paths (open, tick) do not shell `vault-cli config list` on
// every call.
//
// A refresh that fails serves the last good list: a transient cold start that
// kills the child must not turn every open into a 500. Only a caller that has
// NEVER seen a successful list gets the error back.
//
// The returned slice is shared across callers; callers must treat it as
// read-only.
type CachingVaultLister struct {
	inner VaultLister
	ttl   time.Duration
	now   func() time.Time

	mu        sync.Mutex
	cached    []Vault
	fetchedAt time.Time
	populated bool
}

// NewCachingVaultLister wraps inner, serving each result for ttl.
func NewCachingVaultLister(inner VaultLister, ttl time.Duration) VaultLister {
	return &CachingVaultLister{inner: inner, ttl: ttl, now: time.Now}
}

// List returns the cached vault list while it is fresh, otherwise refreshes it
// from inner. A refresh error serves the last good list when one exists.
func (c *CachingVaultLister) List(ctx context.Context) ([]Vault, error) {
	c.mu.Lock()
	if c.populated && c.now().Sub(c.fetchedAt) < c.ttl {
		cached := c.cached
		c.mu.Unlock()
		return cached, nil
	}
	c.mu.Unlock()

	fresh, err := c.inner.List(ctx)

	c.mu.Lock()
	defer c.mu.Unlock()
	if err != nil {
		if c.populated {
			return c.cached, nil
		}
		return nil, err
	}
	c.cached = fresh
	c.fetchedAt = c.now()
	c.populated = true
	return fresh, nil
}
