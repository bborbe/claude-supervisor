// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package check

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

// The goal-row legend classifies a goal row from `status`, and the liveness/phase keys must not
// come back. `agents/topic-sweep-reader.md` step 3 classifies a goal row into a Status cell and
// `docs/sweep-output.md` is the single source for the icons; they disagreed until 2026-11-30,
// when the agent keyed `⌛` on `phase: todo`, `🔄` on the topic manager being live and `🚀` on it
// NOT being live — so inside a topic round, where the manager is live every time it runs, `🚀`
// was unreachable and every non-terminal goal read `🔄`.
//
// The rule is a *reading* — which words a bullet is built around — so no check can prove the
// legend is right. What it can prove is that the keys that produced the defect are absent and
// that the buckets the doc requires are present. That is the whole claim.
//
// ⚠️ The scan is scoped to the bullet DEFINITIONS, never the block: the block's own rationale
// says "inside a topic round the topic manager is live every time it runs", and a whole-block
// grep for `is live` would fail on the explanation of the thing it guards. Only the text after
// each bullet's em dash is a definition.
//
// ⚠️ `phase: execution` inside `⚠️ problem` is legitimate and must survive the scan: that bullet
// is the goal-tier orphan shape, keyed on `status: in_progress` and narrowed by `phase:
// execution`. The forbidden key is `phase: todo`, which made a queued goal render `⌛`.
var (
	topicLegendStartRe = regexp.MustCompile(`(?m)^3\. \*\*Classify each goal row\.\*\*`)
	topicLegendEndRe   = regexp.MustCompile(`(?m)^4\. \*\*Count the goals\.\*\*`)
	// topicLegendBulletRe matches one bucket: three-space indent, `- **`<label>`** — ` then the
	// definition on the same line.
	topicLegendBulletRe = regexp.MustCompile(
		"(?m)^\\s{3}- \\*\\*`([^`]+)`\\*\\* — (.*)$")
)

// topicLegendDefaultRel is the agent file the legend lives in when no path argument is given.
const topicLegendDefaultRel = "agents/topic-sweep-reader.md"

// topicLegendRequired is every bucket the doc requires, in the doc's order, each with the
// `status` key its definition must name.
var topicLegendRequired = []struct {
	glyph string
	key   string
}{
	{"✅ done", "status: completed"},
	{"⏸️ blocked/hold", "status: hold"},
	{"🔄 progressing", "status: in_progress"},
	{"🚀 ready-to-start", "status: next"},
	{"⚠️ problem", "status: in_progress"},
}

// topicLegendForbidden are the four predicates that produced the 2026-11-30 defect.
// `phase: todo` is the old `⌛` key; the other three are the liveness keys. `phase: execution` is
// deliberately NOT here.
var topicLegendForbidden = []string{
	"phase: todo",
	"topic manager is live",
	"is not live",
	"LIVE",
}

// topicLegendBucket is one parsed bullet: its whole backticked label and its definition.
type topicLegendBucket struct {
	glyph string
	defn  string
}

// runTopicGoalRowLegend ports check-topic-goal-row-legend.py: the five required buckets are
// present and status-keyed, `⌛` is not a bucket, `backlog` renders no glyph, and no definition
// carries one of the four forbidden predicates.
func runTopicGoalRowLegend(root string, args []string, stdout, stderr io.Writer) int {
	path := filepath.Join(root, topicLegendDefaultRel)
	if len(args) > 0 {
		path = args[0]
	}
	text, err := os.ReadFile(path)
	if err != nil {
		fmt.Fprintf(stderr, "FAIL: cannot read %s: %v\n", path, err)
		return 1
	}
	block, fail := topicLegendBlock(string(text))
	if fail != "" {
		fmt.Fprintln(stderr, fail)
		return 1
	}
	buckets := topicLegendBuckets(block)

	failures := topicLegendFailures(block, buckets)
	if len(failures) > 0 {
		fmt.Fprintln(stderr, "FAIL: goal-row legend contradicts docs/sweep-output.md")
		for _, f := range failures {
			fmt.Fprintf(stderr, "  - %s\n", f)
		}
		return 1
	}
	fmt.Fprintf(stdout,
		"  goal-row legend status-keyed (%d buckets, no liveness/phase key)\n", len(buckets))
	return 0
}

// topicLegendBlock returns the text between step 3's heading and step 4's, or the failure
// message the Python script exits with when either bound is missing.
func topicLegendBlock(text string) (string, string) {
	start := topicLegendStartRe.FindStringIndex(text)
	if start == nil {
		return "", "FAIL: step 3 ('Classify each goal row') not found in the agent file."
	}
	rest := text[start[1]:]
	end := topicLegendEndRe.FindStringIndex(rest)
	if end == nil {
		return "", "FAIL: step 4 ('Count the goals') not found — cannot bound the legend block."
	}
	return rest[:end[0]], ""
}

// topicLegendBuckets parses the block's bullets in document order.
func topicLegendBuckets(block string) []topicLegendBucket {
	matches := topicLegendBulletRe.FindAllStringSubmatch(block, -1)
	buckets := make([]topicLegendBucket, 0, len(matches))
	for _, m := range matches {
		buckets = append(buckets, topicLegendBucket{glyph: m[1], defn: strings.TrimSpace(m[2])})
	}
	return buckets
}

// topicLegendFailures runs every claim the script makes, in the script's own order.
func topicLegendFailures(block string, buckets []topicLegendBucket) []string {
	failures := topicLegendKeyFailures(buckets)
	if topicLegendHasWaitingBucket(buckets) {
		failures = append(failures,
			"`⌛` is a bucket again — the doc's `⌛` is waiting-on-human and has no goal-level "+
				"producer; `status: next` renders `🚀`")
	}
	for _, bucket := range buckets {
		for _, bad := range topicLegendForbidden {
			if strings.Contains(bucket.defn, bad) {
				failures = append(failures, fmt.Sprintf(
					"%s carries the retracted key %s", pyRepr(bucket.glyph), pyRepr(bad)))
			}
		}
	}
	return append(failures, topicLegendBlockFailures(block)...)
}

// topicLegendKeyFailures checks that every required bucket is present and names its status key.
func topicLegendKeyFailures(buckets []topicLegendBucket) []string {
	byGlyph := make(map[string]string, len(buckets))
	for _, bucket := range buckets {
		byGlyph[bucket.glyph] = bucket.defn
	}
	var failures []string
	for _, req := range topicLegendRequired {
		defn, ok := byGlyph[req.glyph]
		if !ok {
			failures = append(failures, fmt.Sprintf("missing bucket %s", pyRepr(req.glyph)))
			continue
		}
		if !strings.Contains(defn, req.key) {
			failures = append(failures, fmt.Sprintf(
				"%s does not name its key %s — it is not status-keyed",
				pyRepr(req.glyph), pyRepr(req.key)))
		}
	}
	return failures
}

// topicLegendHasWaitingBucket reports whether `⌛` came back as a bucket. The key is the whole
// backticked label (`⌛ waiting-approval`), never the glyph alone, so the match is on the label's
// first token with its variation selector stripped.
func topicLegendHasWaitingBucket(buckets []topicLegendBucket) bool {
	for _, bucket := range buckets {
		fields := strings.Fields(bucket.glyph)
		if len(fields) == 0 {
			continue
		}
		if strings.TrimRight(fields[0], "️") == "⌛" {
			return true
		}
	}
	return false
}

// topicLegendBlockFailures checks the claims made about the block as a whole.
func topicLegendBlockFailures(block string) []string {
	var failures []string
	if !strings.Contains(block, "backlog") || !strings.Contains(block, "NO glyph") {
		failures = append(failures,
			"the block no longer states that `status: backlog` renders NO glyph")
	}
	if !strings.Contains(block, "status: next") {
		failures = append(failures, "the block no longer states `status: next` -> `🚀`")
	}
	// `status: todo` is a documented legacy alias for `next` (vault-cli reads it as one) and
	// goal pages in the operator's vault still carry it. A legend keyed only on `next` renders
	// those blank — the regression the bot review caught on 2026-11-30.
	if !strings.Contains(block, "status: todo") {
		failures = append(failures,
			"the block no longer names `status: todo` as the legacy alias of `next` — "+
				"every goal page carrying it would render a blank Status cell")
	}
	return failures
}
