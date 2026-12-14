// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package podattention

import (
	"fmt"
	"io"
	"time"
)

// StoreError is a non-2xx answer from the store.
//
// ⚠️ **The status code and the store's own body are carried together.** A bare "returned
// 400" names no field; the body is the message that points straight at the bad field
// instead of costing a round of probing.
type StoreError struct {
	Code   int
	Detail string
}

// Error renders the store's refusal.
func (e *StoreError) Error() string {
	return fmt.Sprintf("store returned %d for the push -- %s", e.Code, e.Detail)
}

// AskArgs is the `ask` arm's parsed input.
type AskArgs struct {
	ProducerID     string
	DedupKey       string
	Payload        string
	Option         []string
	Recommend      string
	InterruptClass string
	LivenessRef    string
	ExpiresAt      string
}

// AskDeps is the `ask` arm's environment.
type AskDeps struct {
	StoreDeps
	// Environ supplies CLAUDE_CODE_SESSION_ID.
	Environ map[string]string
	// AskTTLRaw is POD_ATTENTION_ASK_TTL_HOURS, or "".
	AskTTLRaw string
	// Now is the clock the default deadline is computed from.
	Now func() time.Time
	// Out receives every printed line.
	Out io.Writer
}

// CmdAsk posts one message-class card and returns the exit code.
//
// Exit codes match the Python's: 2 for a refusal, 1 for a store failure, 0 on success.
func CmdAsk(args AskArgs, deps AskDeps) int {
	if Guard(deps.StoreDeps, deps.Out) {
		return 2
	}
	producerID := ProducerOrRefuse(args.ProducerID, deps.Environ, deps.Out)
	if producerID == "" {
		return 2
	}
	ttlSeconds, err := AskTTLSeconds(deps.AskTTLRaw)
	if err != nil {
		_, _ = fmt.Fprintf(deps.Out, "REFUSED: %s\n", err.Error())
		return 2
	}
	options, err := BuildOptions(args.Option, args.Recommend)
	if err != nil {
		_, _ = fmt.Fprintf(deps.Out, "REFUSED: %s\n", err.Error())
		return 2
	}
	expiresAt, err := ExpiresAtOrDefault(args.ExpiresAt, ttlSeconds, deps.Now())
	if err != nil {
		_, _ = fmt.Fprintf(deps.Out, "REFUSED: %s\n", err.Error())
		return 2
	}
	item, err := PostItem(deps.StoreDeps, PostRequest{
		Mechanism:      "message",
		ProducerID:     producerID,
		DedupKey:       args.DedupKey,
		Payload:        args.Payload,
		Options:        options,
		InterruptClass: args.InterruptClass,
		LivenessRef:    args.LivenessRef,
		ExpiresAt:      expiresAt,
	})
	if err != nil {
		_, _ = fmt.Fprintf(deps.Out, "FAILED: %s\n", err.Error())
		return 1
	}
	_, _ = fmt.Fprintf(deps.Out, "ITEM_ID: %s\n", pyStr(item["item_id"]))
	return 0
}
