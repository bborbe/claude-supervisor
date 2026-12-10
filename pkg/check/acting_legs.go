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

// actingLegs markers and the acting-leg map.
const (
	actingLegsCarveout     = "5d is an acting leg"
	actingLegsCarveoutHome = "commands/fleet-drive.md"
	actingLegsStepMarker   = "a read-only execution is not a run of it"
	actingLegsPointer      = "commands/fleet-drive.md"
)

// actingLegsNeeds are the phrases the carve-out paragraph must state.
var actingLegsNeeds = []string{"write tools", "read-only"}

// actingLegsLegs maps a router row number to the step file that is its acting leg.
var actingLegsLegs = map[string]string{"5d": "commands/steps/own-parks.md"}

// actingLegsHeader is the router-table header.
var actingLegsHeader = []string{"#", "Step", "When", "File"}

// runActingLegs ports check-acting-legs.py: the round's delegate rule carves out its acting
// legs, each leg states it at its own home, and the router still dispatches every leg.
func runActingLegs(root string, _ []string, stdout, stderr io.Writer) int {
	commandsDir := filepath.Join(root, "commands")
	var failures []string

	found := actingLegsOccurrences(commandsDir)
	total := 0
	for _, f := range found {
		total += f.count
	}
	switch {
	case total == 0:
		failures = append(failures, fmt.Sprintf(
			"no file under commands/ carries the carve-out %s.\n"+
				"      Without it the delegate rule reads as 'anything not the sweep', which "+
				"swallows rows 5b, 5c, 5d and 16b — the legs whose whole purpose is to act.",
			workerTargetRepr(actingLegsCarveout)))
	case total > 1:
		var where []string
		for _, f := range found {
			where = append(where, fmt.Sprintf("%s ×%d", f.rel, f.count))
		}
		failures = append(failures, fmt.Sprintf(
			"the carve-out %s appears %d times: %s.\n"+
				"      One copy only — the step files point at it rather than restating it.",
			workerTargetRepr(actingLegsCarveout), total, strings.Join(where, ", ")))
	default:
		home := found[0].rel
		if home != actingLegsCarveoutHome {
			failures = append(failures, fmt.Sprintf(
				"%s: the carve-out's home must be %s, beside the delegate rule it excepts.\n"+
					"      A carve-out filed away from its rule is read by nobody.",
				home, actingLegsCarveoutHome))
		} else {
			block := actingLegsParagraph(filepath.Join(root, home), actingLegsCarveout)
			for _, need := range actingLegsNeeds {
				if !strings.Contains(block, need) {
					failures = append(failures, fmt.Sprintf(
						"%s: the carve-out does not state %s.\n"+
							"      It must name the write tools a delegated run needs and say that "+
							"a read-only run is not a run of the leg — the measured failure.",
						home, workerTargetRepr(need)))
				}
			}
		}
	}

	for row, leg := range actingLegsLegs {
		failures = append(failures, actingLegsLegFailures(root, row, leg)...)
	}

	rows := actingLegsRouterRows(filepath.Join(root, actingLegsCarveoutHome))
	for row, leg := range actingLegsLegs {
		if !roundOverlapContains(rows[row], filepath.Base(leg)) {
			failures = append(failures, fmt.Sprintf(
				"%s: row %s does not name %s.\n"+
					"      A carve-out for a row the router no longer dispatches governs nothing.",
				actingLegsCarveoutHome, row, filepath.Base(leg)))
		}
	}

	if len(failures) > 0 {
		fmt.Fprintf(stderr, "acting-legs FAILED: %d problem(s)\n", len(failures))
		for _, f := range failures {
			fmt.Fprintf(stderr, "  - %s\n", f)
		}
		return 1
	}
	fmt.Fprintf(stdout,
		"acting-legs ok: %s appears once, in %s, and every acting leg states it at its own home\n",
		workerTargetRepr(actingLegsCarveout), actingLegsCarveoutHome)
	return 0
}

// actingLegsLegFailures checks one leg's own file (marker count + pointer).
func actingLegsLegFailures(root, row, leg string) []string {
	rel := leg
	data, err := os.ReadFile(filepath.Join(root, leg))
	if err != nil {
		return []string{fmt.Sprintf("%s: named as row %s's acting leg but the file does not exist", rel, row)}
	}
	text := string(data)
	n := strings.Count(text, actingLegsStepMarker)
	var failures []string
	if n == 0 {
		failures = append(failures, fmt.Sprintf(
			"%s: carries no acting statement %s.\n"+
				"      Row %s exists to act. A file that never says so can be delegated "+
				"read-only — the round then prints a count it was told to, not one it measured.",
			rel, workerTargetRepr(actingLegsStepMarker), row))
	} else if n > 1 {
		failures = append(failures, fmt.Sprintf("%s: the acting statement appears %d times — once is the rule", rel, n))
	}
	if !strings.Contains(text, actingLegsPointer) {
		failures = append(failures, fmt.Sprintf(
			"%s: does not point at %s for the delegation carve-out.\n"+
				"      The exception has one home; the leg names it rather than restating it.",
			rel, actingLegsPointer))
	}
	return failures
}

// actingLegsOccurrences returns the files under commands/ carrying the carve-out marker.
func actingLegsOccurrences(commandsDir string) []struct {
	rel   string
	count int
} {
	var found []struct {
		rel   string
		count int
	}
	var paths []string
	_ = filepath.Walk(commandsDir, func(path string, fi os.FileInfo, err error) error {
		if err == nil && !fi.IsDir() && strings.HasSuffix(path, ".md") {
			paths = append(paths, path)
		}
		return nil
	})
	sort.Strings(paths)
	for _, path := range paths {
		data, readErr := os.ReadFile(path)
		if readErr != nil {
			continue
		}
		n := strings.Count(string(data), actingLegsCarveout)
		if n > 0 {
			rel := "commands/" + strings.TrimPrefix(path, commandsDir+string(filepath.Separator))
			found = append(found, struct {
				rel   string
				count int
			}{rel, n})
		}
	}
	return found
}

// actingLegsParagraph returns the blank-line-delimited block containing marker, or "".
func actingLegsParagraph(path, marker string) string {
	data, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	for _, block := range strings.Split(string(data), "\n\n") {
		if strings.Contains(block, marker) {
			return block
		}
	}
	return ""
}

// actingLegsRouterRows parses one command file's router table into {row: [basenames]}.
func actingLegsRouterRows(path string) map[string][]string {
	rows := make(map[string][]string)
	data, err := os.ReadFile(path)
	if err != nil {
		return rows
	}
	lines := strings.Split(string(data), "\n")
	i := 0
	for i < len(lines) {
		if cellsEqual(cells(lines[i]), actingLegsHeader) {
			j := i + 1
			if j < len(lines) && isSeparator(lines[j]) {
				j++
			}
			for j < len(lines) && strings.HasPrefix(strings.TrimSpace(lines[j]), "|") {
				c := cells(lines[j])
				if len(c) >= 4 {
					var named []string
					for _, part := range strings.Split(c[3], "·") {
						base := strings.TrimSpace(strings.Trim(strings.TrimSpace(part), "`"))
						if base != "" && !strings.HasPrefix(base, "*") {
							named = append(named, filepath.Base(base))
						}
					}
					rows[c[0]] = named
				}
				j++
			}
			i = j
		} else {
			i++
		}
	}
	return rows
}
