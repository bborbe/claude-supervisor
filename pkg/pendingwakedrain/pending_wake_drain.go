// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

// Package pendingwakedrain is the `Stop` hook that delivers a wake the attention
// controller queued while this session's composer was busy, ported from
// `scripts/pending-wake-drain.py`.
//
// ⚠️ FAIL-OPEN, ALWAYS. This runs on every session's Stop. An error must never
// block or delay a turn, so every failure path returns 0 silently.
//
// ⚠️ EXIT 2 IS THE DELIVERY. Claude Code feeds a Stop hook's stderr back to the
// model and continues the turn, so the wake text on stderr IS the delivery. The
// controller deletes the record in the same transaction that returns it, so a
// replayed hook drains nothing — the delivery is exactly once.
package pendingwakedrain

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

// Item is one drained pending wake, as the store serializes it.
type Item struct {
	ItemID         string `json:"item_id"`
	ProducerID     string `json:"producer_id"`
	Target         string `json:"target"`
	InterruptClass string `json:"interrupt_class"`
	Payload        string `json:"payload"`
}

// Drainer fetches and clears the wakes owed to one session. The production value
// is HTTPDrainer; a test injects a fake.
type Drainer interface {
	Drain(ctx context.Context, session string) ([]Item, error)
}

// HTTPDrainer POSTs the drain to the attention store. The drain is a POST because
// it deletes what it returns; a GET would let a retry consume a wake nobody saw.
type HTTPDrainer struct {
	StoreURL string
	Timeout  time.Duration
}

// Drain POSTs the drain for one session and returns the items it owed.
func (d HTTPDrainer) Drain(ctx context.Context, session string) ([]Item, error) {
	base := strings.TrimRight(d.StoreURL, "/")
	if base == "" {
		base = DefaultStoreURL
	}
	timeout := d.Timeout
	if timeout <= 0 {
		timeout = 5 * time.Second
	}
	endpoint := base + "/api/1.0/pending-wakes/drain?session=" + url.QueryEscape(session)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, nil)
	if err != nil {
		return nil, err
	}
	client := &http.Client{Timeout: timeout}
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()
	var body struct {
		Items []Item `json:"items"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&body); err != nil {
		return nil, err
	}
	return body.Items, nil
}

// InstructionFor is what this session should do with a card at target. Only
// `operator` relays; every other value (including `unknown`) is the manager's own.
func InstructionFor(target string) string {
	if target == "operator" {
		return "RELAY — this card is the operator's; leave it for the operator, do not answer it."
	}
	return "handle it now, before the operator answers."
}

// RenderItem renders one item's line: id, producer, tier, class, ask, instruction.
// The ask comes before the instruction so the instruction is read last.
func RenderItem(item Item) string {
	itemID := item.ItemID
	if itemID == "" {
		itemID = "?"
	}
	producer := item.ProducerID
	if producer == "" {
		producer = "?"
	}
	target := strings.TrimSpace(item.Target)
	if target == "" {
		target = "unknown"
	}
	class := strings.TrimSpace(item.InterruptClass)
	if class == "" {
		class = "unknown"
	}
	head := fmt.Sprintf(`- %s from %s target="%s" class="%s"`, itemID, producer, target, class)
	instruction := InstructionFor(target)
	if payload := strings.TrimSpace(item.Payload); payload != "" {
		return fmt.Sprintf("%s: %s — %s", head, payload, instruction)
	}
	return fmt.Sprintf("%s: %s", head, instruction)
}

// Render renders the drained set, one instruction per item.
func Render(items []Item) string {
	rendered := make([]string, 0, len(items))
	for _, item := range items {
		rendered = append(rendered, RenderItem(item))
	}
	lines := []string{fmt.Sprintf(
		"wake: %d gate(s) were queued while this session's composer was busy:", len(rendered),
	)}
	lines = append(lines, rendered...)
	return strings.Join(lines, "\n")
}

// payload is the Stop hook's stdin document.
type payload struct {
	StopHookActive bool   `json:"stop_hook_active"`
	SessionID      string `json:"session_id"`
}

// Run reads the Stop payload from stdin, drains the session's queued wakes, writes
// them to errOut and returns 2 (the delivery) — or 0 on every failure path.
func Run(ctx context.Context, stdin io.Reader, drainer Drainer, errOut io.Writer) int {
	var p payload
	if err := json.NewDecoder(stdin).Decode(&p); err != nil {
		return 0
	}
	if p.StopHookActive {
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
	fmt.Fprintln(errOut, Render(items))
	return 2
}
