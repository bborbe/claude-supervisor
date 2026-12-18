// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package check

import (
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

const (
	changelogFile           = "CHANGELOG.md"
	changelogMaintainerFile = ".maintainer.yaml"
)

// changelogPrefixes are the conventional prefixes an Unreleased entry must carry.
var changelogPrefixes = []string{"feat:", "fix:", "refactor:", "test:", "docs:", "chore:", "perf:"}

var (
	// changelogFromCommits is the same scalar line the coding plugin greps to skip its
	// `## Unreleased` append.
	changelogFromCommits = regexp.MustCompile(`(?m)^[ \t]*changelog:[ \t]*from-commits`)
	changelogReleased    = regexp.MustCompile(`(?m)^## v\d+\.\d+\.\d+$`)
	changelogHeading     = regexp.MustCompile(`(?m)^## Unreleased$`)
)

// changelogIsFromCommits reports whether `.maintainer.yaml` opts the repo into
// `changelog: from-commits`. Absent or unreadable is the default mode, never an opt-in.
func changelogIsFromCommits(root string) bool {
	data, err := os.ReadFile(filepath.Join(root, changelogMaintainerFile))
	if err != nil {
		return false
	}
	return changelogFromCommits.Match(data)
}

// changelogUnreleasedFiles returns the files other than CHANGELOG.md that differ from the
// newest tag, or nil when git cannot answer -- no git, no repo, or no tags. An unanswerable
// check is reported as such, never passed silently.
func changelogUnreleasedFiles(root string) []string {
	tag, err := changelogGit(root, "describe", "--tags", "--abbrev=0")
	if err != nil {
		return nil
	}
	changed, err := changelogGit(root, "diff", "--name-only", tag, "HEAD")
	if err != nil {
		return nil
	}
	out := []string{}
	for _, line := range strings.Split(changed, "\n") {
		f := strings.TrimSpace(line)
		if f != "" && f != "CHANGELOG.md" {
			out = append(out, f)
		}
	}
	return out
}

// changelogGit runs one git command in root and returns its trimmed stdout. A non-zero
// exit is an error here, because the caller treats an unanswerable probe as unknown.
func changelogGit(root string, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "git", append([]string{"-C", root}, args...)...)
	out, err := cmd.Output()
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(string(out)), nil
}

// runChangelog ports scripts/check-changelog.py: CHANGELOG shape -- frozen preamble, then
// either an `## Unreleased` section with conventional-prefix entries or at least one
// `## vX.Y.Z` section with nothing unreleased behind it.
func runChangelog(root string, args []string, stdout, stderr io.Writer) int {
	textBytes, err := os.ReadFile(filepath.Join(root, changelogFile))
	if err != nil {
		fmt.Fprintf(stderr, "CHANGELOG.md cannot be read: %v\n", err)
		return 1
	}
	text := string(textBytes)

	// Python's read_text() decodes with universal newlines, so CRLF input arrives as LF.
	text = strings.ReplaceAll(text, "\r\n", "\n")
	text = strings.ReplaceAll(text, "\r", "\n")

	if !strings.HasPrefix(text, "# Changelog\n") {
		fmt.Fprintln(stderr, "CHANGELOG.md must start with the '# Changelog' preamble")
		return 1
	}

	released := changelogReleased.FindAllString(text, -1)
	heading := changelogHeading.FindStringIndex(text)
	if heading == nil {
		if len(released) == 0 {
			fmt.Fprintln(stderr, "CHANGELOG.md has neither '## Unreleased' nor any '## vX.Y.Z'")
			return 1
		}
		if changelogIsFromCommits(root) {
			fmt.Fprintf(stdout,
				"  changelog ok: from-commits repo, %d released section(s), no Unreleased\n", len(released))
			return 0
		}
		others := changelogUnreleasedFiles(root)
		if len(others) > 0 {
			shown := strings.Join(others[:min(3, len(others))], ", ")
			if len(others) > 3 {
				shown += " …"
			}
			fmt.Fprintf(stderr,
				"CHANGELOG.md has no '## Unreleased' section, but %d file(s) differ from the newest "+
					"tag: %s. A merge landing after the release cut folds its entry under the released heading "+
					"and the release watcher then has nothing to cut, so the change can never ship. Restore a "+
					"'## Unreleased' section above the top released heading and move the folded entry into it.\n",
				len(others), shown)
			return 1
		}
		unchecked := ""
		if others == nil {
			unchecked = " (git could not answer — unreleased files NOT checked)"
		}
		fmt.Fprintf(stdout,
			"  changelog ok: released tree, %d released section(s), no Unreleased, nothing unreleased%s\n",
			len(released), unchecked)
		return 0
	}

	body := text[heading[1]:]
	if idx := strings.Index(body, "\n## "); idx >= 0 {
		body = body[:idx]
	}
	entries := []string{}
	for _, line := range strings.Split(body, "\n") {
		if strings.HasPrefix(line, "- ") {
			entries = append(entries, line)
		}
	}
	if len(entries) == 0 {
		fmt.Fprintln(stderr, "'## Unreleased' has no entries")
		return 1
	}
	bad := []string{}
	for _, e := range entries {
		if !changelogHasPrefix(e[2:]) {
			bad = append(bad, e)
		}
	}
	if len(bad) > 0 {
		fmt.Fprintln(stderr, "entries without a conventional prefix: "+strings.Join(bad, "; "))
		return 1
	}
	fmt.Fprintf(stdout, "  changelog ok: %d unreleased entries, all prefixed\n", len(entries))
	return 0
}

// changelogHasPrefix reports whether an entry body starts with a conventional prefix.
func changelogHasPrefix(body string) bool {
	for _, p := range changelogPrefixes {
		if strings.HasPrefix(body, p) {
			return true
		}
	}
	return false
}
