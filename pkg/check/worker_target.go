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
	"sort"
	"strconv"
	"strings"
)

// workerTargetHome/Anchor/Heading and the code constant names.
const (
	workerTargetHome        = "docs/fleet-surface.md"
	workerTargetAnchor      = "Spawn a worker item 5"
	workerTargetHomeHeading = "## Spawn a worker"
	workerTargetCode        = "server/spawn-mode.mjs"
	workerTargetSoft        = "DEFAULT_MAX_CONCURRENT"
	workerTargetHard        = "DEFAULT_MAX_CONCURRENT_HARD"
	workerTargetSoftMarker  = "The default is %d"
	workerTargetHardMarker  = "The hard default is %d"
	workerTargetConstName   = "maxWorkerSoft"
	workerTargetCountInstr  = "worker-sessions.py --count"
	workerTargetTargetInstr = "worker-target.py"
)

// workerTargetItem matches item 5 of the home section.
var workerTargetItem = regexp.MustCompile(`(?m)^5\. \*\*Respect the fleet-wide worker target`)

// workerTargetCodeDefault returns constant's int value in CODE, or -1 when unreadable.
func workerTargetCodeDefault(root, constant string) (int, bool) {
	data, err := os.ReadFile(filepath.Join(root, workerTargetCode))
	if err != nil {
		return 0, false
	}
	re := regexp.MustCompile(`(?m)^export const ` + constant + `\s*=\s*(\d+)\s*$`)
	m := re.FindStringSubmatch(string(data))
	if m == nil {
		return 0, false
	}
	n, convErr := strconv.Atoi(m[1])
	if convErr != nil {
		return 0, false
	}
	return n, true
}

// runWorkerTarget ports check-worker-target.py: the fleet-wide worker target has one home in
// prose + one constant in code that agree, and referencing files point at the home.
func runWorkerTarget(root string, _ []string, stdout, stderr io.Writer) int {
	failures := workerTargetCheck(root)
	if len(failures) > 0 {
		for _, f := range failures {
			fmt.Fprintf(stderr, "  worker-target FAIL: %s\n", f)
		}
		return 1
	}
	soft, _ := workerTargetCodeDefault(root, workerTargetSoft)
	hard, _ := workerTargetCodeDefault(root, workerTargetHard)
	referencing := workerTargetReferencingCount(root)
	fmt.Fprintf(stdout,
		"  worker-target ok: one home (%s %s) states the soft default (%d) and the hard "+
			"default (%d), agrees with %s and %s, and %d referencing file(s) point at it rather "+
			"than restating it\n",
		workerTargetHome, workerTargetAnchor, soft, hard, workerTargetSoft, workerTargetHard, referencing)
	return 0
}

// workerTargetCheck returns the failure list for the tree at root.
func workerTargetCheck(root string) []string {
	home, err := os.ReadFile(filepath.Join(root, workerTargetHome))
	if err != nil {
		return []string{fmt.Sprintf("%s: the constant's home is missing", workerTargetHome)}
	}
	homeText := string(home)
	var failures []string

	if !strings.Contains(homeText, workerTargetHomeHeading) {
		failures = append(failures, fmt.Sprintf(
			"%s: no %s section — the constant's home is gone, so every pointer to it now points at nothing",
			workerTargetHome, workerTargetRepr(workerTargetHomeHeading)))
	} else if !workerTargetItem.MatchString(homeText) {
		failures = append(failures, fmt.Sprintf(
			"%s: %s exists but carries no item 5 for the fleet-wide worker target — the "+
				"section was renumbered or retitled, and every `%s` pointer into it now lands "+
				"somewhere else", workerTargetHome, workerTargetRepr(workerTargetHomeHeading), workerTargetAnchor))
	}

	for _, pair := range []struct {
		constant string
		marker   string
	}{
		{workerTargetSoft, workerTargetSoftMarker},
		{workerTargetHard, workerTargetHardMarker},
	} {
		value, ok := workerTargetCodeDefault(root, pair.constant)
		if !ok {
			failures = append(failures, fmt.Sprintf(
				"%s: could not read `%s` — the doc/code cross-check could not run, which is not "+
					"the same as passing", workerTargetCode, pair.constant))
			continue
		}
		want := fmt.Sprintf(pair.marker, value)
		if !strings.Contains(homeText, want) {
			failures = append(failures, fmt.Sprintf(
				"%s: does not state `%s` — the home's prose and `%s` in %s have drifted apart, "+
					"and both read as self-consistent while they disagree",
				workerTargetHome, want, pair.constant, workerTargetCode))
		}
	}

	failures = append(failures, workerTargetReferencingFailures(root)...)
	return failures
}

// workerTargetReferencingFailures checks the referencing-site half (b + d).
func workerTargetReferencingFailures(root string) []string {
	var failures []string
	for _, sub := range []string{"commands", "agents"} {
		dir := filepath.Join(root, sub)
		info, err := os.Stat(dir)
		if err != nil || !info.IsDir() {
			continue
		}
		_ = filepath.Walk(dir, func(path string, fi os.FileInfo, walkErr error) error {
			if walkErr != nil || fi.IsDir() || !strings.HasSuffix(path, ".md") {
				return nil
			}
			data, readErr := os.ReadFile(path)
			if readErr != nil {
				return nil
			}
			text := string(data)
			if !strings.Contains(text, workerTargetConstName) {
				return nil
			}
			rel, _ := filepath.Rel(root, path)
			if !strings.Contains(text, workerTargetAnchor) {
				failures = append(failures, fmt.Sprintf(
					"%s: names `%s` but carries no pointer to the constant's home (%s) — read "+
						"it there, never restate it", rel, workerTargetConstName, workerTargetRepr(workerTargetAnchor)))
			}
			if strings.Contains(text, workerTargetCountInstr) && !strings.Contains(text, workerTargetTargetInstr) {
				failures = append(failures, fmt.Sprintf(
					"%s: reads the live count (`%s`) but never the target (`%s`) — a tick that "+
						"measures one side of the comparison and remembers the other is not "+
						"comparing against the configured target",
					rel, workerTargetCountInstr, workerTargetTargetInstr))
			}
			return nil
		})
	}
	return failures
}

// workerTargetReferencingCount counts the files under commands/ and agents/ naming the constant.
func workerTargetReferencingCount(root string) int {
	count := 0
	for _, sub := range []string{"commands", "agents"} {
		dir := filepath.Join(root, sub)
		if info, err := os.Stat(dir); err != nil || !info.IsDir() {
			continue
		}
		var files []string
		_ = filepath.Walk(dir, func(path string, fi os.FileInfo, walkErr error) error {
			if walkErr == nil && !fi.IsDir() && strings.HasSuffix(path, ".md") {
				files = append(files, path)
			}
			return nil
		})
		sort.Strings(files)
		for _, path := range files {
			data, readErr := os.ReadFile(path)
			if readErr == nil && strings.Contains(string(data), workerTargetConstName) {
				count++
			}
		}
	}
	return count
}

// workerTargetRepr renders s the way Python's repr does for a plain string, so the failure
// messages match the Python.
func workerTargetRepr(s string) string {
	if strings.Contains(s, "'") && !strings.Contains(s, "\"") {
		return "\"" + s + "\""
	}
	return "'" + s + "'"
}
