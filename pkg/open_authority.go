// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"

	"github.com/bborbe/errors"
)

// CallerRoleReader resolves a calling session's role from the session ledger.
// "human" is the operator's own session; "agent" and "manager" are not.
type CallerRoleReader interface {
	Role(ctx context.Context, sessionID string) (string, error)
}

// OperatorCardChecker answers whether an attention card was answered by the
// operator AND names this exact row.
type OperatorCardChecker interface {
	OperatorAnsweredForRow(ctx context.Context, cardID string, row OpenRow) (bool, error)
}

// DefaultAuthorityStoreURL is the attention store when ATTENTION_STORE_URL is
// unset — the same default every other attention client in the repo uses.
const DefaultAuthorityStoreURL = "http://localhost:18080"

// authorityStoreURL resolves the attention store base URL.
func authorityStoreURL() string {
	base := strings.TrimRight(os.Getenv("ATTENTION_STORE_URL"), "/")
	if base == "" {
		base = DefaultAuthorityStoreURL
	}
	return base
}

// HTTPCallerRoleReader reads a session's role from the session-ledger endpoint.
type HTTPCallerRoleReader struct {
	BaseURL string
	Client  *http.Client
}

// NewHTTPCallerRoleReader builds a reader over the attention store's
// session-ledger endpoint.
func NewHTTPCallerRoleReader(baseURL string, client *http.Client) *HTTPCallerRoleReader {
	if baseURL == "" {
		baseURL = authorityStoreURL()
	}
	if client == nil {
		client = &http.Client{Timeout: 5 * time.Second}
	}
	return &HTTPCallerRoleReader{BaseURL: strings.TrimRight(baseURL, "/"), Client: client}
}

// Role reads one session row's role. An unknown session answers "" with no
// error — an unknown caller is never the operator.
func (r *HTTPCallerRoleReader) Role(ctx context.Context, sessionID string) (string, error) {
	if strings.TrimSpace(sessionID) == "" {
		return "", nil
	}
	endpoint := r.BaseURL + "/api/1.0/session-ledger/" + url.PathEscape(sessionID)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return "", errors.Wrapf(ctx, err, "build session-ledger request")
	}
	req.Header.Set("Accept", "application/json")
	resp, err := r.Client.Do(req)
	if err != nil {
		return "", errors.Wrapf(ctx, err, "read session-ledger")
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode == http.StatusNotFound {
		return "", nil
	}
	if resp.StatusCode != http.StatusOK {
		return "", errors.Errorf(ctx, "session-ledger answered %d", resp.StatusCode)
	}
	var row struct {
		Role string `json:"role"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&row); err != nil {
		return "", errors.Wrapf(ctx, err, "decode session-ledger row")
	}
	return strings.TrimSpace(row.Role), nil
}

// HTTPOperatorCardChecker reads one attention card and answers whether the
// operator answered it for this exact row.
type HTTPOperatorCardChecker struct {
	BaseURL string
	Client  *http.Client
}

// NewHTTPOperatorCardChecker builds a checker over the attention store.
func NewHTTPOperatorCardChecker(baseURL string, client *http.Client) *HTTPOperatorCardChecker {
	if baseURL == "" {
		baseURL = authorityStoreURL()
	}
	if client == nil {
		client = &http.Client{Timeout: 5 * time.Second}
	}
	return &HTTPOperatorCardChecker{BaseURL: strings.TrimRight(baseURL, "/"), Client: client}
}

// OperatorAnsweredForRow reports whether cardID is an attention card the
// operator answered and whose payload or context names this row (its name and
// its vault). Anything unreadable is false — the check fails closed.
func (c *HTTPOperatorCardChecker) OperatorAnsweredForRow(
	ctx context.Context,
	cardID string,
	row OpenRow,
) (bool, error) {
	cardID = strings.TrimSpace(cardID)
	if cardID == "" {
		return false, nil
	}
	endpoint := c.BaseURL + "/api/1.0/attention/" + url.PathEscape(cardID)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return false, errors.Wrapf(ctx, err, "build attention card request")
	}
	req.Header.Set("Accept", "application/json")
	resp, err := c.Client.Do(req)
	if err != nil {
		return false, errors.Wrapf(ctx, err, "read attention card")
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode == http.StatusNotFound {
		return false, nil
	}
	if resp.StatusCode != http.StatusOK {
		return false, errors.Errorf(ctx, "attention card answered %d", resp.StatusCode)
	}
	var item struct {
		Payload    string          `json:"payload"`
		Context    string          `json:"context"`
		Answer     json.RawMessage `json:"answer"`
		AnsweredAt string          `json:"answered_at"`
		AnsweredBy string          `json:"answered_by"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&item); err != nil {
		return false, errors.Wrapf(ctx, err, "decode attention card")
	}
	if strings.TrimSpace(item.AnsweredAt) == "" {
		return false, nil
	}
	if strings.EqualFold(strings.TrimSpace(item.AnsweredBy), "operator") == false {
		return false, nil
	}
	if len(item.Answer) == 0 || string(item.Answer) == "null" {
		return false, nil
	}
	if isDeclinedAnswer(item.Answer) {
		return false, nil
	}
	text := item.Payload + "\n" + item.Context
	if !strings.Contains(text, row.Name) {
		return false, nil
	}
	if row.Vault != "" && !strings.Contains(text, row.Vault) {
		return false, nil
	}
	return true, nil
}

// isDeclinedAnswer reports an answer that refused the ask rather than granting
// it (a skip, a decline or a hidden answer is never operator consent).
func isDeclinedAnswer(raw json.RawMessage) bool {
	var answer struct {
		Kind  string `json:"kind"`
		Value string `json:"value"`
	}
	if err := json.Unmarshal(raw, &answer); err != nil {
		return false
	}
	switch strings.ToLower(strings.TrimSpace(answer.Kind)) {
	case "hidden", "decline", "declined", "skip", "dismiss", "dismissed":
		return true
	}
	switch strings.ToLower(strings.TrimSpace(answer.Value)) {
	case "decline", "declined", "skip", "not now", "no", "hidden":
		return true
	}
	return false
}
