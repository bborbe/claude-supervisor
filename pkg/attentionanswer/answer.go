// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package attentionanswer

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"regexp"
	"strings"

	"github.com/bborbe/errors"
)

// The `answer` half of `attention-answer.py`, message-class path: the store write, the 409
// conflict lines, the finality warning, and the two refusals that run before any write.
//
// This half is a library awaiting its caller. The `answer` verb is registered only when the
// Stop-hook mirror branch and the permission-delivery path land (slice (c)) — wiring it now
// would answer a mirror card or a permission card with a message-branch reply, which is a
// behaviour change, not a port.

// Decisions are the verdicts a `--decision` may carry.
var Decisions = []string{"allow", "deny"}

// OperatorReservedForms hand work to the operator, so a lower arm may not settle a card
// whose payload carries one.
var OperatorReservedForms = []string{"you run:", "approve:", "review:"}

// OperatorReservedActions are the acts the operator's standing rules reserve.
var OperatorReservedActions = []string{
	"merge", "deploy", "apply", "release", "secret", "secrets",
	"credential", "credentials", "prod", "production",
}

// StoreErrorCodes name the store's refusals a 409 can carry.
const (
	StoreCodeItemClosed             = "ITEM_CLOSED"
	StoreCodeAlreadyAnswered        = "ALREADY_ANSWERED"
	StoreCodeManagerTierAnswerGrace = "MANAGER_TIER_ANSWER_GRACE"
)

// MessageAnswerFields returns the store-body fields a message-class `--decision` names, or a
// refusal.
//
// A `message` card's answer is the option label that was picked, not a permission verdict:
// the store records the label as `answer: {kind, value}` and a verdict as `decision`.
func MessageAnswerFields(item Item, decision string) (map[string]any, string) {
	if decision == "" {
		return nil, ""
	}
	if containsString(Decisions, decision) {
		return map[string]any{"decision": decision}, ""
	}
	labels := make([]string, 0, len(item.Options))
	for _, option := range item.Options {
		if option.Label != "" {
			labels = append(labels, option.Label)
		}
	}
	for _, label := range labels {
		if label == decision {
			return map[string]any{
				"answer": map[string]any{"kind": "option", "value": decision},
			}, ""
		}
	}
	joined := strings.Join(Decisions, "|")
	if len(labels) > 0 {
		return nil, fmt.Sprintf("%q is neither a decision (%s) nor one of this card's options (%s)",
			decision, joined, strings.Join(labels, ", "))
	}
	return nil, fmt.Sprintf(
		"%q is not a decision (%s), and this card declares no options to match it against",
		decision, joined)
}

// OperatorReservedPayloadRefusal returns why this arm must not answer this message-class
// card, or "" when it may.
//
// ⚠️ Narrow on purpose, and NOT the permission tier classifier. That classifier reads any
// payload naming no tool as `operator` — correct for a permission prompt and wrong here,
// because every pick payload names no tool, so applying it verbatim would refuse every
// manager answer to every pick. This fires only on the reserved forms and actions.
func OperatorReservedPayloadRefusal(item Item, answeredBy string) string {
	if IsOperatorArm(answeredBy) {
		return ""
	}
	payload := strings.ToLower(item.Payload)
	for _, form := range OperatorReservedForms {
		if strings.Contains(payload, form) {
			return fmt.Sprintf("operator-only ask: the payload carries `%s`", form)
		}
	}
	for _, action := range OperatorReservedActions {
		pattern := regexp.MustCompile(`\b` + regexp.QuoteMeta(action) + `\b`)
		if pattern.MatchString(payload) {
			return fmt.Sprintf("operator-only action: the payload names `%s`", action)
		}
	}
	return ""
}

// PrintFinality says, at write time, that the record this command just made cannot be
// corrected. The store's answer is a compare-and-set, so a second verdict is refused with
// ALREADY_ANSWERED — a wrong or empty answer consumes the card.
func PrintFinality(itemID string, out io.Writer) {
	_, _ = fmt.Fprintf(out,
		"FINAL: %s is now answered -- the store refuses a second verdict (ALREADY_ANSWERED), "+
			"so a wrong or empty answer cannot be corrected. Read the record back before "+
			"reporting this gate settled.\n", itemID)
}

// StoreErrorCode is the store's `error.code` from a failed response, or "" when unreadable.
//
// "" rather than a guess: a body this arm cannot read is not evidence of either failure, and
// naming one would report a cleared card as a lost race or the reverse.
func StoreErrorCode(body []byte) string {
	var payload struct {
		Error struct {
			Code string `json:"code"`
		} `json:"error"`
	}
	if json.Unmarshal(body, &payload) != nil {
		return ""
	}
	return payload.Error.Code
}

// AnswerConflictLine is the line for a 409 on an answer, named by the store's own code.
//
// `verb` is the act this branch must not take next — "send" for a message item, "deliver"
// for a permission one — so each branch keeps its own word for what it is refusing.
//
// ⚠️ `ITEM_CLOSED` does not name a cause, deliberately: the dead-session sweep, the
// compact-crossing clear, a forwarded SessionEnd and the compact-approval clear all leave
// the same closed row with no actor, so the record establishes that the gate was never
// answered and nothing about why. `MANAGER_TIER_ANSWER_GRACE` is a time-bounded refusal, not
// a terminal one. The `LOST:` fallback asserts no cause at all, because it fires on a code
// this arm could not read — strictly less evidence than ITEM_CLOSED carries.
func AnswerConflictLine(itemID, code, verb, answeredBy string) string {
	switch code {
	case StoreCodeItemClosed:
		return fmt.Sprintf(
			"ITEM_CLOSED: %s left the queue before this answer arrived and no verdict was "+
				"recorded; the store does not record why -- the dead-session sweep, the "+
				"compact-crossing clear, a forwarded SessionEnd and the compact-approval "+
				"clear all leave the same closed row with no actor, and one of them is not a "+
				"producer exit at all, so no arm can establish the cause and none can answer "+
				"it now; do not %s", itemID, verb)
	case StoreCodeAlreadyAnswered:
		return fmt.Sprintf(
			"ALREADY_ANSWERED: %s already has a verdict from another arm; do not %s",
			itemID, verb)
	case StoreCodeManagerTierAnswerGrace:
		arm := answeredBy
		if arm == "" {
			arm = "this arm"
		}
		return fmt.Sprintf(
			"MANAGER_TIER_ANSWER_GRACE: %s is held for a manager and %s may not answer it "+
				"yet -- this is a time-bounded refusal, not a terminal one: retry after the "+
				"120 s grace window, or leave the card to the manager; do not %s",
			itemID, arm, verb)
	default:
		return fmt.Sprintf(
			"LOST: %s was not answered by this arm -- the store refused it with a code this "+
				"arm cannot read, so it cannot say whether the card already had a verdict or "+
				"had left the queue; do not %s", itemID, verb)
	}
}

// Answer is the store's answer record, modelled to the fields the output reads.
type Answer struct {
	AnsweredAt string `json:"answered_at"`
	AnsweredBy string `json:"answered_by"`
}

// AnswerOptions carries the fields only the permission branch sends.
type AnswerOptions struct {
	// InvocationID names the live claim this answer releases. The store derives
	// `resolved_by = "invocation:" + id` from it — the only value the waiting hook releases on.
	InvocationID string
}

// PostAnswer writes one answer.
//
// `resolved_by` is omitted rather than sent empty: downstream, "" is a set value, not an
// absent one, so a blank would read as a manager resolution. `decision` and `answer` follow
// the same rule — an omitted decision would otherwise store a *present* field holding no
// verdict.
func PostAnswer(
	ctx context.Context,
	cfg Config,
	itemID, answeredBy, resolvedBy, decision string,
	answer map[string]any,
	options ...AnswerOptions,
) (Answer, error) {
	body := map[string]any{"answered_by": answeredBy}
	if resolvedBy != "" {
		body["resolved_by"] = resolvedBy
	}
	if decision != "" {
		body["decision"] = decision
	}
	if answer != nil {
		body["answer"] = answer
	}
	if len(options) > 0 && options[0].InvocationID != "" {
		body["invocation_id"] = options[0].InvocationID
	}
	encoded, err := json.Marshal(body)
	if err != nil {
		return Answer{}, errors.Wrap(ctx, err, "marshal answer body")
	}
	request, err := newJSONRequest(ctx, cfg.StoreURL+"/api/1.0/attention/"+itemID+"/answer", encoded)
	if err != nil {
		return Answer{}, err
	}
	// A spawned child has no CLAUDE_CODE_SESSION_ID, so it has no `resolved_by` to send and
	// its answer would be unverifiable. The wrapper mints a token per child and injects the
	// pair; presenting it proves the CHILD's identity. Both halves are required — a token
	// alone says nothing about which child holds it, so a partial pair is dropped.
	childToken := os.Getenv("ATTENTION_CHILD_TOKEN")
	childSession := os.Getenv("ATTENTION_CHILD_SESSION_ID")
	if childToken != "" && childSession != "" {
		request.Header.Set("X-Child-Token", childToken)
		request.Header.Set("X-Child-Session", childSession)
	}
	var record Answer
	if err := doJSON(cfg, request, &record); err != nil {
		return Answer{}, err
	}
	return record, nil
}
