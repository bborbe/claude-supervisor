// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package reapheadless

import (
	"context"
	"encoding/json"
	"log"
	"net/http"
	"strings"
	"time"
)

// FetchTimeout is the reference's per-call `timeout=3` seconds.
const FetchTimeout = 3 * time.Second

// FetchJSON GETs url and decodes the JSON body, keeping numbers as json.Number.
// ok is false on any transport, HTTP-status or decode failure. Every call logs
// its outcome (url, status or error, latency).
func FetchJSON(ctx context.Context, client *http.Client, url string) (any, bool) {
	start := time.Now()
	fetchCtx, cancel := context.WithTimeout(ctx, FetchTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(fetchCtx, http.MethodGet, url, nil)
	if err != nil {
		log.Printf("reap-idle-headless: GET %s failed: %v", url, err)
		return nil, false
	}
	resp, err := client.Do(req)
	if err != nil {
		log.Printf("reap-idle-headless: GET %s failed after %s: %v", url, time.Since(start), err)
		return nil, false
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 400 {
		log.Printf("reap-idle-headless: GET %s status=%d latency=%s", url, resp.StatusCode, time.Since(start))
		return nil, false
	}
	dec := json.NewDecoder(resp.Body)
	dec.UseNumber()
	var value any
	if err := dec.Decode(&value); err != nil {
		log.Printf("reap-idle-headless: GET %s status=%d decode failed: %v", url, resp.StatusCode, err)
		return nil, false
	}
	log.Printf("reap-idle-headless: GET %s status=%d latency=%s", url, resp.StatusCode, time.Since(start))
	return value, true
}

// WrapperHandle is the key the wrapper's routes use for sessionID: the ledger
// row's `wrapper_session_id` when present, else sessionID itself.
func WrapperHandle(ctx context.Context, client *http.Client, ledgerURL, sessionID string) string {
	url := strings.TrimRight(ledgerURL, "/") + "/api/1.0/session-ledger/" + sessionID
	value, ok := FetchJSON(ctx, client, url)
	if !ok {
		return sessionID
	}
	row, ok := value.(map[string]any)
	if !ok {
		return sessionID
	}
	if handle, ok := row["wrapper_session_id"].(string); ok && handle != "" {
		return handle
	}
	return sessionID
}

// WrapperRecord is the wrapper record for sessionID, or nil when it cannot be
// read (the caller fails closed on nil).
func WrapperRecord(
	ctx context.Context,
	client *http.Client,
	wrapperURL, ledgerURL, sessionID string,
) map[string]any {
	handle := WrapperHandle(ctx, client, ledgerURL, sessionID)
	url := strings.TrimRight(wrapperURL, "/") + "/api/1.0/sessions/" + handle
	value, ok := FetchJSON(ctx, client, url)
	if !ok {
		return nil
	}
	record, ok := value.(map[string]any)
	if !ok {
		return nil
	}
	return record
}

// OpenCards is the session's open attention cards and whether the store
// answered. An unrecognised payload is unreadable, not empty: collapsing it
// into [] would let a store answering `{"error": …}` satisfy the `gate-held`
// guard.
func OpenCards(
	ctx context.Context,
	client *http.Client,
	attentionURL, sessionID string,
) ([]map[string]any, bool) {
	url := strings.TrimRight(attentionURL, "/") + "/api/1.0/attention"
	data, ok := FetchJSON(ctx, client, url)
	if !ok {
		return nil, false
	}
	var items []any
	switch typed := data.(type) {
	case []any:
		items = typed
	case map[string]any:
		raw := typed["items"]
		if raw == nil {
			raw = typed["data"]
		}
		list, ok := raw.([]any)
		if !ok {
			return nil, false
		}
		items = list
	default:
		return nil, false
	}
	cards := make([]map[string]any, 0)
	for _, item := range items {
		card, ok := item.(map[string]any)
		if !ok {
			continue
		}
		if card["producer_id"] == sessionID && card["state"] == "open" {
			cards = append(cards, card)
		}
	}
	return cards, true
}
