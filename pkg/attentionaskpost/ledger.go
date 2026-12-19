// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package attentionaskpost

import (
	"context"
	"encoding/json"
	stderrors "errors"
	"io"
	"net/http"
	"os"
	"strings"
	"time"

	bberrors "github.com/bborbe/errors"
)

// PostedSuffix is the Python's `posted.json` suffix.
const PostedSuffix = ".posted.json"

// RecordAsked is the Python's `record_asked`: stamp that ONE question was routed to a
// manager, keyed by dedup_key. Returns whether the carrier write succeeded.
func RecordAsked(producerID, dedupKey, managerSessionID string, roundSeconds int, now time.Time) bool {
	record := ReadCarrier(producerID, AskedSuffix)
	if record == nil {
		record = map[string]any{}
	}
	questions, _ := record["questions"].(map[string]any)
	if questions == nil {
		questions = map[string]any{}
	}
	questions[dedupKey] = map[string]any{
		"manager_session_id": managerSessionID,
		"round_seconds":      roundSeconds,
		"asked_at":           float64(now.UnixNano()) / 1e9,
	}
	return WriteCarrier(producerID, AskedSuffix, map[string]any{"questions": questions})
}

// RecordPostedCloser is the Python's `record_posted_closer`: write the closer record the
// `Stop` hook reads, under BOTH the producer id and the session id when they differ.
// Best-effort: an empty closer is a no-op.
func RecordPostedCloser(producerID, closer, dedupKey, itemID string, now time.Time) {
	if closer == "" {
		return
	}
	seen := map[string]bool{}
	sessionID := ResolvedSessionID(map[string]string{sessionIDEnv: os.Getenv(sessionIDEnv)})
	for _, key := range []string{producerID, sessionID} {
		if key == "" || seen[key] {
			continue
		}
		seen[key] = true
		rec := map[string]any{
			"closer":    closer,
			"dedup_key": dedupKey,
			"ts":        float64(now.UnixNano()) / 1e9,
		}
		if itemID != "" {
			rec["item_id"] = itemID
		}
		WriteCarrier(key, PostedSuffix, rec)
	}
}

// FetchItem is the Python's `fetch_item`: GET `{STORE}/api/1.0/attention/{item_id}`.
func FetchItem(ctx context.Context, itemID string) (map[string]any, error) {
	timeoutSeconds, err := StoreTimeoutSeconds(ctx)
	if err != nil {
		return nil, err
	}
	client := &http.Client{Timeout: time.Duration(timeoutSeconds * float64(time.Second))}
	if cfg := TLSConfigFor(os.Getenv("SSL_CERT_FILE"), ""); cfg != nil {
		client.Transport = &http.Transport{TLSClientConfig: cfg}
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet,
		StoreURL()+"/api/1.0/attention/"+itemID, nil)
	if err != nil {
		return nil, err
	}
	for key, value := range Headers(nil) {
		req.Header.Set(key, value)
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, bberrors.Wrapf(ctx,
			stderrors.New("store returned "+itoa(resp.StatusCode)),
			"fetch item %s: %s", itemID, strings.TrimSpace(string(body)))
	}
	var item map[string]any
	if err := json.Unmarshal(body, &item); err != nil {
		return nil, err
	}
	return item, nil
}
