// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package attentionanswer

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/bborbe/claude-supervisor/pkg/permissiontier"
)

// ExitNotDelivered is the exit code for a verdict that was stored but not observed delivered.
const ExitNotDelivered = 3

// ClaimMismatchReason is the store's reason for refusing an answer whose resolver no longer
// matches the live claim.
const ClaimMismatchReason = "answer resolver does not match the live claim"

// PermissionTierRefusal explains why this arm must not answer this permission card, or "" when
// it may.
//
// The card's payload is classified with the SAME classifier the placement measurement uses, so
// "operator" means one thing in both: an operator-tier prompt settled by a lower tier is the
// breach the control counts. Fail closed — a payload naming no tool reads as `operator`, which
// is how the measurement reads it too.
func PermissionTierRefusal(
	item Item,
	answeredBy string,
	entries []permissiontier.AllowlistEntry,
) string {
	if IsOperatorArm(answeredBy) {
		return ""
	}
	verdict := permissiontier.TierForPayload(item.Payload, entries, true)
	switch verdict.Tier {
	case "operator":
		reason := verdict.Reason
		if reason == "" {
			reason = "operator-only"
		}
		return "operator tier: " + reason
	case "allowlist", "manager":
		return ""
	default:
		return fmt.Sprintf("unknown tier %q reads as operator", verdict.Tier)
	}
}

// CmdAnswerPermission answers a permission-class item with a verdict and reports whether it
// landed.
//
// The delivery is the spawning supervisor server polling the store, so this never prints
// TARGET. A TARGET line here would be harmful rather than merely useless: the wrapping command
// branches on it, and a session cannot release another session's parked gate.
//
// ⚠️ The POST is not the delivery, so it is not reported as one. After the write this reads the
// store's delivery report for a bounded wait and claims `ANSWERED` only on an observed
// `delivered`. Anything else prints `RECORDED` plus a `NOT_DELIVERED` / `UNCONFIRMED` line and
// exits ExitNotDelivered: the verdict is in the store, and the worker is still parked.
func CmdAnswerPermission(
	ctx context.Context,
	cfg Config,
	item Item,
	answeredBy, resolvedBy, decision, answerText string,
	out io.Writer,
) int {
	itemID := item.ItemID
	if !containsString(Decisions, decision) {
		given := decision
		if given == "" {
			given = "nothing"
		}
		_, _ = fmt.Fprintf(out,
			"REFUSED: %s is permission-class and needs --decision %s; got %q. "+
				"Neither default is safe, so this arm has none.\n",
			itemID, strings.Join(Decisions, "|"), given)
		return 2
	}
	// The tier gate, after the decision gate: an operator-tier prompt is the operator's, and a
	// lower tier settling it is the SC3 breach — refused before the store is written at all.
	if refusal := PermissionTierRefusal(item, answeredBy, cfg.Allowlist); refusal != "" {
		_, _ = fmt.Fprintf(out,
			"REFUSED: %s: %s — an operator-tier gate is the operator's; "+
				"answer it on the board or with /supervisor:attention-next\n", itemID, refusal)
		return 2
	}
	if resolvedBy == "" {
		resolvedBy = ResolvedSessionID()
	}
	// `answer` only when a text was given: a plain permission verdict keeps the exact call
	// shape it had before (and the schema stores no empty answer field).
	var answerBody map[string]any
	if answerText != "" {
		answerBody = map[string]any{"kind": "text", "value": answerText}
	}

	usedInvocation := ""
	post := func(current Item) (Answer, error) {
		usedInvocation = ""
		if current.CanRelease {
			usedInvocation = current.InvocationID
		}
		return PostAnswer(ctx, cfg, itemID, answeredBy, resolvedBy, decision, answerBody,
			AnswerOptions{InvocationID: usedInvocation})
	}

	answered, err := post(item)
	if err != nil {
		var status *StatusError
		// ⚠️ The claim can register BETWEEN the item read and this POST. The read said
		// `can_release: false`, so no invocation_id was sent; the hook then claimed the card,
		// and the store refuses the session resolver with `answer resolver does not match the
		// live claim`. Bounded to ONE re-read and ONE repost: a second refusal is reported
		// rather than looped.
		if !asStatus(err, &status) || status.Code != 409 || !claimMismatch(status.Body) {
			return answerFailed(ctx, cfg, out, itemID, err, "deliver", answeredBy)
		}
		fresh, ok := awaitClaim(ctx, cfg, itemID)
		if !ok {
			return answerFailed(ctx, cfg, out, itemID, err, "deliver", answeredBy)
		}
		answered, err = post(fresh)
		if err != nil {
			return answerFailed(ctx, cfg, out, itemID, err, "deliver", answeredBy)
		}
	}

	status, carrier, reason := WaitForDelivery(
		ctx, cfg, itemID, answered.AnsweredAt, DeliveryWaitSeconds(),
	)
	stamp := fmt.Sprintf("%s at %s by %s", itemID, answered.AnsweredAt, answered.AnsweredBy)
	if status == "delivered" {
		_, _ = fmt.Fprintf(out, "ANSWERED: %s\n", stamp)
	} else {
		_, _ = fmt.Fprintf(out, "RECORDED: %s -- verdict stored, NOT observed delivered\n", stamp)
	}
	// Report the resolver the store actually recorded, not the one this arm would have sent.
	recordedResolver := resolvedBy
	if usedInvocation != "" {
		recordedResolver = "invocation:" + usedInvocation
	}
	if recordedResolver != "" {
		_, _ = fmt.Fprintf(out, "RESOLVED_BY: %s\n", recordedResolver)
	} else {
		_, _ = fmt.Fprintln(out,
			"RESOLVED_BY: unknown -- CLAUDE_CODE_SESSION_ID unset, so this item will read as unresolved")
	}
	_, _ = fmt.Fprintf(out, "DECISION: %s\n", decision)
	// The same attribution marker the message path writes. Derived from the arm, never
	// defaulted: a manager's verdict must not be recorded as the operator's.
	answererSession, answererKind := AnswererForArm(answeredBy, resolvedBy)
	_ = WriteAnswerMarker(cfg.StateDir, item.ProducerID, answererSession, answererKind)
	PrintFinality(itemID, out)
	return reportDelivery(out, status, carrier, reason)
}

// answerFailed reports one failed store write.
func answerFailed(
	ctx context.Context,
	cfg Config,
	out io.Writer,
	itemID string,
	err error,
	verb, answeredBy string,
) int {
	var status *StatusError
	switch {
	case asStatus(err, &status) && status.Code == 409:
		// 409 covers more than one failure; only the body's code says which, and either way
		// this arm did not win, so it must not route.
		_, _ = fmt.Fprintln(out, AnswerConflictLine(itemID, StoreErrorCode(status.Body), verb, answeredBy))
	case asStatus(err, &status):
		_, _ = fmt.Fprintf(out, "FAILED: store returned %d for %s\n", status.Code, itemID)
		if explanation := StoreExplanation(status.Body); explanation != "" {
			_, _ = fmt.Fprintf(out, "REASON: %s\n", explanation)
		}
	default:
		return storeFailure(ctx, cfg, err, out)
	}
	return 1
}

// reportDelivery prints the delivery verdict and returns the exit code it implies.
func reportDelivery(out io.Writer, status, carrier, reason string) int {
	by := carrier
	if by == "" {
		by = "unknown carrier"
	}
	switch status {
	case "delivered":
		_, _ = fmt.Fprintf(out, "DELIVERY: delivered by %s -- do NOT SendMessage\n", by)
		return 0
	case "failed", "held":
		_, _ = fmt.Fprintf(out,
			"NOT_DELIVERED: %s by %s -- the asking session is still parked; "+
				"do NOT SendMessage, and do not report this gate as answered\n", status, by)
		return ExitNotDelivered
	default:
		unconfirmed := reason
		if unconfirmed == "" {
			unconfirmed = status
		}
		_, _ = fmt.Fprintf(out,
			"UNCONFIRMED: %s after %gs -- no carrier reported delivery, so the asking session "+
				"may still be parked; do NOT SendMessage, and do not report this gate as answered\n",
			unconfirmed, DeliveryWaitSeconds().Seconds())
		return ExitNotDelivered
	}
}

// claimMismatch reports whether this 409 body is the store's claim-mismatch refusal.
//
// ⚠️ Keyed on the REASON, not the code: `VALIDATION_ERROR` is every validation failure, and a
// retry bound to it would re-post an answer no re-read can fix. Every step is shape-guarded —
// a body of `["not","an","object"]`, `"a string"`, `42` or `null` is valid JSON and then has no
// `.get`.
func claimMismatch(body []byte) bool {
	var parsed map[string]any
	if err := json.Unmarshal(body, &parsed); err != nil {
		return false
	}
	errorObject, ok := parsed["error"].(map[string]any)
	if !ok {
		return false
	}
	details, ok := errorObject["details"].(map[string]any)
	if !ok {
		return false
	}
	reason, _ := details["reason"].(string)
	return reason == ClaimMismatchReason
}

// awaitClaim returns the item once the hook's claim has landed, or false when the budget
// expires. Bounded on purpose: a hook that never claims must be reported, not waited on.
func awaitClaim(ctx context.Context, cfg Config, itemID string) (Item, bool) {
	waited := time.Duration(0)
	for {
		fresh, err := FetchItem(ctx, cfg, itemID)
		if err == nil && fresh.CanRelease {
			return fresh, true
		}
		if waited >= cfg.ClaimWait {
			return Item{}, false
		}
		if cfg.Sleep != nil {
			cfg.Sleep(cfg.ClaimPoll)
		}
		waited += cfg.ClaimPoll
	}
}
