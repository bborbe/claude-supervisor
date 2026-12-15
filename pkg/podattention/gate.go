// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package podattention

import (
	"fmt"
	"io"
	"time"
)

// GateArgs is the `gate` arm's parsed input.
type GateArgs struct {
	ProducerID  string
	DedupKey    string
	Payload     string
	LivenessRef string
	ExpiresAt   string
	// Timeout is the caller's `--timeout`: both the card's default deadline and the
	// wall-clock budget this arm waits for a verdict.
	Timeout float64
	// Interval is the poll interval, in seconds.
	Interval float64
}

// GateDeps is the `gate` arm's environment.
type GateDeps struct {
	StoreDeps
	Environ map[string]string
	Now     func() time.Time
	// Clock is a monotonic seconds reading, injected so the wait is testable.
	Clock func() float64
	// Sleep is injected for the same reason.
	Sleep func(seconds float64)
	Out   io.Writer
}

// CmdGate posts a permission-class card, then blocks until a verdict or the deadline.
//
// ⚠️ **Fail-open on every path:** an error, a malformed response, or the deadline prints
// `NO_DECISION:` and exits non-zero WITHOUT a verdict. A default of allow would release a
// gate nobody approved; a default of deny would refuse one nobody refused. Neither is safe
// to assume, so this arm has no default — the same rule `attention-answer.py` applies to
// `--decision`.
func CmdGate(args GateArgs, deps GateDeps) int {
	if Guard(deps.StoreDeps, deps.Out) {
		return 2
	}
	producerID := ProducerOrRefuse(args.ProducerID, deps.Environ, deps.Out)
	if producerID == "" {
		return 2
	}
	expiresAt, err := ExpiresAtOrDefault(args.ExpiresAt, args.Timeout, deps.Now())
	if err != nil {
		_, _ = fmt.Fprintf(deps.Out, "REFUSED: %s\n", err.Error())
		return 2
	}
	item, err := PostItem(deps.StoreDeps, PostRequest{
		Mechanism:   "permission",
		ProducerID:  producerID,
		DedupKey:    args.DedupKey,
		Payload:     args.Payload,
		LivenessRef: args.LivenessRef,
		ExpiresAt:   expiresAt,
	})
	if err != nil {
		_, _ = fmt.Fprintf(deps.Out, "FAILED: %s\n", err.Error())
		return 1
	}
	itemID, _ := item["item_id"].(string)
	_, _ = fmt.Fprintf(deps.Out, "ITEM_ID: %s\n", pyStr(item["item_id"]))

	deadline := deps.Clock() + args.Timeout
	lastReason := "no poll completed"
	for {
		current, err := FetchItem(deps.StoreDeps, itemID)
		if err != nil {
			// ⚠️ A 404 is the ordinary case: the item was closed or pruned. Either way
			// there is no verdict to read, and guessing one is the failure this arm
			// forbids.
			if storeErr, ok := err.(*StoreError); ok {
				lastReason = fmt.Sprintf("store returned %d for %s", storeErr.Code, itemID)
			} else {
				lastReason = fmt.Sprintf("store unreachable (%s)", err.Error())
			}
			current = nil
		}
		if current != nil {
			v := Judge(current)
			lastReason = v.Reason
			if v.OK {
				_, _ = fmt.Fprintf(deps.Out, "DECISION: %s -- %s\n", v.Decision, v.Reason)
				return 0
			}
		}
		if deps.Clock()+args.Interval >= deadline {
			_, _ = fmt.Fprintf(deps.Out, "NO_DECISION: %s\n", lastReason)
			return 1
		}
		deps.Sleep(args.Interval)
	}
}
