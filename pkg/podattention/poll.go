// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package podattention

import (
	"fmt"
	"io"

	"github.com/bborbe/claude-supervisor/pkg/answeredattribution"
)

// RenderPoll prints the poll terminal for any item class and returns the exit code.
func RenderPoll(item map[string]any, out io.Writer) int {
	if mechanism, _ := item["answer_mechanism"].(string); mechanism == "permission" {
		v := Judge(item)
		if v.OK {
			_, _ = fmt.Fprintf(out, "ANSWERED: %s -- %s\n", v.Decision, v.Reason)
			return 0
		}
		// ⚠️ **A permission item that has not settled is OPEN-shaped to a caller:** the
		// gate is not released. Reporting the reason is what separates "not yet" from
		// "moved on evidence nobody supplied".
		state, _ := item["state"].(string)
		if state == "open" {
			_, _ = fmt.Fprintln(out, "OPEN")
		} else {
			_, _ = fmt.Fprintf(out, "NOT_OPERATOR_ANSWERED: %s\n", v.Reason)
		}
		return 0
	}
	described := DescribeAnswer(item)
	classified := answeredattribution.Classify(item).Verdict
	// ⚠️ **Keyed on `state`, not on the classifier alone.** `OPEN` is the one terminal
	// that means "still unanswered", and printing it for a record that has left `open`
	// makes a reap read exactly like a live gate. A reap is precisely this shape: no
	// answer content and no act, because the session sweep, the compact-crossing clear, a
	// forwarded SessionEnd and a close-on-approval all post an empty body with no
	// `answered_by`.
	state, _ := item["state"].(string)
	if classified == answeredattribution.Nothing && described == nil && state == "open" {
		_, _ = fmt.Fprintln(out, "OPEN")
		return 0
	}
	content := "(no answer content recorded; item is " + pyStr(item["state"]) + ")"
	if described != nil {
		content = *described
	}
	if classified == answeredattribution.Attributed {
		_, _ = fmt.Fprintf(out, "ANSWERED: %s\n", content)
	} else {
		// Not a failed poll — the poll succeeded and the item moved. It is a refusal to
		// treat that movement as the operator's answer, so the caller reads it as OPEN.
		_, _ = fmt.Fprintf(out, "NOT_OPERATOR_ANSWERED: %s\n", content)
	}
	return 0
}
