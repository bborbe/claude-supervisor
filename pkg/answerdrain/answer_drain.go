// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

// Package answerdrain is the `SessionStart` hook that drains the answers the
// attention controller still holds for this session.
//
// The session-start/resume drain makes delivery work after a session disappears
// and returns, even when it has forgotten the individual item ids: it lists the
// session's pending answers by session id, claims and consumes each one
// (claim-answer → consume-answer, recording the consumption receipt), and writes
// the drained answers to stdout, which Claude Code adds to the session's context
// on SessionStart.
//
// ⚠️ FAIL-OPEN, ALWAYS. This runs on every session start/resume. An error must
// never block or delay the session, so every failure path returns 0 silently.
package answerdrain

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// DefaultStoreURL is the attention store when `ATTENTION_STORE_URL` is unset.
const DefaultStoreURL = "http://localhost:18080"

// Answer is the stored answer content of one item.
type Answer struct {
	Kind   string   `json:"kind"`
	Value  string   `json:"value"`
	Values []string `json:"values,omitempty"`
}

// QuestionAnswer is one question's answer on a multi-question item.
type QuestionAnswer struct {
	Question string `json:"question"`
	Answer
}

// Item is one attention item as the store's history read serializes it.
type Item struct {
	ItemID     string           `json:"item_id"`
	ProducerID string           `json:"producer_id"`
	State      string           `json:"state"`
	AnswerID   string           `json:"answer_id"`
	AnsweredAt string           `json:"answered_at"`
	Payload    string           `json:"payload"`
	Answer     *Answer          `json:"answer,omitempty"`
	Answers    []QuestionAnswer `json:"answers,omitempty"`
	Decision   string           `json:"decision,omitempty"`
	AnsweredBy string           `json:"answered_by,omitempty"`
}

// Drainer lists the session's pending answers and claims + consumes each one.
// The production value is HTTPDrainer; a test injects a fake.
type Drainer interface {
	Drain(ctx context.Context, session string) ([]Item, error)
}

// HTTPDrainer talks to the attention store's HTTP API.
type HTTPDrainer struct {
	StoreURL string
	Timeout  time.Duration
}

// Drain lists the session's held answers by session id and claims and consumes
// each one. An item that fails to claim or consume is skipped, not fatal: the
// remaining answers still drain.
func (d HTTPDrainer) Drain(ctx context.Context, session string) ([]Item, error) {
	base := strings.TrimRight(d.StoreURL, "/")
	if base == "" {
		base = DefaultStoreURL
	}
	timeout := d.Timeout
	if timeout <= 0 {
		timeout = 5 * time.Second
	}
	client := &http.Client{Timeout: timeout}

	pending, err := d.pending(ctx, client, base, session)
	if err != nil {
		return nil, err
	}
	drained := make([]Item, 0, len(pending))
	for _, item := range pending {
		token, err := d.claim(ctx, client, base, item, session)
		if err != nil {
			continue
		}
		if err := d.consume(ctx, client, base, item, token); err != nil {
			continue
		}
		drained = append(drained, item)
	}
	return drained, nil
}

// pending reads the session's items from the history endpoint and keeps the
// answers still held for delivery: state open with an answer recorded.
func (d HTTPDrainer) pending(
	ctx context.Context,
	client *http.Client,
	base string,
	session string,
) ([]Item, error) {
	endpoint := base + "/api/1.0/attention/history?producer_id=" +
		url.QueryEscape(session) + "&limit=1000"
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/json")
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("history read answered %d", resp.StatusCode)
	}
	var items []Item
	if err := json.NewDecoder(resp.Body).Decode(&items); err != nil {
		return nil, err
	}
	held := make([]Item, 0, len(items))
	for _, item := range items {
		if item.State == "open" && item.AnsweredAt != "" && item.AnswerID != "" {
			held = append(held, item)
		}
	}
	return held, nil
}

// claim POSTs the claim for one item's current answer generation and returns
// the lease token.
func (d HTTPDrainer) claim(
	ctx context.Context,
	client *http.Client,
	base string,
	item Item,
	session string,
) (string, error) {
	body, err := json.Marshal(map[string]string{
		"answer_id":  item.AnswerID,
		"session_id": session,
	})
	if err != nil {
		return "", err
	}
	endpoint := base + "/api/1.0/attention/" + url.PathEscape(item.ItemID) + "/claim-answer"
	resp, err := d.post(ctx, client, endpoint, body)
	if err != nil {
		return "", err
	}
	var claim struct {
		ClaimToken string `json:"claim_token"`
	}
	if err := json.Unmarshal(resp, &claim); err != nil {
		return "", err
	}
	if claim.ClaimToken == "" {
		return "", fmt.Errorf("claim returned no token")
	}
	return claim.ClaimToken, nil
}

// consume POSTs the consume that records the receipt and settles the card.
func (d HTTPDrainer) consume(
	ctx context.Context,
	client *http.Client,
	base string,
	item Item,
	token string,
) error {
	body, err := json.Marshal(map[string]string{
		"answer_id":   item.AnswerID,
		"claim_token": token,
	})
	if err != nil {
		return err
	}
	endpoint := base + "/api/1.0/attention/" + url.PathEscape(item.ItemID) + "/consume-answer"
	_, err = d.post(ctx, client, endpoint, body)
	return err
}

// post POSTs one JSON body and returns the response body on a 2xx.
func (d HTTPDrainer) post(
	ctx context.Context,
	client *http.Client,
	endpoint string,
	body []byte,
) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, strings.NewReader(string(body)))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()
	data, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("post answered %d", resp.StatusCode)
	}
	return data, nil
}

// Render renders the drained answers, one line per answer.
func Render(items []Item) string {
	lines := make([]string, 0, len(items)+1)
	lines = append(lines, fmt.Sprintf(
		"attention answers drained for this session (%d):", len(items),
	))
	for _, item := range items {
		lines = append(lines, RenderItem(item))
	}
	return strings.Join(lines, "\n")
}

// RenderItem renders one drained answer: the item id, the answer id and the
// answer content.
func RenderItem(item Item) string {
	itemID := item.ItemID
	if itemID == "" {
		itemID = "?"
	}
	answerID := item.AnswerID
	if answerID == "" {
		answerID = "?"
	}
	content := answerContent(item)
	if content == "" {
		content = "(no answer content recorded)"
	}
	return fmt.Sprintf("- item=%s answer_id=%s: %s", itemID, answerID, content)
}

// answerContent renders the stored answer content: a multi-question item's
// answers first, else the single answer, else the permission decision.
func answerContent(item Item) string {
	if len(item.Answers) > 0 {
		rendered := make([]string, 0, len(item.Answers))
		for _, qa := range item.Answers {
			if d := renderAnswer(qa.Answer); d != "" {
				rendered = append(rendered, qa.Question+": "+d)
			}
		}
		if len(rendered) > 0 {
			return strings.Join(rendered, "; ")
		}
	}
	if item.Answer != nil {
		if d := renderAnswer(*item.Answer); d != "" {
			return d
		}
	}
	return item.Decision
}

// renderAnswer renders one answer: `kind: v1, v2` when it carries values,
// `kind: value` when it carries one, else the bare kind.
func renderAnswer(a Answer) string {
	if len(a.Values) > 0 {
		if a.Kind != "" {
			return a.Kind + ": " + strings.Join(a.Values, ", ")
		}
		return strings.Join(a.Values, ", ")
	}
	if a.Value != "" {
		if a.Kind != "" {
			return a.Kind + ": " + a.Value
		}
		return a.Value
	}
	return a.Kind
}

// payload is the SessionStart hook's stdin document.
type payload struct {
	SessionID string `json:"session_id"`
	Source    string `json:"source"`
}

// Run reads the SessionStart payload from stdin, drains the session's pending
// answers, writes them to out and returns 0 — on every path, success or error.
func Run(ctx context.Context, stdin io.Reader, out io.Writer, drainer Drainer) int {
	var p payload
	if err := json.NewDecoder(stdin).Decode(&p); err != nil {
		return 0
	}
	session := strings.TrimSpace(p.SessionID)
	if session == "" {
		return 0
	}
	items, err := drainer.Drain(ctx, session)
	if err != nil || len(items) == 0 {
		return 0
	}
	fmt.Fprintln(out, Render(items))
	return 0
}
