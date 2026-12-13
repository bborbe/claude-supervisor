// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

// Package rebaseagent is the Go port of `scripts/rebase-agent.py`.
package rebaseagent

import (
	"regexp"
	"strings"
)

// ErrRefusal is a candidate that must not produce a push line.
type ErrRefusal string

// Error renders the refusal's own reason.
func (e ErrRefusal) Error() string { return string(e) }

// prodPinHints names a prod pin in a title or branch.
var prodPinHints = regexp.MustCompile(`(?i)prod[-_ ]?pin|pin[-_ ]?prod`)

// prodPinPatterns are the paths that ARE a prod pin.
var prodPinPatterns = []*regexp.Regexp{
	regexp.MustCompile(`(^|/)values-prod\.ya?ml$`),
	regexp.MustCompile(`(^|/)prod[-_/]`),
	regexp.MustCompile(`[-_]prod\.(ya?ml|json|env|tf|sh)$`),
	regexp.MustCompile(`(^|/)Makefile\.prod$`),
}

// PullRequest is the slice of a PR the rebase decision reads.
type PullRequest struct {
	Title            string
	HeadRefName      string
	MergeStateStatus string
	Mergeable        string
}

// NeedsRebase reports whether the PR is behind master or conflicting with it.
func NeedsRebase(pr PullRequest) bool {
	return pr.MergeStateStatus == "BEHIND" ||
		pr.MergeStateStatus == "DIRTY" ||
		pr.Mergeable == "CONFLICTING"
}

// ProdPinReason names why the PR must not be rebased automatically, or "" when it may be.
//
// The title and branch are checked before the diff, so a pin named in either is caught without
// reading a single changed path.
func ProdPinReason(pr PullRequest, changed []string) string {
	if prodPinHints.MatchString(pr.Title) {
		return "title names a prod pin: " + pr.Title
	}
	if prodPinHints.MatchString(pr.HeadRefName) {
		return "branch names a prod pin: " + pr.HeadRefName
	}
	for _, path := range changed {
		for _, pattern := range prodPinPatterns {
			if pattern.MatchString(path) {
				return "touches a prod pin: " + path
			}
		}
	}
	return ""
}

// UnreleasedHeadingIndex is the line index of a topmost `## Unreleased`, or -1.
//
// ⚠️ **Only the FIRST `## ` heading is considered.** A `## Unreleased` further down is not the
// section the release tooling reads, and treating it as one would append bullets where no
// release will ever pick them up.
func UnreleasedHeadingIndex(lines []string) int {
	for index, line := range lines {
		if !strings.HasPrefix(line, "## ") {
			continue
		}
		if strings.TrimSpace(line) == "## Unreleased" {
			return index
		}
		return -1
	}
	return -1
}

// InsertBullets ensures one `## Unreleased` section and puts every missing bullet inside it.
//
// ⚠️ **When master already carries `## Unreleased`, the bullets append INTO that section** —
// never under a second heading inserted above it. Two sections read as one to every
// heading-level probe, so the duplicate is invisible to most checks and needs its own guard.
//
// ⚠️ **When master carries only a release heading, a fresh `## Unreleased` is inserted ABOVE
// it**, with the release's own bullets preserved below. Those are the two paths, and which one
// applies is decided by master's state, never by preference.
func InsertBullets(text string, bullets []string) (string, error) {
	trailing := ""
	if strings.HasSuffix(text, "\n") {
		trailing = "\n"
	}
	lines := strings.Split(strings.TrimSuffix(text, "\n"), "\n")
	if text == "" {
		lines = []string{}
	}

	heading := UnreleasedHeadingIndex(lines)
	if heading < 0 {
		first := -1
		for index, line := range lines {
			if strings.HasPrefix(line, "## ") {
				first = index
				break
			}
		}
		if first < 0 {
			return "", ErrRefusal(
				"CHANGELOG.md carries no `## ` section heading to place bullets under")
		}
		lines = append(lines, "", "")
		copy(lines[first+2:], lines[first:])
		lines[first] = "## Unreleased"
		lines[first+1] = ""
		heading = first
	}

	end := len(lines)
	for index := heading + 1; index < len(lines); index++ {
		if strings.HasPrefix(lines[index], "## ") {
			end = index
			break
		}
	}
	existing := make(map[string]struct{}, end-heading)
	for _, line := range lines[heading+1 : end] {
		if strings.HasPrefix(line, "- ") {
			existing[strings.TrimRight(line, " \t")] = struct{}{}
		}
	}
	missing := make([]string, 0, len(bullets))
	for _, bullet := range bullets {
		if _, ok := existing[bullet]; !ok {
			missing = append(missing, bullet)
		}
	}
	if len(missing) == 0 {
		return strings.Join(lines, "\n") + trailing, nil
	}

	at := heading + 1
	for at < end && !strings.HasPrefix(lines[at], "- ") {
		at++
	}
	for at < end && strings.HasPrefix(lines[at], "- ") {
		at++
	}
	out := make([]string, 0, len(lines)+len(missing))
	out = append(out, lines[:at]...)
	out = append(out, missing...)
	out = append(out, lines[at:]...)
	return strings.Join(out, "\n") + trailing, nil
}
