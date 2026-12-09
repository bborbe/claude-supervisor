// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package check

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
)

// gateClassOrder constants.
const (
	gateClassOrderTarget    = "commands/steps/goal-gates.md"
	gateClassOrderClassTest = "classify the gate before you act on it"
	gateClassOrderPostCall  = "attention-ask.py post"
)

// runGateClassOrder ports check-gate-class-order.py: the gate class test must precede the
// post instruction in goal-gates.md. Anchored on the two phrases, never a line number.
func runGateClassOrder(root string, _ []string, stdout, stderr io.Writer) int {
	data, err := os.ReadFile(filepath.Join(root, gateClassOrderTarget))
	if err != nil {
		fmt.Fprintf(stderr, "gate-class-order FAILED: %s does not exist\n", gateClassOrderTarget)
		return 1
	}
	text := string(data)
	classAt := strings.Index(text, gateClassOrderClassTest)
	postAt := strings.Index(text, gateClassOrderPostCall)

	if classAt < 0 {
		fmt.Fprintf(stderr,
			"gate-class-order FAILED: %s does not carry the class test (%s). Without it the "+
				"post instruction below has no preceding classification and a top-down reader "+
				"cards an un-cardable gate.\n",
			gateClassOrderTarget, workerTargetRepr(gateClassOrderClassTest))
		return 1
	}
	if postAt < 0 {
		fmt.Fprintf(stdout,
			"gate-class-order ok: class test at char %d; no post call in %s to order against\n",
			classAt, gateClassOrderTarget)
		return 0
	}
	if classAt > postAt {
		fmt.Fprintf(stderr,
			"gate-class-order FAILED: in %s the post call sits at char %d and the class test "+
				"at char %d — the class test must come FIRST. With the post first, a manager "+
				"reading top-down cards a gate that cannot be carded; that defect was measured "+
				"2026-10-11 and cost the operator a double ask.\n",
			gateClassOrderTarget, postAt, classAt)
		return 1
	}
	fmt.Fprintf(stdout,
		"gate-class-order ok: class test at char %d precedes the post call at char %d\n",
		classAt, postAt)
	return 0
}
