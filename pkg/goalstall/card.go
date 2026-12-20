// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package goalstall

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"time"

	"github.com/bborbe/claude-supervisor/pkg"
	"github.com/bborbe/claude-supervisor/pkg/attentionaskpost"
)

// DedupKey is the recheck card's store key — one per goal and criterion.
func DedupKey(subject, criterion string) string {
	return "goal-recheck-" + slugOrHash(subject) + "-" + slugOrHash(criterion)
}

// cardOptions is the parsed `goal-stall card` invocation.
type cardOptions struct {
	subject    string
	criterion  string
	payload    string
	context    string
	options    []string
	recommend  string
	producerID string
	storeURL   string
	asJSON     bool
}

// runCard posts one recheck card unless a card with the same dedup key is
// already open. It owns the dedup check, so the round never stacks a second
// card while the first is unanswered.
func runCard(ctx context.Context, opts cardOptions, now time.Time, out, errOut io.Writer) int {
	key := DedupKey(opts.subject, opts.criterion)
	open, err := pkg.NewBoardStore(opts.storeURL, nil).Open(ctx)
	if err != nil {
		fmt.Fprintf(errOut, "FAILED: attention store unreadable — %v\n", err)
		return ExitError
	}
	for _, item := range open {
		if item.DedupKey == key {
			printCard(out, opts.asJSON, key, "open", item.ItemID)
			return ExitOK
		}
	}
	itemID, err := postCard(ctx, opts, key, now)
	if err != nil {
		fmt.Fprintf(errOut, "FAILED: %v\n", err)
		return ExitError
	}
	printCard(out, opts.asJSON, key, "posted", itemID)
	return ExitOK
}

func postCard(ctx context.Context, opts cardOptions, key string, now time.Time) (string, error) {
	expiresAt, err := attentionaskpost.ExpiresAtOrDefault("", now)
	if err != nil {
		return "", err
	}
	options := make([]pkg.AttentionOption, 0, len(opts.options))
	for _, label := range opts.options {
		options = append(options, pkg.AttentionOption{
			Label: label, Recommended: label == opts.recommend,
		})
	}
	return pkg.NewAttentionPoster(opts.storeURL, nil).Post(ctx, pkg.AttentionPostRequest{
		ProducerID:      opts.producerID,
		ProducerKind:    "manager",
		LivenessRef:     "owner:" + opts.producerID,
		DedupKey:        key,
		InterruptClass:  "pick",
		Payload:         opts.payload,
		AnswerMechanism: "message",
		Context:         opts.context,
		Options:         options,
		ExpiresAt:       expiresAt,
	})
}

func printCard(out io.Writer, asJSON bool, key, state, itemID string) {
	if asJSON {
		body, _ := json.Marshal(map[string]string{
			"dedup_key": key, "state": state, "item_id": itemID,
		})
		fmt.Fprintln(out, string(body))
		return
	}
	fmt.Fprintf(out, "card: %s — %s %s\n", key, state, itemID)
}
