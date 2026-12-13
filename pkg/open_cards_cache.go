// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"context"
	"sync"
	"time"
)

// CachedOpenCards bounds how often the attention store is read for its open
// set. `pending_permissions` is polled by every manager, and the open set moves
// on the order of seconds — reading it per call would turn a gate-list poll into
// a store round-trip and add latency to a read that exists to be fast.
//
// A failed read is deliberately NOT cached: an unreadable store must be
// retried on the next call, never served from a stale success or remembered as
// an empty set.
type CachedOpenCards struct {
	inner OpenCardReader
	ttl   time.Duration
	now   func() time.Time

	mu  sync.Mutex
	ids map[string]struct{}
	at  time.Time
}

// NewCachedOpenCards wraps inner with ttl. A nil inner yields a nil reader: a
// daemon started without an attention store has nothing to read, and the caller
// treats nil as "no store configured", never as an unreadable one.
func NewCachedOpenCards(
	inner OpenCardReader,
	ttl time.Duration,
	now func() time.Time,
) OpenCardReader {
	if inner == nil {
		return nil
	}
	if now == nil {
		now = time.Now
	}
	return &CachedOpenCards{inner: inner, ttl: ttl, now: now}
}

// OpenSessionIDs serves a cached read inside the ttl and forwards the inner
// error unchanged otherwise — an unreadable store is never a cache hit and never
// a false empty.
func (c *CachedOpenCards) OpenSessionIDs(
	ctx context.Context,
) (map[string]struct{}, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.at.IsZero() && c.now().Sub(c.at) < c.ttl {
		return c.ids, nil
	}
	ids, err := c.inner.OpenSessionIDs(ctx)
	if err != nil {
		return nil, err
	}
	c.ids, c.at = ids, c.now()
	return ids, nil
}
