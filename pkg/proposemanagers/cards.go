// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package proposemanagers

import (
	"fmt"
	"path/filepath"
	"strings"
)

// card is one attention card's fields.
type card struct {
	DedupKey  string   `json:"dedup_key"`
	Payload   string   `json:"payload"`
	Context   string   `json:"context"`
	Options   []string `json:"options"`
	Recommend string   `json:"recommend"`
}

// priorityText renders a priority pointer the way the Python's `x if x is not None
// else 'unset'` does.
func priorityText(priority *int) string {
	if priority == nil {
		return "unset"
	}
	return fmt.Sprintf("%d", *priority)
}

// limitText renders a slot count or "unlimited".
func limitText(value *int) string {
	if value == nil {
		return "unlimited"
	}
	return fmt.Sprintf("%d", *value)
}

// tasksSummary renders `"; ".join(tasks[:3])` plus the ellipsis when longer.
func tasksSummary(tasks []string) string {
	limit := len(tasks)
	if limit > 3 {
		limit = 3
	}
	rendered := strings.Join(tasks[:limit], "; ")
	if len(tasks) > 3 {
		rendered += "; …"
	}
	return rendered
}

// cardFor builds the card's fields, one shape for the printed line and the post.
func cardFor(item candidate, free *int, capLimit *int) card {
	if item.Phase != nil && *item.Phase == "todo" {
		return card{
			DedupKey: approveDedupKey(item.Goal),
			Payload: fmt.Sprintf(
				"Goal \"%s\" (%s) holds %d approved tasks in planning/execution, sits at "+
					"phase: todo, and has no live manager. Approve it for management?",
				item.Goal, item.Vault, item.Approved),
			Context: fmt.Sprintf(
				"approved: %d · phase: todo (approval inbox) · priority: %s · tasks: %s · "+
					"approving records approved_by/approved_at and flips it to planning: "+
					`vault-cli goal approve "%s"`,
				item.Approved, priorityText(item.Priority), tasksSummary(item.Tasks), item.Goal),
			Options:   []string{"approve", "not now"},
			Recommend: "approve",
		}
	}
	return card{
		DedupKey: dedupKey(item.Goal),
		Payload: fmt.Sprintf(
			"Goal \"%s\" (%s) holds %d approved tasks in planning/execution and has no live "+
				"manager. Start a manager for it?",
			item.Goal, item.Vault, item.Approved),
		Context: fmt.Sprintf(
			"approved: %d · priority: %s · manager slots free: %s of %s · tasks: %s",
			item.Approved, priorityText(item.Priority), limitText(free),
			limitText(capLimit), tasksSummary(item.Tasks)),
		Options:   []string{"start manager", "not now"},
		Recommend: "start manager",
	}
}

// postCard posts one card through `attention-ask.py`, returning its item id or "".
func (r *runner) postCard(item card) string {
	ask := filepath.Join(r.env.scriptsDir, "attention-ask.py")
	args := []string{
		ask, "post",
		"--producer-kind", "manager",
		"--dedup-key", item.DedupKey,
		"--payload", item.Payload,
		"--context", item.Context,
		"--recommend", item.Recommend,
	}
	for _, option := range item.Options {
		args = append(args, "--option", option)
	}
	result := runCommand(r.ctx, "python3", args, commandOptions{})
	if result.err != nil {
		fmt.Fprintf(r.errOut, "❌ post failed: %s\n", result.err.Error())
		return ""
	}
	if result.exit != 0 {
		detail := lastLine(result.stderr)
		fmt.Fprintf(r.errOut, "❌ post failed: %s\n", detail)
		return ""
	}
	for _, line := range splitLines(result.stdout) {
		if strings.HasPrefix(line, "ITEM_ID:") {
			return strings.TrimSpace(line[len("ITEM_ID:"):])
		}
	}
	fmt.Fprintf(r.errOut, "❌ post returned no ITEM_ID: %s\n", truncateRunes(strings.TrimSpace(result.stdout), 120))
	return ""
}

// truncateRunes truncates to at most limit runes.
func truncateRunes(text string, limit int) string {
	runes := []rune(text)
	if len(runes) <= limit {
		return text
	}
	return string(runes[:limit])
}

// runCompare is the standalone verdict: 0 suppress · 10 re-post · 3 no snapshot · 2 refused.
func (r *runner) runCompare(cards []candidate) int {
	if len(cards) == 0 {
		fmt.Fprintln(r.out, "compare: no qualifying goal — nothing to compare")
		return 3
	}
	repost := 0
	nostate := 0
	refused := 0
	for _, item := range cards {
		result := r.compare(item)
		switch result.token {
		case "refused":
			fmt.Fprintf(r.errOut, "compare: %s — REFUSED: %s\n", item.Goal, result.reason)
			refused++
		case "nostate":
			fmt.Fprintf(r.out, "compare: %s — NOSTATE: %s\n", item.Goal, result.reason)
			nostate++
		case "repost":
			fmt.Fprintf(r.out, "compare: %s — REPOST: %s\n", item.Goal, result.reason)
			repost++
		default:
			fmt.Fprintf(r.out, "compare: %s — SUPPRESS: %s\n", item.Goal, result.reason)
		}
	}
	if refused > 0 {
		return 2
	}
	if nostate > 0 {
		return 3
	}
	if repost > 0 {
		return 10
	}
	return 0
}

// runPost compares first, then posts what changed and records the ask that was posted.
func (r *runner) runPost(cards []candidate, free *int, capLimit *int, now string) int {
	posted := 0
	suppressed := 0
	failed := 0
	for _, item := range cards {
		result := r.compare(item)
		if result.token == "refused" {
			fmt.Fprintf(r.errOut, "  ❌ %s: %s\n", item.Goal, result.reason)
			failed++
			continue
		}
		if result.token == "suppress" {
			fmt.Fprintf(r.out, "  SUPPRESS: %s\n", result.reason)
			suppressed++
			continue
		}
		built := cardFor(item, free, capLimit)
		if result.token == "repost" {
			fmt.Fprintf(r.out, "  REPOST: %s\n", result.reason)
			built.Context = built.Context + " · reposted: " + result.reason
		}
		itemID := r.postCard(built)
		if itemID != "" {
			if _, err := r.writeState(item, itemID, now); err != nil {
				fmt.Fprintf(r.errOut, "  ❌ %s: %v\n", item.Goal, err)
				failed++
				continue
			}
			posted++
			fmt.Fprintf(r.out, "  posted: %s\n", itemID)
		} else {
			failed++
		}
	}
	if failed > 0 {
		return 2
	}
	if posted > 0 || suppressed > 0 {
		return 0
	}
	return 3
}
