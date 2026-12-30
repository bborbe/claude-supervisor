// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"context"
	"encoding/json"
	"net"
	"net/http"
	"net/url"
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

// DefaultAuthorityStoreURL is the attention store when no base URL is passed —
// the same default every other attention client in the repo uses.
const DefaultAuthorityStoreURL = "http://localhost:18080"

// HTTPCallerRoleReader reads a session's role from the session-ledger endpoint.
type HTTPCallerRoleReader struct {
	BaseURL string
	Client  *http.Client
}

// NewHTTPCallerRoleReader builds a reader over the attention store's
// session-ledger endpoint.
func NewHTTPCallerRoleReader(baseURL string, client *http.Client) CallerRoleReader {
	if baseURL == "" {
		baseURL = DefaultAuthorityStoreURL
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
func NewHTTPOperatorCardChecker(baseURL string, client *http.Client) OperatorCardChecker {
	if baseURL == "" {
		baseURL = DefaultAuthorityStoreURL
	}
	if client == nil {
		client = &http.Client{Timeout: 5 * time.Second}
	}
	return &HTTPOperatorCardChecker{BaseURL: strings.TrimRight(baseURL, "/"), Client: client}
}

// OperatorAnsweredForRow reports whether cardID is an attention card the
// operator answered and whose payload or context names this exact row (its
// kind, vault and name). Anything unreadable is false — the check fails closed.
//
// The answer must be the operator's own voice and carry the store's evidence:
//   - the answer's `answerer` is not `manager` (absent reads as the operator's);
//   - `answered_by` is one of the operator arms (`operator`, or the board's
//     `attention-board` arm — `answered_by` is a caller declaration, so it is
//     checked together with the store-written `answered_client`);
//   - `answered_client` is present, not automation, and came from loopback;
//   - the card names this exact row: its `subject` matches kind/vault/name
//     exactly, or its payload/context carries an exact reference (a wikilink, a
//     `vault/kind/name` key, or an obsidian link whose vault and file match).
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
		Payload        string          `json:"payload"`
		Context        string          `json:"context"`
		Answer         json.RawMessage `json:"answer"`
		AnsweredAt     string          `json:"answered_at"`
		AnsweredBy     string          `json:"answered_by"`
		AnsweredClient *struct {
			UserAgent  string `json:"user_agent"`
			RemoteAddr string `json:"remote_addr"`
			Automation *bool  `json:"automation"`
		} `json:"answered_client"`
		Subject *struct {
			Kind  string `json:"kind"`
			Vault string `json:"vault"`
			Name  string `json:"name"`
		} `json:"subject"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&item); err != nil {
		return false, errors.Wrapf(ctx, err, "decode attention card")
	}
	if strings.TrimSpace(item.AnsweredAt) == "" {
		return false, nil
	}
	if len(item.Answer) == 0 || string(item.Answer) == "null" {
		return false, nil
	}
	if isDeclinedAnswer(item.Answer) {
		return false, nil
	}
	if answererOf(item.Answer) == "manager" {
		return false, nil
	}
	if !operatorArm(item.AnsweredBy) {
		return false, nil
	}
	if !operatorClient(item.AnsweredClient) {
		return false, nil
	}
	if !cardNamesRow(item.Subject, item.Payload, item.Context, row) {
		return false, nil
	}
	return true, nil
}

// operatorArm reports whether answered_by is one of the operator arms the
// store's operator-tier set names: `operator`, or an `attention-board` arm.
func operatorArm(arm string) bool {
	trimmed := strings.TrimSpace(arm)
	return strings.EqualFold(trimmed, "operator") ||
		strings.Contains(strings.ToLower(trimmed), "attention-board")
}

// operatorClient reports whether the store-written answered_client proves a
// real, local operator client: present, not automation, loopback remote address.
func operatorClient(client *struct {
	UserAgent  string `json:"user_agent"`
	RemoteAddr string `json:"remote_addr"`
	Automation *bool  `json:"automation"`
}) bool {
	if client == nil {
		return false
	}
	if client.Automation != nil && *client.Automation {
		return false
	}
	host, _, err := net.SplitHostPort(strings.TrimSpace(client.RemoteAddr))
	if err != nil {
		host = strings.TrimSpace(client.RemoteAddr)
	}
	switch host {
	case "127.0.0.1", "::1", "localhost":
		return true
	}
	return false
}

// answererOf reads the answer's `answerer` field ("" when absent).
func answererOf(raw json.RawMessage) string {
	var answer struct {
		Answerer string `json:"answerer"`
	}
	if err := json.Unmarshal(raw, &answer); err != nil {
		return ""
	}
	return strings.ToLower(strings.TrimSpace(answer.Answerer))
}

// cardNamesRow reports whether the card is about this exact row. The subject is
// an exact field match when present; otherwise the payload/context must carry
// an exact reference — never a substring of a longer name.
func cardNamesRow(
	subject *struct {
		Kind  string `json:"kind"`
		Vault string `json:"vault"`
		Name  string `json:"name"`
	},
	payload, context string,
	row OpenRow,
) bool {
	if subject != nil && strings.TrimSpace(subject.Name) != "" {
		if subject.Name != row.Name {
			return false
		}
		if row.Vault != "" && subject.Vault != "" && subject.Vault != row.Vault {
			return false
		}
		if row.Kind != "" && subject.Kind != "" && subject.Kind != row.Kind {
			return false
		}
		return true
	}
	text := payload + "\n" + context
	if strings.Contains(text, "[["+row.Name+"]]") {
		return true
	}
	if row.Vault != "" && row.Kind != "" &&
		strings.Contains(text, row.Vault+"/"+row.Kind+"/"+row.Name) {
		return true
	}
	return cardLinksRow(text, row)
}

// cardLinksRow reports whether text carries an obsidian link naming this row's
// vault and file (the file path decoded must end with the row's name).
func cardLinksRow(text string, row OpenRow) bool {
	const prefix = "obsidian://open?"
	for rest := text; ; {
		idx := strings.Index(rest, prefix)
		if idx < 0 {
			return false
		}
		rest = rest[idx+len(prefix):]
		end := strings.IndexAny(rest, ")\n \"'")
		query := rest
		if end >= 0 {
			query = rest[:end]
		}
		values, err := url.ParseQuery(query)
		if err == nil {
			vault := values.Get("vault")
			file := values.Get("file")
			if vault == row.Vault && (file == row.Name || strings.HasSuffix(file, "/"+row.Name)) {
				return true
			}
		}
		if end < 0 {
			return false
		}
		rest = rest[end:]
	}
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
