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
	"strings"

	"github.com/bborbe/claude-supervisor/pkg/fleetscreen"
)

// fleetScreenDocs are the docs that must state the one-screen print and the never-read rule.
var fleetScreenDocs = []string{
	"commands/steps/output-shape.md",
	"commands/steps/round-dispatch.md",
	"agents/fleet-round.md",
	"commands/steps/fleet-round-tail.md",
	"docs/handback-contract.md",
	"docs/fleet-surface.md",
}

// fleetScreenAllDocs are the seven places the verbatim-print phrase must be gone from.
var fleetScreenAllDocs = []string{
	"commands/steps/output-shape.md",
	"commands/steps/round-dispatch.md",
	"agents/fleet-round.md",
	"commands/fleet-drive.md",
	"commands/steps/fleet-round-tail.md",
	"docs/handback-contract.md",
	"docs/fleet-surface.md",
}

// fleetScreenManagerDocs are the manager-side docs that must say the manager never reads the render.
var fleetScreenManagerDocs = []string{
	"commands/steps/round-dispatch.md",
	"agents/fleet-round.md",
	"commands/steps/fleet-round-tail.md",
	"docs/handback-contract.md",
}

// fleetScreenVerbatimRe is the SC5 zero-hit pattern: case- and whitespace-tolerant, and
// covering the inflected forms (print / prints / printed / printing) the pre-PR docs
// carried — e.g. "the manager prints the render file" at agents/fleet-round.md:161.
var fleetScreenVerbatimRe = regexp.MustCompile(
	`(?i)print(?:s|ed|ing)?\s+that\s+file\s+verbatim|print(?:s|ed|ing)?\s+verbatim\s+by\s+the\s+manager|print(?:s|ed|ing)?\s+the\s+render\b`)

// fleetScreenManagerSteps are the manager-facing docs whose instructions must never tell the
// manager to name or read a fleet-handback path other than <round>.screen and <round>.digest
// in its own command — the render is written and read through the round-id helpers and the
// digest (SC2: the manager's tool inputs carry no `.render` and no other fleet-handback path).
var fleetScreenManagerSteps = []string{
	"commands/steps/fleet-round-tail.md",
	"commands/steps/needs-input.md",
	"commands/steps/round-dispatch.md",
	"commands/fleet-drive.md",
	"docs/handback-contract.md",
	"docs/fleet-surface.md",
}

// fleetScreenDirectRenderRe matches the pre-fix manager-facing phrases that made the manager
// name the render or parks file itself: the flagged-drive line written straight to the
// render, a read of the render file, and a read at the parks= path.
var fleetScreenDirectRenderRe = regexp.MustCompile(
	`(?is)one\s+line\s+per\s+row\s+to\s+the\s+render|read\s+from\s+the\s+render\s+file|read\s+at\s+the\s+` + "`parks=`" + `\s+path`)

var fleetScreenChangedRe = regexp.MustCompile(`(?m)^changed: `)
var fleetScreenDoneRe = regexp.MustCompile(`(?m)^done: `)
var fleetScreenOperatorRe = regexp.MustCompile(`(?m)^operator: `)

// fleetScreenCardRe matches a card id at the start of a card: line or after a packing
// separator — never in the middle of a summary.
var fleetScreenCardRe = regexp.MustCompile(`(?m)(?:^| · )card: (\S+) `)

// runFleetScreen checks the one-screen print contract. With no arguments it checks the
// repository docs (precommit). With --screen and --render it validates a live round's
// short form against its render and, when --board is given, the attention store's open
// cards. Exit codes: 0 pass, 1 fail, 2 refused (unreadable input or bad args).
func runFleetScreen(root string, args []string, stdout, stderr io.Writer) int {
	var screenPath, renderPath, boardURL string
	for i := 0; i < len(args); i++ {
		name, inline, inlineSet := strings.Cut(args[i], "=")
		value := func() (string, bool) {
			if inlineSet {
				return inline, true
			}
			if i+1 >= len(args) {
				return "", false
			}
			i++
			return args[i], true
		}
		switch name {
		case "--screen":
			v, ok := value()
			if !ok {
				return fleetScreenUsage(stderr, "argument --screen: expected one argument")
			}
			screenPath = v
		case "--render":
			v, ok := value()
			if !ok {
				return fleetScreenUsage(stderr, "argument --render: expected one argument")
			}
			renderPath = v
		case "--board":
			v, ok := value()
			if !ok {
				return fleetScreenUsage(stderr, "argument --board: expected one argument")
			}
			boardURL = v
		default:
			return fleetScreenUsage(stderr, "unrecognized argument: "+args[i])
		}
	}
	if screenPath == "" && renderPath == "" {
		return fleetScreenStatic(root, stdout, stderr)
	}
	if screenPath == "" || renderPath == "" {
		return fleetScreenUsage(stderr, "--screen and --render are both required")
	}
	return fleetScreenLive(screenPath, renderPath, boardURL, stdout, stderr)
}

func fleetScreenUsage(stderr io.Writer, message string) int {
	fmt.Fprintln(stderr, "usage: check fleet-screen [--screen PATH --render PATH [--board URL]]")
	fmt.Fprintf(stderr, "fleet-screen: error: %s\n", message)
	return 2
}

// fleetScreenStatic checks the docs contract.
func fleetScreenStatic(root string, stdout, stderr io.Writer) int {
	problems := []string{}
	for _, rel := range fleetScreenDocs {
		data, err := os.ReadFile(filepath.Join(root, rel))
		if err != nil {
			problems = append(problems, fmt.Sprintf("%s: missing", rel))
			continue
		}
		if !strings.Contains(string(data), "<round>.screen") {
			problems = append(problems, fmt.Sprintf("%s: does not name <round>.screen", rel))
		}
	}
	if data, err := os.ReadFile(filepath.Join(root, "commands/steps/output-shape.md")); err == nil {
		if !strings.Contains(string(data), "claude-wrapper fleet-screen") {
			problems = append(problems,
				"commands/steps/output-shape.md: does not name claude-wrapper fleet-screen")
		}
	}
	for _, rel := range fleetScreenManagerDocs {
		data, err := os.ReadFile(filepath.Join(root, rel))
		if err != nil {
			continue
		}
		if !strings.Contains(string(data), "never read") {
			problems = append(problems, fmt.Sprintf("%s: does not state the manager never reads <round>.render", rel))
		}
	}
	for _, rel := range fleetScreenAllDocs {
		data, err := os.ReadFile(filepath.Join(root, rel))
		if err != nil {
			continue
		}
		if loc := fleetScreenVerbatimRe.FindIndex(data); loc != nil {
			problems = append(problems, fmt.Sprintf(
				"%s: still carries the verbatim-print phrase %q", rel, string(data[loc[0]:loc[1]])))
		}
	}
	for _, rel := range fleetScreenManagerSteps {
		data, err := os.ReadFile(filepath.Join(root, rel))
		if err != nil {
			continue
		}
		if loc := fleetScreenDirectRenderRe.FindIndex(data); loc != nil {
			problems = append(problems, fmt.Sprintf(
				"%s: tells the manager to name or read the render/parks file directly (%q) — use the round-id helper or the digest",
				rel, strings.Join(strings.Fields(string(data[loc[0]:loc[1]])), " ")))
		}
	}
	if data, err := os.ReadFile(filepath.Join(root, "commands/steps/fleet-round-tail.md")); err == nil {
		if !strings.Contains(string(data), "--append-lines") {
			problems = append(problems, "commands/steps/fleet-round-tail.md: does not name the round-id --append-lines helper")
		}
	}
	if data, err := os.ReadFile(filepath.Join(root, "commands/steps/needs-input.md")); err == nil {
		if !strings.Contains(string(data), "NEEDS-INPUT ROUTED") {
			problems = append(problems, "commands/steps/needs-input.md: does not name the digest's NEEDS-INPUT ROUTED block")
		}
	}
	if len(problems) > 0 {
		fmt.Fprintln(stderr, "fleet-screen FAILED:")
		for _, p := range problems {
			fmt.Fprintf(stderr, "  - %s\n", p)
		}
		return 1
	}
	fmt.Fprintln(stdout, "fleet-screen ok: the docs state the one-screen print and carry no verbatim-print phrase")
	return 0
}

// fleetScreenLive validates a live <round>.screen against its <round>.render.
func fleetScreenLive(screenPath, renderPath, boardURL string, stdout, stderr io.Writer) int {
	screenData, err := os.ReadFile(screenPath)
	if err != nil {
		fmt.Fprintf(stderr, "fleet-screen REFUSED: cannot read %s: %v\n", screenPath, err)
		return 2
	}
	renderData, err := os.ReadFile(renderPath)
	if err != nil {
		fmt.Fprintf(stderr, "fleet-screen REFUSED: cannot read %s: %v\n", renderPath, err)
		return 2
	}
	screen := string(screenData)
	render := string(renderData)

	problems := []string{}
	// Count lines the way `wc -l` does: newline count, plus a final unterminated line. A
	// trailing blank line counts as a line; only the one terminating newline is dropped for
	// iteration.
	lineCount := strings.Count(screen, "\n")
	if screen != "" && !strings.HasSuffix(screen, "\n") {
		lineCount++
	}
	lines := strings.Split(strings.TrimSuffix(screen, "\n"), "\n")
	if lineCount > fleetscreen.MaxLines {
		problems = append(problems, fmt.Sprintf("screen has %d lines (max %d)", lineCount, fleetscreen.MaxLines))
	}
	if len(screenData) > fleetscreen.MaxBytes {
		problems = append(problems, fmt.Sprintf("screen has %d bytes (max %d)", len(screenData), fleetscreen.MaxBytes))
	}
	if !fleetScreenChangedRe.MatchString(screen) {
		problems = append(problems, "screen has no `changed: ` line")
	}
	if !fleetScreenDoneRe.MatchString(screen) {
		problems = append(problems, "screen has no `done: ` line")
	}
	if n := len(fleetScreenOperatorRe.FindAllStringIndex(screen, -1)); n != 1 {
		problems = append(problems, fmt.Sprintf("screen has %d `operator: ` lines (want 1)", n))
	}
	if !strings.Contains(screen, filepath.Base(renderPath)) {
		problems = append(problems, "screen does not name the render path")
	}
	if !fleetscreen.FirstLineIsMarker(render) {
		problems = append(problems, "render does not start with the fleet round marker line")
	}
	if !fleetscreen.RosterBeforeFirstHeading(render) {
		problems = append(problems, "render does not carry the roster table before the first `## ` heading")
	}
	for _, heading := range fleetscreen.MissingCanonicalHeadings(render) {
		problems = append(problems, fmt.Sprintf(
			"render does not carry the canonical heading %q exactly once", heading))
	}
	for _, line := range lines {
		t := strings.TrimSpace(line)
		if strings.HasPrefix(t, "truncated:") &&
			(strings.Contains(t, "omitted") || strings.Contains(t, "could not fit")) {
			problems = append(problems, "screen was truncated ("+t+") — this round does not meet SC4")
			break
		}
	}
	operatorRows := fleetscreen.Section4Rows(render)
	for _, row := range operatorRows {
		id := fleetscreen.RowID(row)
		if id == "" {
			continue
		}
		if !strings.Contains(screen, id) {
			problems = append(problems, fmt.Sprintf("render section-4 row %s is not represented in the screen", id))
		}
	}
	if boardURL != "" {
		ids, err := fleetScreenBoardIDs(boardURL)
		if err != nil {
			fmt.Fprintf(stderr, "fleet-screen REFUSED: board %s: %v\n", boardURL, err)
			return 2
		}
		for _, m := range fleetScreenCardRe.FindAllStringSubmatch(screen, -1) {
			if !ids[m[1]] {
				problems = append(problems, fmt.Sprintf("card %s is not an open card in the attention store", m[1]))
			}
		}
	}
	renderTokens := fleetscreen.TokenCount(render)
	screenTokens := fleetscreen.TokenCount(screen)
	if renderTokens != screenTokens {
		problems = append(problems, fmt.Sprintf(
			"seven-token count differs: render %d, screen %d", renderTokens, screenTokens))
	}
	if len(problems) > 0 {
		fmt.Fprintln(stderr, "fleet-screen FAILED:")
		for _, p := range problems {
			fmt.Fprintf(stderr, "  - %s\n", p)
		}
		return 1
	}
	fmt.Fprintf(stdout, "fleet-screen ok: %d lines, %d bytes, %d operator row(s), %d token line(s)\n",
		lineCount, len(screenData), len(operatorRows), screenTokens)
	return 0
}

func fleetScreenBoardIDs(base string) (map[string]bool, error) {
	return fleetscreen.FetchBoardIDs(base)
}
