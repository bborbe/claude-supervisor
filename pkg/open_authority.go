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

// OperatorCardChecker answers whether an attention card was answered by the
// operator AND names this exact row.
type OperatorCardChecker interface {
	OperatorAnsweredForRow(ctx context.Context, cardID string, row OpenRow) (bool, error)
}

// DefaultAuthorityStoreURL is the attention store when no base URL is passed —
// the same default every other attention client in the repo uses.
const DefaultAuthorityStoreURL = "http://localhost:18080"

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
//   - the answer is a delivered one (`answer_delivery: delivered`) — a card
//     reopened after a failed delivery still carries its old answer fields;
//   - the answer's `answerer` is not `manager` (absent reads as the operator's);
//   - `answered_by` is one of the operator arms (`operator`, or the board's
//     `attention-board` arm — `answered_by` is a caller declaration, so it is
//     checked together with the store-written `answered_client`);
//   - `resolved_by`, when set, is an operator arm too (a session id is a
//     manager's resolution, never operator consent);
//   - `answered_client` is present, not automation, from loopback, and a
//     browser user agent (the board is a web page — a CLI answer carries a CLI
//     user agent);
//   - the card names this exact row: its `subject` matches kind/vault/name
//     exactly (an absent vault or kind is not a wildcard), or its payload/context
//     carries an exact reference — a quoted/backticked `vault/kind/name` key, or
//     an obsidian link whose vault matches and whose file is the row's kind
//     folder plus its exact name — never a bare name or a substring of a longer
//     name.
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
		ResolvedBy     string          `json:"resolved_by"`
		AnswerDelivery string          `json:"answer_delivery"`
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
	// A card reopened after a failed delivery still carries its old answer
	// fields; only an answer the store recorded as delivered counts.
	if strings.TrimSpace(item.AnswerDelivery) != "delivered" {
		return false, nil
	}
	if len(item.Answer) == 0 || string(item.Answer) == "null" {
		return false, nil
	}
	if !isOperatorConsentAnswer(item.Answer) {
		return false, nil
	}
	if answererOf(item.Answer) == "manager" {
		return false, nil
	}
	if !operatorArm(item.AnsweredBy) {
		return false, nil
	}
	// resolved_by is a session id, never an arm: any non-empty value is a
	// session's resolution, not operator consent.
	if strings.TrimSpace(item.ResolvedBy) != "" {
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

// operatorArm reports whether an arm is one of the operator arms the store's
// operator-tier set names: `operator`, or an `attention-board` arm.
func operatorArm(arm string) bool {
	trimmed := strings.TrimSpace(arm)
	return strings.EqualFold(trimmed, "operator") ||
		strings.Contains(strings.ToLower(trimmed), "attention-board")
}

// operatorClient reports whether the store-written answered_client proves a
// real, local, browser-based operator client: present, not automation, loopback
// remote address, and a browser user agent.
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
	if !strings.Contains(client.UserAgent, "Mozilla/") {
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
		// An absent subject vault or kind is not a wildcard: the subject must
		// name the same vault and kind the row carries.
		if row.Vault != "" && subject.Vault != row.Vault {
			return false
		}
		if row.Kind != "" && subject.Kind != row.Kind {
			return false
		}
		return true
	}
	text := payload + "\n" + context
	if row.Vault != "" && row.Kind != "" &&
		containsExactRowKey(text, row.Vault+"/"+row.Kind+"/"+row.Name) {
		return true
	}
	return cardLinksRow(text, row)
}

// containsExactRowKey reports whether text carries key as a whole reference: the
// characters on both sides must be delimiters that cannot continue a row name.
// Whitespace is NOT a delimiter — a longer name continues with a space
// ("Name Planning" must not match "Name").
func containsExactRowKey(text, key string) bool {
	if key == "" {
		return false
	}
	for from := 0; from <= len(text)-len(key); {
		idx := strings.Index(text[from:], key)
		if idx < 0 {
			return false
		}
		start := from + idx
		end := start + len(key)
		beforeOK := start == 0 || isRowKeyDelimiter(text[start-1])
		afterOK := end == len(text) || isRowKeyDelimiter(text[end])
		if beforeOK && afterOK {
			return true
		}
		from = start + 1
	}
	return false
}

// isRowKeyDelimiter reports whether b can delimit a whole row key without
// continuing a row name.
func isRowKeyDelimiter(b byte) bool {
	switch b {
	case '"', '\'', '`', '(', ')', '[', ']', '{', '}', '<', '>', ',', ';', ':', '|', '\n', '\t':
		return true
	}
	return false
}

// cardLinksRow reports whether text carries an obsidian link naming this row:
// the vault must match and the decoded file path must be the row's kind folder
// plus the row's exact name — a bare name or another kind's folder never matches.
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
			if vault == row.Vault && fileNamesKindRow(file, row) {
				return true
			}
		}
		if end < 0 {
			return false
		}
		rest = rest[end:]
	}
}

// fileNamesKindRow reports whether the decoded vault file path is exactly the
// row's kind folder plus the row's name.
func fileNamesKindRow(file string, row OpenRow) bool {
	slash := strings.LastIndex(file, "/")
	if slash < 0 {
		return false
	}
	dir, base := file[:slash], file[slash+1:]
	if base != row.Name {
		return false
	}
	for _, entry := range kindDirs {
		if entry.Kind != row.Kind {
			continue
		}
		for _, dirName := range entry.Dirs {
			if dir == dirName {
				return true
			}
		}
	}
	return false
}

// isOperatorConsentAnswer reports whether the answer positively grants the ask.
// It fails CLOSED: only a recognised consent shape counts, so an unknown answer
// shape or a negative wording outside any list is never treated as consent.
func isOperatorConsentAnswer(raw json.RawMessage) bool {
	var answer struct {
		Kind  string `json:"kind"`
		Value string `json:"value"`
	}
	if err := json.Unmarshal(raw, &answer); err != nil {
		return false
	}
	if strings.ToLower(strings.TrimSpace(answer.Kind)) != "option" {
		return false
	}
	switch strings.ToLower(strings.TrimSpace(answer.Value)) {
	case "yes", "open", "open it", "open now", "force", "force open",
		"confirm", "confirmed", "approve", "approved", "go", "do it",
		"run it", "ok", "okay":
		return true
	}
	return false
}
