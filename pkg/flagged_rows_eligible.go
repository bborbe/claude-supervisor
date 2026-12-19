// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"context"
	"fmt"
	"io"
	"strings"
	"time"
)

// FlaggedEligible returns the consumer's gate reason when the page is INELIGIBLE, or
// "" when it is eligible — the port of `flagged-rows.py`'s `eligible(block, kind,
// today)`.
//
// The gate asks only whether the flag is SET: whether a set flag ADMITS is
// `Refusals`'s token to emit, never this gate's reason to swallow. Asking
// `FlagAdmits` here would relabel an agent-set flag as "not flagged" and make the
// `agent-set-flag` refusal branch unreachable — the mislabel the provenance rule
// exists to prevent.
//
// `block` is the page's frontmatter block as `FlaggedReadBlock` returns it; "" is
// the Go spelling of Python's None and answers "unreadable page".
//
// A `defer_date` that does not parse is withheld as "deferred" and its parse detail
// is written to warn when warn is non-nil — the Python prints it to stderr.
//
// The golden rows in testdata/flagged_eligible_golden.jsonl were captured from the
// Python by testdata/capture_flagged_eligible.py before this port existed.
func FlaggedEligible(ctx context.Context, block, kind string, now time.Time, warn io.Writer) string {
	if block == "" {
		return "unreadable page"
	}
	if !FlagSet(block, kind) {
		return "not flagged"
	}
	status := strings.TrimSpace(FlaggedField(block, "status"))
	if status != "in_progress" {
		if status == "" {
			return "status is <none>"
		}
		return "status is " + status
	}
	state, _, err := DeferState(ctx, FlaggedField(block, "defer_date"), now)
	if state == DeferInvalid && warn != nil {
		fmt.Fprintf(warn, "flagged-rows: %s — treating as deferred\n", err)
	}
	if state == DeferDeferred || state == DeferInvalid {
		return "deferred"
	}
	return ""
}
