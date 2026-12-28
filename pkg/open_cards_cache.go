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

	mu    sync.Mutex
	ids   map[string]struct{}
	cards []BoardItem
	at    time.Time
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
	if lister, ok := c.inner.(interface {
		OpenCards(context.Context) ([]BoardItem, error)
	}); ok {
		if _, err := c.refreshCardsLocked(ctx, lister); err != nil {
			return nil, err
		}
		return c.ids, nil
	}
	ids, err := c.inner.OpenSessionIDs(ctx)
	if err != nil {
		return nil, err
	}
	c.ids, c.at = ids, c.now()
	return ids, nil
}

// OpenCards serves the open card list inside the same ttl, from the same cache
// entry OpenSessionIDs fills, so one poll reads the store at most once.
func (c *CachedOpenCards) OpenCards(ctx context.Context) ([]BoardItem, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.at.IsZero() && c.now().Sub(c.at) < c.ttl && c.cards != nil {
		return c.cards, nil
	}
	lister, ok := c.inner.(interface {
		OpenCards(context.Context) ([]BoardItem, error)
	})
	if !ok {
		return nil, errors.Errorf(ctx, "open card lister is not wired")
	}
	return c.refreshCardsLocked(ctx, lister)
}

// refreshCardsLocked reads the open cards through lister and fills both cache
// views (the cards and the producer-id set derived from them). The caller holds
// c.mu.
func (c *CachedOpenCards) refreshCardsLocked(
	ctx context.Context,
	lister interface {
		OpenCards(context.Context) ([]BoardItem, error)
	},
) ([]BoardItem, error) {
	cards, err := lister.OpenCards(ctx)
	if err != nil {
		return nil, err
	}
	ids := make(map[string]struct{}, len(cards))
	for _, card := range cards {
		if card.ProducerID != "" {
			ids[card.ProducerID] = struct{}{}
		}
	}
	c.cards, c.ids, c.at = cards, ids, c.now()
	return cards, nil
}
