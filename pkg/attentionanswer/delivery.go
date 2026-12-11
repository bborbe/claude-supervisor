// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package attentionanswer

import (
	"context"
	"math"
	"os"
	"strconv"
	"time"
)

// The bounded delivery wait: after a permission answer is written, the store's delivery
// report is polled until it settles, because the POST is not the delivery.

const (
	// DefaultDeliveryWaitSeconds bounds the wait for the store's delivery report.
	//
	// ⚠️ It must outlast the poller's IDLE interval, not its busy one: the poller reads every
	// 2 s while an item is open but every 30 s when nothing is, so an answer can be picked up
	// up to 30 s after it lands. A shorter bound would report a slow-but-working delivery as
	// unconfirmed.
	DefaultDeliveryWaitSeconds = 35 * time.Second
	// MaxDeliveryWaitSeconds is the ceiling on the override. An unbounded wait is the
	// pre-fix bug on a slower clock: the caller still cannot tell a delivered answer from an
	// undelivered one, it just stops returning.
	MaxDeliveryWaitSeconds = 600 * time.Second
	// DeliveryPollSeconds is the interval between reads.
	DeliveryPollSeconds = time.Second
)

// DeliveryTerminal are the report statuses that settle the question. `never_attempted` and
// `pre_trail_unknown` do not: they mean no carrier has written yet.
var DeliveryTerminal = []string{"delivered", "failed", "held"}

// DeliveryWaitSeconds is the bounded wait, from `ATTENTION_DELIVERY_WAIT` or the default.
//
// ⚠️ A bare parse is not enough. `nan` and `inf` both parse, and the loop bounds itself with
// a deadline comparison — a NaN deadline makes that comparison permanently false, so the loop
// never exits and the command hangs instead of reporting. Non-finite, non-positive and
// oversized values all fall back to a bound rather than becoming one.
func DeliveryWaitSeconds() time.Duration {
	raw := os.Getenv("ATTENTION_DELIVERY_WAIT")
	if raw == "" {
		return DefaultDeliveryWaitSeconds
	}
	value, err := strconv.ParseFloat(raw, 64)
	if err != nil || math.IsNaN(value) || math.IsInf(value, 0) || value <= 0 {
		return DefaultDeliveryWaitSeconds
	}
	bound := time.Duration(value * float64(time.Second))
	if bound > MaxDeliveryWaitSeconds {
		return MaxDeliveryWaitSeconds
	}
	return bound
}

// DeliveryReport is the store's delivery report for one item.
type DeliveryReport struct {
	Status      string `json:"status"`
	Carrier     string `json:"carrier"`
	AttemptedAt string `json:"attempted_at"`
}

// FetchDelivery reads the store's delivery report for itemID.
func FetchDelivery(ctx context.Context, cfg Config, itemID string) (DeliveryReport, error) {
	var report DeliveryReport
	err := getJSON(ctx, cfg, cfg.StoreURL+"/api/1.0/attention/"+itemID+"/attempt", &report)
	return report, err
}

// WaitForDelivery polls the delivery report until it settles or the bound runs out.
//
// It returns the terminal status when one was observed; otherwise the last non-terminal
// status read, or "" when no well-formed report was ever read — and `reason` says why.
//
// ⚠️ `since` is the answer's `answered_at`. A terminal report written BEFORE it is skipped,
// never returned: the settle arm writes a `held` attempt while a manager-tier gate is OPEN,
// and a report read straight after the answer would otherwise be reported as this answer's
// outcome — `held by tier-manager` — before any carrier had a chance to deliver. A window of
// only pre-answer reports returns "", so the caller prints UNCONFIRMED rather than a false
// NOT_DELIVERED.
//
// ⚠️ An unreadable report is never read as delivered, nor as failed: only a report carrying
// `status` decides anything.
//
// ⚠️ Every read is clamped to the budget that is left, so the bound this returns within is
// the one the caller is told about.
func WaitForDelivery(
	ctx context.Context,
	cfg Config,
	itemID, since string,
	wait time.Duration,
) (status, carrier, reason string) {
	deadline := time.Now().Add(wait)
	status, carrier, reason = "", "", "no report read"
	for {
		remaining := time.Until(deadline)
		if remaining <= 0 {
			return status, carrier, reason
		}
		readCfg := cfg
		if remaining < cfg.Timeout {
			readCfg.Timeout = remaining
		}
		report, err := FetchDelivery(ctx, readCfg, itemID)
		if err != nil {
			status, reason = "", "delivery report unreadable ("+err.Error()+")"
		} else if report.Status == "" {
			status, reason = "", "delivery report unreadable (no status field)"
		} else if writtenBeforeAnswer(report, since) {
			// Pre-answer state (the settle arm's `held`): not this answer's delivery. Leave
			// the last real status untouched.
			reason = "only a pre-answer report so far"
		} else {
			status, carrier, reason = report.Status, report.Carrier, ""
			if containsString(DeliveryTerminal, status) {
				return status, carrier, reason
			}
		}
		remaining = time.Until(deadline)
		if remaining <= 0 {
			return status, carrier, reason
		}
		sleep := DeliveryPollSeconds
		if remaining < sleep {
			sleep = remaining
		}
		select {
		case <-ctx.Done():
			return status, carrier, reason
		case <-time.After(sleep):
		}
	}
}

// writtenBeforeAnswer reports whether the report predates the answer, so it describes the
// PRE-answer state rather than this answer's delivery. An absent `since` or `attempted_at`
// falls back to accepting any terminal report.
func writtenBeforeAnswer(report DeliveryReport, since string) bool {
	answered, ok := parseTimestamp(since)
	if !ok {
		return false
	}
	attempted, ok := parseTimestamp(report.AttemptedAt)
	if !ok {
		return false
	}
	return attempted.Before(answered)
}

// parseTimestamp reads an RFC3339 timestamp. A naive value is read as UTC so the comparison
// never fails on a tz-aware/naive mismatch.
func parseTimestamp(value string) (time.Time, bool) {
	if value == "" {
		return time.Time{}, false
	}
	if parsed, err := time.Parse(time.RFC3339, value); err == nil {
		return parsed, true
	}
	if parsed, err := time.Parse("2006-01-02T15:04:05", value); err == nil {
		return parsed.UTC(), true
	}
	return time.Time{}, false
}
