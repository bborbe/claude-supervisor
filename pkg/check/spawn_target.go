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
	"strings"
)

// spawnTargetHome/Anchor and the two binding markers.
const (
	spawnTargetHome         = "docs/fleet-surface.md"
	spawnTargetAnchor       = "Spawn a worker item 7"
	spawnTargetHomeHeading  = "## Spawn a worker"
	spawnTargetDisqualifier = "is not eligible for"
	spawnTargetAdvisory     = "Advisory, never a refusal"
)

// spawnTargetItem matches item 7 of the home section.
var spawnTargetItem = regexp.MustCompile(`(?m)^7\. \*\*Decide the TARGET`)

// spawnTargetCitingSites are the registered sites that read a task's `target:`.
var spawnTargetCitingSites = []string{
	"commands/steps/goal-spawn.md",
	"commands/open-a2a.md",
	"agents/goal-spawn-reader.md",
}

// runSpawnTarget ports check-spawn-target.py: every site that reads a task's `target:` must
// reference the rule's home and carry the disqualifier + advisory binding, and the home must
// still carry its item-7 section.
func runSpawnTarget(root string, _ []string, stdout, stderr io.Writer) int {
	discovered, err := spawnTargetDiscovered(root)
	if err != nil {
		fmt.Fprintf(stderr, "  spawn-target FAIL: %s\n", err)
		return 1
	}
	var failures []string

	for _, rel := range discovered {
		if !containsString(spawnTargetCitingSites, rel) {
			failures = append(failures, fmt.Sprintf(
				"%s: cites `%s` but is not a registered target-reading site — add it to "+
					"CITING_SITES and wire it, or drop the citation", rel, spawnTargetAnchor))
		}
	}

	for _, rel := range spawnTargetCitingSites {
		data, err := os.ReadFile(filepath.Join(root, rel))
		if err != nil {
			failures = append(failures, fmt.Sprintf("%s: listed as a target-reading site but does not exist", rel))
			continue
		}
		text := string(data)
		if !strings.Contains(text, spawnTargetAnchor) {
			failures = append(failures, fmt.Sprintf("%s: no reference to the rule's home (`%s`)", rel, spawnTargetAnchor))
		}
		if !strings.Contains(text, spawnTargetDisqualifier) {
			failures = append(failures, fmt.Sprintf(
				"%s: never names the disqualifier (`%s`) — a site that cannot say what disqualifies "+
					"a row cannot warn about one", rel, spawnTargetDisqualifier))
		}
		if !strings.Contains(text, spawnTargetAdvisory) {
			failures = append(failures, fmt.Sprintf(
				"%s: carries no advisory clause (`%s`) — without it the rule reads as a refusal, "+
					"and a misclassified row loses its route to a local spawn", rel, spawnTargetAdvisory))
		}
	}

	home, err := os.ReadFile(filepath.Join(root, spawnTargetHome))
	if err != nil {
		failures = append(failures, fmt.Sprintf("%s: the rule's home is missing", spawnTargetHome))
	} else if !strings.Contains(string(home), spawnTargetHomeHeading) {
		failures = append(failures, fmt.Sprintf(
			"%s: no %s section — the rule's home is gone, so every pointer to it now points at nothing",
			spawnTargetHome, ownParksRepr(spawnTargetHomeHeading)))
	} else if !spawnTargetItem.MatchString(string(home)) {
		failures = append(failures, fmt.Sprintf(
			"%s: %s exists but carries no item 7 for the target decision — the section was "+
				"renumbered or retitled, and every `%s` pointer into it now lands somewhere else",
			spawnTargetHome, ownParksRepr(spawnTargetHomeHeading), spawnTargetAnchor))
	}

	if len(failures) > 0 {
		for _, f := range failures {
			fmt.Fprintf(stderr, "  spawn-target FAIL: %s\n", f)
		}
		return 1
	}
	fmt.Fprintf(stdout,
		"  spawn-target ok: %d target-reading site(s) cite %s item 7 and carry the binding "+
			"(disqualifier warning + `%s`); %d citing site(s) accounted for\n",
		len(spawnTargetCitingSites), spawnTargetHome, spawnTargetAdvisory, len(discovered))
	return 0
}

// spawnTargetDiscovered returns the sorted rel paths under commands/ and agents/ whose text
// carries the citation anchor. A filesystem error is returned, never swallowed: the Python
// original read each file with `path.read_text()`, which raised on failure, so a silent skip
// here would turn a loud failure into a clean pass.
func spawnTargetDiscovered(root string) ([]string, error) {
	var out []string
	for _, sub := range []string{"commands", "agents"} {
		dir := filepath.Join(root, sub)
		info, statErr := os.Stat(dir)
		if statErr != nil {
			if os.IsNotExist(statErr) {
				continue
			}
			return nil, fmt.Errorf("scan %s: %w", sub, statErr)
		}
		if !info.IsDir() {
			continue
		}
		walkErr := filepath.Walk(dir, func(path string, fi os.FileInfo, err error) error {
			if err != nil {
				return fmt.Errorf("walk %s: %w", path, err)
			}
			if fi.IsDir() || !strings.HasSuffix(path, ".md") {
				return nil
			}
			data, readErr := os.ReadFile(path)
			if readErr != nil {
				return fmt.Errorf("read %s: %w", path, readErr)
			}
			if strings.Contains(string(data), spawnTargetAnchor) {
				rel, relErr := filepath.Rel(root, path)
				if relErr != nil {
					return fmt.Errorf("rel %s: %w", path, relErr)
				}
				out = append(out, rel)
			}
			return nil
		})
		if walkErr != nil {
			return nil, walkErr
		}
	}
	sort.Strings(out)
	return out, nil
}

// containsString reports whether list contains want.
func containsString(list []string, want string) bool {
	for _, v := range list {
		if v == want {
			return true
		}
	}
	return false
}
