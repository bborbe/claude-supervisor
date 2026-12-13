// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package rebaseagent

import (
	"path/filepath"
	"strings"
)

// ParseChangelogDelta is the branch's added bullets and whether it touched anything else.
//
// ⚠️ **A branch that edits a released section or a non-bullet line is refused, not
// reconstructed.** Silently taking master's side would drop that edit, so `other` is the signal
// that the reconstruction cannot reproduce what the author wrote.
//
// ⚠️ **A heading is exempt.** A branch cut before a release carries `+## Unreleased` while master
// now holds `## vX.Y.Z` — that is exactly the shape this agent exists to repair, so a heading is
// the release cut's own business rather than content to reconstruct. A blank added line is
// exempt for the same reason.
func ParseChangelogDelta(diff string) (added []string, other bool) {
	for _, line := range strings.Split(diff, "\n") {
		switch {
		case strings.HasPrefix(line, "+++"), strings.HasPrefix(line, "---"):
			continue
		case strings.HasPrefix(line, "+- "):
			added = append(added, strings.TrimRight(line[1:], " \t\r"))
		case strings.HasPrefix(line, "+"):
			rest := line[1:]
			if strings.TrimSpace(rest) == "" || strings.HasPrefix(strings.TrimLeft(rest, " \t"), "## ") {
				continue
			}
			other = true
		case strings.HasPrefix(line, "-"):
			other = true
		}
	}
	return added, other
}

// ResolveChangelog takes master's side of a CHANGELOG conflict, then re-applies the branch's
// bullets.
//
// ⚠️ **`:2:CHANGELOG.md` is the upstream side of the conflict**, and an absent upstream side is a
// refusal rather than a fallback: resolving onto nothing would drop every bullet the branch
// carried, and the placement gate would then pass vacuously because it has no bullet to look
// for.
func ResolveChangelog(
	run Runner,
	scratch string,
	bullets []string,
	write func(path, content string) error,
) error {
	upstream, err := Git(run, scratch, false, "show", ":2:CHANGELOG.md")
	if err != nil {
		return err
	}
	if upstream.ExitCode != 0 {
		return ErrRefusal("CHANGELOG.md conflict has no upstream side to resolve onto")
	}
	resolved, err := InsertBullets(upstream.Stdout, bullets)
	if err != nil {
		return err
	}
	if err := write(filepath.Join(scratch, "CHANGELOG.md"), resolved); err != nil {
		return err
	}
	_, err = Git(run, scratch, true, "add", "CHANGELOG.md")
	return err
}
