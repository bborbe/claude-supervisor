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
	"strconv"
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

// fleetScreenDriveBlockHeading is the digest block the delegate writes with the drive leg's
// blocked rows and the flagged-drive fallback lines — labelled apart from the attention
// feed's "BLOCKED (feed, raised — not verified open)" section because they are different sets.
const fleetScreenDriveBlockHeading = "DRIVE BLOCKED (drive leg verdicts — not the feed gates)"

// fleetScreenDriveBlockEnd closes the block, matching the digest's other <!-- …:end --> markers.
const fleetScreenDriveBlockEnd = "<!-- drive-blocked:end -->"

// fleetScreenBlockedCountRe reads the hand-back's blocked=<n|not-run> from <round>.round. Any
// count may be not-run on its own, so revived= is matched by position, not by value.
var fleetScreenBlockedCountRe = regexp.MustCompile(`(?m)^revived=\S+ · blocked=(\S+)`)

// fleetScreenHandbackCounts is the tail of the hand-back command in agents/fleet-round.md: the
// counts line fleetScreenBlockedCountRe reads, without which no <round>.round carries a tally.
const fleetScreenHandbackCounts = "machine half summary\nrevived=<n> · blocked=<n> · reaped=<n>\""

// fleetScreenDriveBlockedRe reads the drive payload header's "· <n> blocked ·" tally.
var fleetScreenDriveBlockedRe = regexp.MustCompile(`· (\d+) blocked ·`)

// fleetScreenDriveBlockRowRe is one blocked row's documented shape: <sid> · <name> · blocked.
var fleetScreenDriveBlockRowRe = regexp.MustCompile(`^\S+ · .+ · blocked$`)

// fleetScreenDriveBlockDocs are the docs that must name the digest's DRIVE BLOCKED block: the
// delegate writes it, the manager reads it.
var fleetScreenDriveBlockDocs = []string{
	"commands/steps/output-shape.md",
	"agents/fleet-round.md",
	"commands/steps/needs-input.md",
	"commands/steps/fleet-round-tail.md",
}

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
	for _, rel := range fleetScreenDriveBlockDocs {
		data, err := os.ReadFile(filepath.Join(root, rel))
		if err != nil {
			problems = append(problems, fmt.Sprintf("%s: cannot read: %v", rel, err))
			continue
		}
		if !strings.Contains(string(data), fleetScreenDriveBlockHeading) {
			problems = append(problems, fmt.Sprintf("%s: does not name the digest's %q block", rel, fleetScreenDriveBlockHeading))
		}
		if rel == "agents/fleet-round.md" && !strings.Contains(string(data), fleetScreenHandbackCounts) {
			problems = append(problems, fmt.Sprintf("%s: the hand-back command does not write the counts line %q reads", rel, "check fleet-screen"))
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
	problems = append(problems, fleetScreenDigestBlock(renderPath, render)...)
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

// fleetScreenDigestBlock validates the digest's DRIVE BLOCKED block against the hand-back's
// blocked=<n>: the block must exist and be closed, its blocked-row count must equal n, and a
// zero count must print an explicit none. A tally that is not-run, or that no source carries,
// fails closed: the block must then print not-run, never rows or none that nothing backs. A
// round without a digest is left to the other checks.
func fleetScreenDigestBlock(renderPath, render string) []string {
	base := strings.TrimSuffix(renderPath, ".render")
	digestData, err := os.ReadFile(base + ".digest")
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return []string{fmt.Sprintf("cannot read the digest: %v", err)}
	}
	block := fleetScreenParseDriveBlock(string(digestData))
	if !block.found {
		return []string{fmt.Sprintf("digest has no %q block", fleetScreenDriveBlockHeading)}
	}
	if !block.closed {
		return []string{fmt.Sprintf("digest DRIVE BLOCKED block is not closed by %q", fleetScreenDriveBlockEnd)}
	}
	// Both files are optional sources: an unreadable one yields no tally, which fails closed.
	roundData, _ := os.ReadFile(base + ".round")
	driveData, _ := os.ReadFile(base + ".drive")
	blocked, ok := fleetScreenDriveBlockedTally(string(roundData), render, string(driveData))
	if !ok {
		if !block.notRun || block.none || len(block.rows) > 0 {
			return []string{"digest DRIVE BLOCKED block must print not-run and nothing else: the hand-back's blocked count is not-run or unreadable"}
		}
		return nil
	}
	problems := []string{}
	if block.notRun {
		problems = append(problems, fmt.Sprintf("digest DRIVE BLOCKED block prints not-run, hand-back blocked=%d", blocked))
	}
	if block.none && len(block.rows) > 0 {
		problems = append(problems, "digest DRIVE BLOCKED block prints none beside blocked rows")
	}
	if blocked == 0 && !block.none {
		problems = append(problems, "digest DRIVE BLOCKED block has no explicit none (hand-back blocked=0)")
	}
	for _, row := range block.rows {
		if !fleetScreenDriveBlockRowRe.MatchString(row) {
			problems = append(problems, fmt.Sprintf("digest DRIVE BLOCKED row %q is not \"<sid> · <name> · blocked\"", row))
		}
	}
	if len(block.rows) != blocked {
		problems = append(problems, fmt.Sprintf(
			"digest DRIVE BLOCKED has %d blocked row(s), hand-back blocked=%d", len(block.rows), blocked))
	}
	return problems
}

// fleetScreenDriveBlockedTally reads the drive leg's blocked count from the first source that
// carries it: the hand-back's blocked=<n> in <round>.round, then the render's Drive-leg header
// (the drive payload verbatim), then <round>.drive's header. A hand-back of blocked=not-run is
// final — a drive payload that landed after the hand-back does not override it — and reads,
// like a round no source covers, as ok=false.
func fleetScreenDriveBlockedTally(roundText, render, driveText string) (blocked int, ok bool) {
	if m := fleetScreenBlockedCountRe.FindStringSubmatch(roundText); m != nil {
		n, err := strconv.Atoi(m[1])
		return n, err == nil
	}
	for _, text := range []string{render, driveText} {
		for _, line := range strings.Split(text, "\n") {
			t := strings.TrimSpace(line)
			if !strings.HasPrefix(t, "fleet-drive — ") {
				continue
			}
			if m := fleetScreenDriveBlockedRe.FindStringSubmatch(t); m != nil {
				if n, err := strconv.Atoi(m[1]); err == nil {
					return n, true
				}
			}
		}
	}
	return 0, false
}

// fleetScreenDriveBlock is the digest's parsed DRIVE BLOCKED block.
type fleetScreenDriveBlock struct {
	rows   []string // the blocked rows; "flagged-drive fallback:" lines are not rows
	none   bool     // the block prints an explicit none
	notRun bool     // the block prints not-run
	found  bool     // the heading exists
	closed bool     // the end marker follows it; without it the rows cannot be told from what follows
}

// fleetScreenParseDriveBlock reads the block from its heading to its end marker. Only the
// marker closes the block — blank lines inside it are skipped.
func fleetScreenParseDriveBlock(digest string) fleetScreenDriveBlock {
	block := fleetScreenDriveBlock{}
	for _, raw := range strings.Split(digest, "\n") {
		line := strings.TrimSpace(raw)
		switch {
		case !block.found:
			block.found = line == fleetScreenDriveBlockHeading
		case line == fleetScreenDriveBlockEnd:
			block.closed = true
			return block
		case line == "" || strings.HasPrefix(line, "flagged-drive fallback:"):
		case line == "none":
			block.none = true
		case line == "not-run":
			block.notRun = true
		default:
			block.rows = append(block.rows, line)
		}
	}
	return block
}
