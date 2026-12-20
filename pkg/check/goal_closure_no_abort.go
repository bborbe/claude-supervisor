// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package check

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// goalClosureStepFile is the closure step whose new rule the guard requires.
const goalClosureStepFile = "commands/steps/goal-closure.md"

// goalClosureNoAbortFiles are the closure-surface files the guard scans, relative to root.
var goalClosureNoAbortFiles = []string{
	goalClosureStepFile,
	"commands/goal-drive.md",
	"commands/topic-drive.md",
	"commands/topic-loop.md",
	"agents/goal-drive.md",
}

// goalClosureNoAbortTokens are the abort-at-close phrases that must not return to the closure
// surface — a goal closes on its own SC + DoD alone and leaves its linked tasks untouched.
var goalClosureNoAbortTokens = []string{
	"aborted at close",
	"Step 0b",
	"linked-tasks-only",
	"status aborted",
	"task remove",
	"unlink",
}

// goalClosureOldRuleTokens are the three old-rule tokens that must not appear under scripts/
// either — its Python legitimately calls os.unlink and writes `status aborted`, so those two
// are only forbidden on the closure surface.
var goalClosureOldRuleTokens = []string{
	"aborted at close",
	"Step 0b",
	"linked-tasks-only",
}

// goalClosureNewRuleTokens are the phrases that carry the new rule in the closure step; at
// least one must be present, so deleting the rule cannot satisfy the guard.
var goalClosureNewRuleTokens = []string{
	"children keep running",
	"leaves linked tasks untouched",
}

// runGoalClosureNoAbort guards the goal closure step: a goal closes on its own SC + DoD alone
// and leaves its linked tasks untouched. The closure surface must carry none of the
// abort-at-close tokens, and the closure step must state the new rule.
func runGoalClosureNoAbort(root string, _ []string, stdout, stderr io.Writer) int {
	var failures []string
	scanned := 0

	stepText := ""
	for _, rel := range goalClosureNoAbortFiles {
		data, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(rel)))
		if err != nil {
			failures = append(failures, fmt.Sprintf("%s: does not exist — the closure surface must stay readable", rel))
			continue
		}
		scanned++
		if rel == goalClosureStepFile {
			stepText = string(data)
		}
		failures = append(failures, goalClosureTokenFailures(rel, string(data), goalClosureNoAbortTokens)...)
	}

	docsScanned, docsFailures := goalClosureWalkFailures(root, "docs", ".md", goalClosureNoAbortTokens)
	scanned += docsScanned
	failures = append(failures, docsFailures...)

	scriptsScanned, scriptsFailures := goalClosureWalkFailures(root, "scripts", "", goalClosureOldRuleTokens)
	scanned += scriptsScanned
	failures = append(failures, scriptsFailures...)

	if stepText != "" && !goalClosureStatesNewRule(stepText) {
		failures = append(failures, fmt.Sprintf(
			"%s: states none of %s — the close runs on SC + DoD alone and children keep running",
			goalClosureStepFile, strings.Join(goalClosureNewRuleTokens, " / ")))
	}

	if len(failures) > 0 {
		fmt.Fprintf(stderr, "goal-closure-no-abort FAILED: %d problem(s)\n", len(failures))
		for _, f := range failures {
			fmt.Fprintf(stderr, "  - %s\n", f)
		}
		return 1
	}
	fmt.Fprintf(stdout,
		"goal-closure-no-abort ok: %d file(s) carry none of the abort-at-close tokens, and %s states the new rule\n",
		scanned, goalClosureStepFile)
	return 0
}

// goalClosureStatesNewRule reports whether the closure step carries one of the new-rule phrases.
func goalClosureStatesNewRule(text string) bool {
	for _, token := range goalClosureNewRuleTokens {
		if strings.Contains(text, token) {
			return true
		}
	}
	return false
}

// goalClosureTokenFailures returns one failure per occurrence of a forbidden token in text,
// naming the relative path, the line and the token.
func goalClosureTokenFailures(rel, text string, tokens []string) []string {
	var failures []string
	for _, token := range tokens {
		offset := 0
		for {
			idx := strings.Index(text[offset:], token)
			if idx < 0 {
				break
			}
			at := offset + idx
			line := strings.Count(text[:at], "\n") + 1
			failures = append(failures, fmt.Sprintf(
				"%s:%d carries %s — a goal closes on its own SC + DoD and leaves its linked tasks untouched",
				rel, line, pyRepr(token)))
			offset = at + len(token)
		}
	}
	return failures
}

// goalClosureWalkFailures scans every file under root/dir (optionally restricted to one suffix)
// for the given tokens, returning the file count scanned and one failure per offender.
func goalClosureWalkFailures(root, dir, suffix string, tokens []string) (int, []string) {
	rootDir := filepath.Join(root, dir)
	info, err := os.Stat(rootDir)
	if err != nil || !info.IsDir() {
		return 0, nil
	}
	var paths []string
	_ = filepath.Walk(rootDir, func(path string, walkInfo os.FileInfo, walkErr error) error {
		if walkErr != nil || walkInfo.IsDir() {
			return nil
		}
		if suffix != "" && !strings.HasSuffix(path, suffix) {
			return nil
		}
		paths = append(paths, path)
		return nil
	})
	sort.Strings(paths)
	var failures []string
	for _, path := range paths {
		body, readErr := os.ReadFile(path)
		if readErr != nil {
			continue
		}
		rel, _ := filepath.Rel(root, path)
		failures = append(failures, goalClosureTokenFailures(filepath.ToSlash(rel), string(body), tokens)...)
	}
	return len(paths), failures
}
