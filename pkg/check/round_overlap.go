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

// roundOverlap markers and router names.
const (
	roundOverlapMarker     = "is ABSORBED, never run"
	roundOverlapEveryTick  = "every tick"
	roundOverlapTickSuffix = "-tick.md"
)

// roundOverlapRoundRouters are the round routers that are not `*-tick.md`.
var roundOverlapRoundRouters = []string{"commands/goal-drive.md"}

// roundOverlapHeader is the router-table header.
var roundOverlapHeader = []string{"#", "Step", "When", "File"}

// roundOverlapRow is one parsed router row: which router, its When cell, the step basenames.
type roundOverlapRow struct {
	router string
	when   string
	named  []string
}

// runRoundOverlap ports check-round-overlap.py: the round-overlap rule has exactly one home
// (a step file) and a round-router row with an every-tick When dispatches it.
func runRoundOverlap(root string, _ []string, stdout, stderr io.Writer) int {
	commandsDir := filepath.Join(root, "commands")
	stepsDir := filepath.Join(commandsDir, "steps")

	found := roundOverlapMarkerOccurrences(commandsDir)
	total := 0
	for _, f := range found {
		total += f.count
	}

	var failures []string
	switch {
	case total == 0:
		failures = append(failures, fmt.Sprintf(
			"no file under commands/ carries the rule marker %s.\n"+
				"      The rule is missing, not merely misplaced — and a missing rule passes "+
				"a naive single-home count.", workerTargetRepr(roundOverlapMarker)))
	case total > 1:
		var where []string
		for _, f := range found {
			where = append(where, fmt.Sprintf("%s ×%d", f.rel, f.count))
		}
		failures = append(failures, fmt.Sprintf(
			"the rule marker %s appears %d times: %s.\n"+
				"      One copy only — a second copy is the counter a grep cannot tell from "+
				"the real one, and one file carrying it twice is still two homes.",
			workerTargetRepr(roundOverlapMarker), total, strings.Join(where, ", ")))
	default:
		home := found[0]
		failures = append(failures, roundOverlapHomeFailures(root, commandsDir, stepsDir, home.rel)...)
	}

	if len(failures) > 0 {
		fmt.Fprintf(stderr, "round-overlap FAILED: %d problem(s)\n", len(failures))
		for _, f := range failures {
			fmt.Fprintf(stderr, "  - %s\n", f)
		}
		return 1
	}
	fmt.Fprintf(stdout,
		"round-overlap ok: %s appears once, in %s, named by a round-router row that fires every tick\n",
		workerTargetRepr(roundOverlapMarker), found[0].rel)
	return 0
}

// roundOverlapHomeFailures checks the single-home half: the home is a step file, and a
// round-router row with an every-tick When names it.
func roundOverlapHomeFailures(root, commandsDir, stepsDir, rel string) []string {
	homePath := filepath.Join(root, rel)
	if filepath.Dir(homePath) != stepsDir {
		return []string{fmt.Sprintf(
			"%s: the rule's home must be a step file under commands/steps/.\n"+
				"      The arm is invoked once and never re-read, so a per-round rule there "+
				"stops governing after the first tick.", rel)}
	}
	base := filepath.Base(homePath)
	var namedBy, roundRows []roundOverlapRow
	for _, row := range roundOverlapRouterRows(commandsDir) {
		if !roundOverlapContains(row.named, base) {
			continue
		}
		namedBy = append(namedBy, row)
		routerRel := "commands/" + filepath.Base(row.router)
		if strings.HasSuffix(filepath.Base(row.router), roundOverlapTickSuffix) ||
			roundOverlapContains(roundOverlapRoundRouters, routerRel) {
			roundRows = append(roundRows, row)
		}
	}
	var reaching []roundOverlapRow
	for _, row := range roundRows {
		if strings.HasPrefix(row.when, roundOverlapEveryTick) {
			reaching = append(reaching, row)
		}
	}

	switch {
	case len(namedBy) == 0:
		return []string{fmt.Sprintf(
			"%s: no router row names this file.\n"+
				"      The file's own `When:` describes itself; the router is what actually "+
				"reads it. A step file nothing dispatches is dead text.", rel)}
	case len(roundRows) == 0:
		return []string{fmt.Sprintf(
			"%s: only the arm names it — %s.\n"+
				"      The arm (`commands/goal-loop.md`) is invoked once to start the loop and "+
				"is never re-invoked, so a row there does NOT read the rule on the rounds it "+
				"governs. A round router — a `*-tick.md` file, or one of %s — must name this file.",
			rel, roundOverlapShown(namedBy), strings.Join(roundOverlapRoundRouters, ", "))}
	case len(reaching) == 0:
		return []string{fmt.Sprintf(
			"%s: the tick router names it, but no row's `When` is every-tick — %s.\n"+
				"      A gated row is skipped on every tick whose `When` does not hold, so the "+
				"rule would not be read on the rounds it governs.", rel, roundOverlapShown(roundRows))}
	}
	return nil
}

// roundOverlapShown renders "; name: 'when'" for a set of rows.
func roundOverlapShown(rows []roundOverlapRow) string {
	parts := make([]string, len(rows))
	for i, r := range rows {
		parts[i] = fmt.Sprintf("%s: %s", filepath.Base(r.router), workerTargetRepr(r.when))
	}
	return strings.Join(parts, "; ")
}

// roundOverlapMarkerOccurrences returns the files under commands/ that carry the marker.
func roundOverlapMarkerOccurrences(commandsDir string) []struct {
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
		n := strings.Count(string(data), roundOverlapMarker)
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

// roundOverlapRouterRows parses every router table under commands/*.md (top-level only,
// matching the Python's non-recursive glob).
func roundOverlapRouterRows(commandsDir string) []roundOverlapRow {
	var rows []roundOverlapRow
	paths, _ := filepath.Glob(filepath.Join(commandsDir, "*.md"))
	sort.Strings(paths)
	for _, path := range paths {
		data, err := os.ReadFile(path)
		if err != nil {
			continue
		}
		lines := strings.Split(string(data), "\n")
		i := 0
		for i < len(lines) {
			if cellsEqual(cells(lines[i]), roundOverlapHeader) {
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
							if base == "" || strings.HasPrefix(base, "*") {
								continue
							}
							named = append(named, filepath.Base(base))
						}
						if len(named) > 0 {
							rows = append(rows, roundOverlapRow{router: path, when: c[2], named: named})
						}
					}
					j++
				}
				i = j
			} else {
				i++
			}
		}
	}
	return rows
}

// roundOverlapContains reports whether list contains want.
func roundOverlapContains(list []string, want string) bool {
	for _, v := range list {
		if v == want {
			return true
		}
	}
	return false
}
