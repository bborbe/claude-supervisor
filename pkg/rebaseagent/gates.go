// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package rebaseagent

import (
	"regexp"
	"strconv"
	"strings"
)

// headingDiffPattern matches a heading line added or removed by the diff.
var headingDiffPattern = regexp.MustCompile(`^[-+]## `)

// droppedBulletPattern matches a REMOVED bullet: a removed line renders as `-- <bullet>`.
//
// ⚠️ **The pattern is `^--[^-]`, never `^-[^-]`.** A removed bullet is `-- ` in the diff, and a
// pattern one hyphen short matches every removed line including the ones that are not bullets.
var droppedBulletPattern = regexp.MustCompile(`^--[^-]`)

// fromCommitsPattern matches the scalar line the coding plugin greps to skip its
// `## Unreleased` append.
var fromCommitsPattern = regexp.MustCompile(`(?m)^[ \t]*changelog:[ \t]*from-commits`)

// GateLinear is probe 1: the branch carries no merge commits.
func GateLinear(logOutput string) string {
	out := strings.TrimSpace(logOutput)
	if out == "" {
		return ""
	}
	lines := strings.Split(out, "\n")
	if len(lines) > 5 {
		lines = lines[:5]
	}
	return "merge commits present: " + strings.Join(lines, "; ")
}

// GateHeadingGuard is probe 2: the diff touches no heading but `+## Unreleased`.
//
// ⚠️ **Empty is NOT a pass** — it defers to the placement assertion, because an auto-merged fold
// changes no heading and therefore prints nothing here.
func GateHeadingGuard(diff string) string {
	var unexpected []string
	for _, line := range strings.Split(diff, "\n") {
		if !headingDiffPattern.MatchString(line) {
			continue
		}
		if strings.TrimSpace(line) == "+## Unreleased" {
			continue
		}
		unexpected = append(unexpected, line)
	}
	if len(unexpected) == 0 {
		return ""
	}
	if len(unexpected) > 5 {
		unexpected = unexpected[:5]
	}
	return "heading guard: " + strings.Join(unexpected, " | ")
}

// GateDroppedBullet is probe 3: the resolution removed nobody else's bullet.
func GateDroppedBullet(diff string) string {
	var dropped []string
	for _, line := range strings.Split(diff, "\n") {
		if droppedBulletPattern.MatchString(line) {
			dropped = append(dropped, line)
		}
	}
	if len(dropped) == 0 {
		return ""
	}
	shown := dropped
	if len(shown) > 3 {
		shown = shown[:3]
	}
	return "dropped " + strconv.Itoa(len(dropped)) + " bullet(s): " + strings.Join(shown, " | ")
}

// GatePlacement is probe 4 — the authority: every bullet the branch adds sits under Unreleased.
//
// ⚠️ **This is the check that catches an auto-merged fold**, because a fold changes no heading
// and probe 2 therefore prints nothing. A bullet found under any other section is a failure, and
// a bullet found nowhere is `MISSING` — a different failure that must not read the same.
func GatePlacement(changelog string, bullets []string) string {
	if len(bullets) == 0 {
		return ""
	}
	section := ""
	under := make(map[string][]string, len(bullets))
	for _, line := range strings.Split(changelog, "\n") {
		if strings.HasPrefix(line, "## ") {
			section = line
			continue
		}
		for _, bullet := range bullets {
			if line == bullet {
				under[bullet] = append(under[bullet], section)
			}
		}
	}
	var bad []string
	for _, bullet := range bullets {
		sections, found := under[bullet]
		if !found {
			bad = append(bad, "MISSING: "+bullet)
			continue
		}
		for _, section := range sections {
			if "sits under: "+section != "sits under: ## Unreleased" {
				bad = append(bad, "sits under: "+section)
			}
		}
	}
	if len(bad) == 0 {
		return ""
	}
	if len(bad) > 5 {
		bad = bad[:5]
	}
	return "placement: " + strings.Join(bad, " | ")
}

// FromCommits reports whether .maintainer.yaml opts the repo into `changelog: from-commits`.
//
// Such a repo builds its release section from commit subjects and carries no `## Unreleased`
// heading, so GateSingleUnreleased must be skipped for it — counting headings would read 0 and
// refuse every PR.
func FromCommits(maintainerYAML string) bool {
	return fromCommitsPattern.MatchString(maintainerYAML)
}

// GateSingleUnreleased is the duplicate-heading guard.
//
// ⚠️ **A duplicate is invisible to probes 2 and 4**, so it needs its own check: two sections read
// as one to every heading-level probe.
func GateSingleUnreleased(changelog string) string {
	count := 0
	for _, line := range strings.Split(changelog, "\n") {
		if line == "## Unreleased" {
			count++
		}
	}
	if count == 1 {
		return ""
	}
	return strconv.Itoa(count) +
		" `## Unreleased` headings — a duplicate is invisible to probes 2 and 4"
}

// GateSize refuses a PR over the park limit, by additions or by changed files.
func GateSize(additions, changedFiles, maxAdditions, maxFiles int) string {
	if maxAdditions > 0 && additions > maxAdditions {
		return "size: " + strconv.Itoa(additions) + " additions over the " +
			strconv.Itoa(maxAdditions) + " park limit"
	}
	if maxFiles > 0 && changedFiles > maxFiles {
		return "size: " + strconv.Itoa(changedFiles) + " files over the " +
			strconv.Itoa(maxFiles) + " park limit"
	}
	return ""
}

// GateNoop refuses a rebase that produced no commits ahead of master.
func GateNoop(revListCount string) string {
	if strings.TrimSpace(revListCount) == "0" {
		return "rebase produced no commits ahead of master"
	}
	return ""
}
