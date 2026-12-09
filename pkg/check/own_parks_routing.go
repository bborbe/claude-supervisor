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

// ownParksRequire is one "this file must carry this needle" assertion.
type ownParksRequire struct {
	path   string
	needle string
	why    string
}

// ownParksRequires are the four prose pieces (across three files) plus the two router rows.
func ownParksRequires() []ownParksRequire {
	const (
		ownParks   = "commands/steps/own-parks.md"
		channels   = "commands/steps/worker-channels.md"
		wrangler   = "agents/goal-wrangler.md"
		goalDrive  = "commands/goal-drive.md"
		topicDrive = "commands/topic-drive.md"
		routedTok  = "routed <routed> (class C → step 7)"
		row        = "commands/steps/own-parks.md"
	)
	return []ownParksRequire{
		{ownParks, routedTok, "Without the routed token the class-C hand-off is invisible, and step 7 has no trigger."},
		{ownParks, "| AskUserQuestion | route | class C —", "The summary carries a count only; the request_ids and questions live on this line, and step 7 takes its ids from it."},
		{ownParks, "Read a skip as zero routed", "A skip line carries no `routed` field, so the skip case must say what it means rather than leave the reader to infer an unknown."},
		{channels, routedTok, "Step 7 must name the same token 5d prints — two spellings of one hand-off agree on nothing, and neither side fails loudly."},
		{channels, "per-park routed line", "Step 7 must take its ids from the per-park lines, never from the count."},
		{wrangler, "carries the question itself", "5d holds no `pending_permissions` tool, so an `AskUserQuestion` escalation that does not carry the question leaves the park unrouteable and the worker waiting for the timeout."},
		{ownParks, "### Is the class-C question the manager's?", "The operator/manager boundary is the safety half of this change — without it the rule reads as 'the manager answers whatever it likes'."},
		{ownParks, "it is the operator's", "The tie-break must default to the operator. A wrong manager answer is worse than a timeout, because the worker acts on it and the round reports it as answered."},
		{ownParks, "escalated, not routed again", "A routed park nobody answered must escalate on the second tick. Without it a broken answer path is indistinguishable from a slow worker."},
		{goalDrive, row, "Every manager tier answers its own workers' parks. Without the 5d row only the fleet round does, and a goal or topic manager's worker waits for the timeout."},
		{topicDrive, row, "Every manager tier answers its own workers' parks. Without the 5d row only the fleet round does, and a goal or topic manager's worker waits for the timeout."},
	}
}

// runOwnParksRouting ports check-own-parks-routing.py: the class-C AskUserQuestion park
// hand-off from 5d to step 7 must be present in all its carriers, and not reworded away.
func runOwnParksRouting(root string, _ []string, stdout, stderr io.Writer) int {
	var failures []string
	for _, req := range ownParksRequires() {
		data, err := os.ReadFile(filepath.Join(root, req.path))
		if err != nil {
			failures = append(failures, fmt.Sprintf("%s: missing — %s", req.path, req.why))
			continue
		}
		if !strings.Contains(string(data), req.needle) {
			failures = append(failures, fmt.Sprintf("%s: does not carry %s.\n      %s",
				req.path, ownParksRepr(req.needle), req.why))
		}
	}
	if len(failures) > 0 {
		fmt.Fprintf(stderr, "own-parks-routing FAILED: %d problem(s)\n", len(failures))
		for _, f := range failures {
			fmt.Fprintf(stderr, "  - %s\n", f)
		}
		return 1
	}
	fmt.Fprintln(stdout,
		"own-parks-routing ok: 5d prints the routed token and its per-park lines, step 7 parses "+
			"the same token and takes ids from those lines, the skip case is defined, and the "+
			"wrangler's AskUserQuestion escalation carries the question")
	return 0
}

// ownParksRepr renders s the way Python's repr does for a plain string, so the failure
// message matches the Python. Named uniquely to avoid clashing with batch 2's pyRepr.
func ownParksRepr(s string) string {
	if strings.Contains(s, "'") && !strings.Contains(s, "\"") {
		return "\"" + s + "\""
	}
	return "'" + s + "'"
}
