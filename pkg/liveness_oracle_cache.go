// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"context"
	"sync"
	"time"
)

// DefaultOracleRequestCacheTTL bounds how long one gathered oracle request
// snapshot is reused.
//
// The `/api/1.0/liveness/oracle` handler gathers a fresh request per call:
// `NewOracleRequest` reads the process table (`ps`), the heartbeat store, the
// transcript listing, the identity registry and the cluster marker. Measured
// 2026-12-22 on the v0.584.8 300 s profile: `handler.LivenessOracle` 0.97 s —
// `NewOracleRequest` 0.52 s (`execPsReader.Table` 0.17, `transcriptSource.Snapshot`
// 0.17, `heartbeatClient.Rows` 0.09, `NewHolderIndex` 0.06). A short TTL lets
// requests that arrive together (several `liveness-oracle` CLI calls, a board
// poll and a script check) share one gather. 1 s is short against every liveness
// threshold the oracle compares against (transcript idle thresholds are 120 s and
// minutes; the transcript idle cache already holds recent answers for 5 s).
const DefaultOracleRequestCacheTTL = 1 * time.Second

// OracleRequestCache memoises one gathered OracleRequest for a short TTL,
// collapsing concurrent misses to one gather.
//
// The cached request is shared and must be treated as read-only: the handler
// copies it by value and replaces its own SessionIDs when a caller filters. The
// Holder and Transcript functions are safe to call concurrently.
type OracleRequestCache struct {
	ttl   time.Duration
	now   func() time.Time
	fetch func(context.Context) (OracleRequest, []string, error)

	mu       sync.Mutex
	valid    bool
	request  OracleRequest
	ids      []string
	at       time.Time
	inflight chan struct{}
}

// NewOracleRequestCache returns a cache over fetch. A ttl <= 0 disables caching
// (Get always fetches); a nil now means time.Now.
func NewOracleRequestCache(
	ttl time.Duration,
	fetch func(context.Context) (OracleRequest, []string, error),
) *OracleRequestCache {
	return &OracleRequestCache{ttl: ttl, now: time.Now, fetch: fetch}
}

// Get returns the cached request and ids when younger than the TTL, else
// gathers a fresh one. An error is never cached, so a failed gather is retried
// by the next caller; concurrent misses for one snapshot collapse to one gather.
func (c *OracleRequestCache) Get(ctx context.Context) (OracleRequest, []string, error) {
	if c == nil || c.ttl <= 0 {
		return c.fetch(ctx)
	}
	for {
		c.mu.Lock()
		if c.valid && c.now().Sub(c.at) < c.ttl {
			request, ids := c.request, c.ids
			c.mu.Unlock()
			return request, ids, nil
		}
		if c.inflight != nil {
			ch := c.inflight
			c.mu.Unlock()
			select {
			case <-ch:
				continue
			case <-ctx.Done():
				return OracleRequest{}, nil, ctx.Err() //nolint:wrapcheck // callers match the context error itself
			}
		}
		ch := make(chan struct{})
		c.inflight = ch
		c.mu.Unlock()

		started := c.now()
		request, ids, err := c.fetch(ctx)

		c.mu.Lock()
		if err == nil {
			c.request, c.ids, c.at, c.valid = request, ids, started, true
		}
		c.inflight = nil
		close(ch)
		c.mu.Unlock()
		if err != nil {
			return OracleRequest{}, nil, err
		}
		return request, ids, nil
	}
}
