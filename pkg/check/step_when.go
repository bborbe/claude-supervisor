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

// stepWhenHeader is the router table's header row. A command file carrying it is
// a router whose step files restate each row's When.
var stepWhenHeader = []string{"#", "Step", "When", "File"}

// stepWhenRow is one parsed router row: its number, its normative When cell and
// the step-file basenames it names.
type stepWhenRow struct {
	number string
	when   string
	files  []string
}

// runStepWhen ports check-step-when.py: a step file's `When:` must be
// byte-identical to its router row's `When` cell. Routers are discovered, not
// hard-coded — every commands/*.md carrying the header is checked.
func runStepWhen(root string, _ []string, stdout, stderr io.Writer) int {
	commandsDir := filepath.Join(root, "commands")
	stepsDir := filepath.Join(commandsDir, "steps")
	routers, err := filepath.Glob(filepath.Join(commandsDir, "*.md"))
	if err != nil {
		fmt.Fprintf(stderr, "step-when FAILED: %v\n", err)
		return 1
	}
	sort.Strings(routers)

	checked := 0
	var failures []string
	for _, router := range routers {
		routerName := filepath.Base(router)
		for _, row := range routerTables(router, stepsDir) {
			for _, base := range row.files {
				rel := "commands/steps/" + base
				failure, counted := stepWhenFailure(
					filepath.Join(stepsDir, base), rel, routerName, row.number, row.when)
				if failure != "" {
					failures = append(failures, failure)
				}
				if counted {
					checked++
				}
			}
		}
	}

	if len(failures) > 0 {
		fmt.Fprintf(stderr, "step-when FAILED: %d problem(s)\n", len(failures))
		for _, f := range failures {
			fmt.Fprintf(stderr, "  - %s\n", f)
		}
		return 1
	}
	fmt.Fprintf(stdout, "step-when ok: %d step file(s) restate their router row's When exactly\n", checked)
	return 0
}

// stepWhenFailure returns the failure message for one step file ("" when it matches) and
// whether it counted as checked. A missing file or missing `When:` line is a failure that
// does not count; a mismatch is a failure that still counts; a match counts with no failure.
func stepWhenFailure(stepPath, rel, routerName, rowNumber, wantWhen string) (string, bool) {
	if _, err := os.Stat(stepPath); err != nil {
		return fmt.Sprintf("%s: named by %s row %s but does not exist", rel, routerName, rowNumber), false
	}
	got, ok := whenLine(stepPath)
	if !ok {
		return fmt.Sprintf("%s: carries no `When:` line (row %s of %s)", rel, rowNumber, routerName), false
	}
	if got != wantWhen {
		return fmt.Sprintf(
			"%s: `When:` disagrees with %s row %s.\n"+
				"      router says: %s\n"+
				"      step file says: %s\n"+
				"      The router row is normative — the step file restates it and must match.",
			rel, routerName, rowNumber, wantWhen, got), true
	}
	return "", true
}

// routerTables parses every router table in one command file into rows.
func routerTables(routerPath, stepsDir string) []stepWhenRow {
	data, err := os.ReadFile(routerPath)
	if err != nil {
		return nil
	}
	lines := strings.Split(string(data), "\n")
	var rows []stepWhenRow
	i := 0
	for i < len(lines) {
		if cellsEqual(cells(lines[i]), stepWhenHeader) {
			j := i + 1
			if j < len(lines) && isSeparator(lines[j]) {
				j++
			}
			for j < len(lines) && strings.HasPrefix(strings.TrimSpace(lines[j]), "|") {
				c := cells(lines[j])
				if len(c) >= 4 {
					rows = append(rows, stepWhenRow{
						number: c[0],
						when:   c[2],
						files:  namedStepFiles(c[3], stepsDir),
					})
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

// namedStepFiles splits a File cell on `·` and returns the basenames of the step
// files it names, skipping an inline row that names none. stepsDir is unused for
// the basename but documents that these resolve under commands/steps.
func namedStepFiles(cell, stepsDir string) []string {
	_ = stepsDir
	var named []string
	for _, part := range strings.Split(cell, "·") {
		base := strings.TrimSpace(strings.Trim(strings.TrimSpace(part), "`"))
		if base == "" || strings.HasPrefix(base, "*") {
			continue
		}
		named = append(named, filepath.Base(base))
	}
	return named
}

// cells splits a markdown table line into trimmed cells.
func cells(line string) []string {
	trimmed := strings.Trim(strings.TrimSpace(line), "|")
	parts := strings.Split(trimmed, "|")
	out := make([]string, len(parts))
	for i, p := range parts {
		out[i] = strings.TrimSpace(p)
	}
	return out
}

// cellsEqual reports whether two cell slices are identical.
func cellsEqual(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

// isSeparator reports whether a table line is a header separator row.
func isSeparator(line string) bool {
	trimmed := strings.ReplaceAll(strings.Trim(strings.TrimSpace(line), "|"), " ", "")
	for _, r := range trimmed {
		if r != '-' && r != ':' && r != '|' {
			return false
		}
	}
	return true
}

// whenLine returns a step file's `When:` value, and whether it carries one.
func whenLine(path string) (string, bool) {
	data, err := os.ReadFile(path)
	if err != nil {
		return "", false
	}
	for _, line := range strings.Split(string(data), "\n") {
		if strings.HasPrefix(line, "When:") {
			return strings.TrimSpace(line[len("When:"):]), true
		}
	}
	return "", false
}
