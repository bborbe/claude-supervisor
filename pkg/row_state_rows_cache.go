// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"context"
	"sync"
	"time"

	"github.com/bborbe/errors"
)

// DefaultRowStateRowsCacheTTL is how long a vault+kind row list stays fresh
// for the row-state surfaces. The board polls every row through the
// single-row route; a short TTL collapses those polls into one vault-api
// list request per vault+kind instead of one per row.
const DefaultRowStateRowsCacheTTL = 2 * time.Second

// RowStateRowsCache wraps a RowStateRowsSource with a short TTL and
// singleflight, so concurrent row-state reads of the same vault+kind share one
// vault-api list request. Errors are never cached.
type RowStateRowsCache struct {
	ttl  time.Duration
	now  func() time.Time
	load func(ctx context.Context, kind, vault string) ([]VaultAPIRow, error)
	mu   sync.Mutex
	rows map[rowStateGroup][]VaultAPIRow
	at   map[rowStateGroup]time.Time
	// inflight holds one channel per in-progress load; waiters read the
	// loaded rows from the map after the channel closes.
	inflight map[rowStateGroup]chan struct{}
}

// NewRowStateRowsCache wraps inner with the given TTL. A nil now uses the wall
// clock; a ttl <= 0 disables caching and passes every call to inner.
func NewRowStateRowsCache(
	ttl time.Duration, now func() time.Time, inner RowStateRowsSource,
) *RowStateRowsCache {
	if now == nil {
		now = time.Now
	}
	c := &RowStateRowsCache{
		ttl:  ttl,
		now:  now,
		rows: map[rowStateGroup][]VaultAPIRow{},
		at:   map[rowStateGroup]time.Time{},
	}
	if inner != nil {
		c.load = inner.ListRows
	}
	return c
}

// ListRows returns the rows of one kind in one vault, serving a cached list
// inside the TTL and collapsing concurrent misses into one load.
func (c *RowStateRowsCache) ListRows(
	ctx context.Context, kind, vault string,
) ([]VaultAPIRow, error) {
	if c.ttl <= 0 || c.load == nil {
		return c.loadFresh(ctx, kind, vault)
	}
	key := rowStateGroup{vault: vault, kind: kind}
	for {
		c.mu.Lock()
		if rows, ok := c.rows[key]; ok && c.now().Sub(c.at[key]) < c.ttl {
			c.mu.Unlock()
			return rows, nil
		}
		if wait, ok := c.inflight[key]; ok {
			c.mu.Unlock()
			select {
			case <-wait:
				continue
			case <-ctx.Done():
				return nil, errors.Wrapf(ctx, ctx.Err(), "wait for %s rows of vault %s", kind, vault)
			}
		}
		wait := make(chan struct{})
		if c.inflight == nil {
			c.inflight = map[rowStateGroup]chan struct{}{}
		}
		c.inflight[key] = wait
		c.mu.Unlock()

		rows, err := c.load(ctx, kind, vault)

		c.mu.Lock()
		delete(c.inflight, key)
		if err == nil {
			c.rows[key] = rows
			c.at[key] = c.now()
		}
		close(wait)
		c.mu.Unlock()
		return rows, err
	}
}

func (c *RowStateRowsCache) loadFresh(
	ctx context.Context, kind, vault string,
) ([]VaultAPIRow, error) {
	if c.load == nil {
		return nil, errors.Errorf(ctx, "no row source is configured")
	}
	return c.load(ctx, kind, vault)
}
