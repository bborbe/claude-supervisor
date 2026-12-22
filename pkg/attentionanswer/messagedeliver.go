// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package attentionanswer

import (
	"bytes"
	"context"
	"fmt"
	"strings"

	"github.com/bborbe/claude-supervisor/pkg/delivermessage"
)

// MessageDeliveryText is the message delivered to the card's producer session: the chosen
// answer, named with the card it answers so the producer can match it to its own ask.
func MessageDeliveryText(item Item, answerValue string) string {
	if answerValue == "" {
		return ""
	}
	return fmt.Sprintf("Answer to your attention card %s: %s", item.ItemID, answerValue)
}

// ShellQuote single-quotes s for a POSIX shell: every embedded single quote becomes
// '\'' so the text is one literal argument whatever characters it carries.
func ShellQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

// DeliverMessageText sends one message to a live session through the deliver-message
// channel and returns the channel's exit code and output.
func DeliverMessageText(ctx context.Context, sessionID, text string) (int, string) {
	var buf bytes.Buffer
	code := delivermessage.RunWithDeps(
		ctx,
		[]string{"--session-id", sessionID, "--text", text},
		&buf,
		&buf,
		delivermessage.DefaultDeps(),
	)
	return code, buf.String()
}

// DeliverMessageAnswer delivers a recorded message-class answer to the card's producer
// session, so the answer reaches the session that asked instead of stopping at the store
// record.
//
// ⚠️ The store records the answer; the message branch never delivered it (the package
// header's gap). A `decision` answer is delivered as its verdict word, an option answer as
// its label. A non-nil cfg.Deliver is the injected channel (tests); nil uses the production
// deliver-message channel.
func DeliverMessageAnswer(
	ctx context.Context,
	cfg Config,
	item Item,
	answerValue string,
) (bool, string) {
	text := MessageDeliveryText(item, answerValue)
	if text == "" {
		return false, "no answer value to deliver"
	}
	if item.ProducerID == "" {
		return false, "card carries no producer session"
	}
	deliver := cfg.Deliver
	if deliver == nil {
		deliver = DeliverMessageText
	}
	code, output := deliver(ctx, item.ProducerID, text)
	if code != 0 {
		return false, fmt.Sprintf("deliver-message exited %d: %s", code, strings.TrimSpace(output))
	}
	return true, ""
}
