// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package roundreadings

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"strings"
	"time"
)

// WhoNeedsMePath is the service's own answer to "what is gated right now".
const WhoNeedsMePath = "/api/1.0/who-needs-me"

// FeedPayloadTimeout bounds one feed read.
const FeedPayloadTimeout = 60 * time.Second

// FeedReadFunc performs one feed read: the payload, and a message naming the
// failure ("" on a read that ran). Injecting it is why the retry policy is
// testable without an HTTP server, and why a failed read can never be mistaken
// for an empty one.
type FeedReadFunc func() (map[string]interface{}, string)

// FeedPanes reads the feed, retrying once.
//
// ⚠️ One retry, then the failure is NAMED — never rendered as a verdict about the
// rows. A store read under load can miss once and answer the next time (measured
// 2026-11-08: a 60 s miss blanked the whole feed family for a round, and a re-run
// 39 s later read `gated=1 · clear=10 · unread=0`). A transient that clears in
// under a minute is exactly what a single retry absorbs; after it, every row is
// honestly `unread` because no read succeeded.
//
// ⚠️ A fallback answer is retried too. When the service answers from the event log
// that read cannot certify a row clear, so one retry is worth its cost and a store
// that recovered within the round produces a complete read instead of a `partial`
// one. A second fallback is returned as `partial`, named.
func FeedPanes(read FeedReadFunc) Feed {
	last := "no attempt ran"
	var fallback *Feed

	for attempt := 0; attempt < 2; attempt++ {
		payload, message := read()
		if message != "" {
			last = message
			continue
		}
		if attempt == 0 && payloadIsFallback(payload) {
			saved := FeedFromPayload(payload)
			fallback = &saved
			continue
		}
		return FeedFromPayload(payload)
	}

	if fallback != nil {
		return *fallback
	}
	return Feed{
		Panes:        []string{},
		Owners:       map[string]string{},
		OrphanOwners: []string{},
		State:        FeedStateUnread,
		Error:        "who-needs-me endpoint read failed twice: " + last,
	}
}

// ReadFeedPayload performs one `GET /api/1.0/who-needs-me`.
//
// `errorMessage` is "" on a read that ran and names the failure otherwise, so a
// failed read can never be mistaken for an empty one.
func ReadFeedPayload(
	ctx context.Context,
	endpoint string,
	timeout time.Duration,
	httpClient *http.Client,
) (map[string]interface{}, string) {
	base := endpoint
	if base == "" {
		base = os.Getenv("ATTENTION_STORE_URL")
	}
	if base == "" {
		base = "http://localhost:18080"
	}
	base = strings.TrimRight(base, "/")

	if timeout <= 0 {
		timeout = FeedPayloadTimeout
	}
	if httpClient == nil {
		httpClient = &http.Client{Timeout: timeout}
	}

	requestCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	//nolint:gosec // G704: the base is the operator-configured attention URL (or the documented local default) plus a constant path; no request value reaches it.
	request, err := http.NewRequestWithContext(requestCtx, http.MethodGet, base+WhoNeedsMePath, nil)
	if err != nil {
		return nil, err.Error()
	}
	//nolint:gosec // G704: the request was built above from the operator-configured base and a constant path.
	response, err := httpClient.Do(request)
	if err != nil {
		return nil, err.Error()
	}
	defer func() { _ = response.Body.Close() }()

	var decoded interface{}
	if err := json.NewDecoder(response.Body).Decode(&decoded); err != nil {
		return nil, err.Error()
	}
	payload, ok := decoded.(map[string]interface{})
	if !ok {
		return nil, "the endpoint returned a body that is not a who-needs-me object"
	}
	if _, ok := payload["items"].([]interface{}); !ok {
		return nil, "the endpoint returned a body that is not a who-needs-me object"
	}
	return payload, ""
}
