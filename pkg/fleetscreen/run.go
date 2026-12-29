// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package fleetscreen

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/bborbe/claude-supervisor/pkg/openitems"
	"github.com/bborbe/claude-supervisor/pkg/statehome"
)

// ExitFailed is the exit code for an unreadable input or a bad invocation.
const ExitFailed = 2

// ExitOverflow is the exit code when the operator items and tail verdicts do not fit the
// screen cap even after packing; the screen still names the render path and says so.
const ExitOverflow = 1

var (
	roundNameRe   = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]*$`)
	sessionNameRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9-]*$`)
)

type options struct {
	round       string
	session     string
	dir         string
	ledgerPath  string
	boardURL    string
	appendTail  string
	appendLines string
}

// Run is `fleet-screen --round ROUND [--session SID] [--dir DIR] [--ledger PATH] [--board URL]`
// or `fleet-screen --round ROUND --append-tail FILE [--dir DIR]` or
// `fleet-screen --round ROUND --append-lines FILE [--dir DIR]`. now supplies the
// timestamp a ledger heal writes; package main passes the clock.
func Run(argv []string, out, errOut io.Writer, now func() string) int {
	opts, code, ok := parseArgs(argv, errOut)
	if !ok {
		return code
	}
	if opts.dir == "" {
		root := statehome.ServiceStateRoot()
		if root == "" {
			fmt.Fprintln(errOut, "fleet-screen: cannot resolve the state root (XDG_STATE_HOME/HOME unset)")
			return ExitFailed
		}
		opts.dir = filepath.Join(root, "fleet-handback")
	}
	renderPath := filepath.Join(opts.dir, opts.round+".render")
	screenPath := filepath.Join(opts.dir, opts.round+".screen")
	if opts.appendTail != "" {
		return runAppendTail(opts, screenPath, renderPath, out, errOut, now)
	}
	if opts.appendLines != "" {
		return runAppendLines(opts, screenPath, renderPath, out, errOut)
	}
	return runRender(opts, screenPath, renderPath, out, errOut, now)
}

// parseArgs parses the command line and validates the path-bearing arguments.
func parseArgs(argv []string, errOut io.Writer) (options, int, bool) {
	var opts options
	usage := func(message string) (options, int, bool) {
		fmt.Fprintln(errOut, "usage: fleet-screen --round ROUND [--session SID] [--dir DIR] [--ledger PATH] [--board URL] | --round ROUND --append-tail FILE [--dir DIR] | --round ROUND --append-lines FILE [--dir DIR]")
		fmt.Fprintf(errOut, "fleet-screen: error: %s\n", message)
		return options{}, ExitFailed, false
	}
	flags := map[string]*string{
		"--round":        &opts.round,
		"--session":      &opts.session,
		"--dir":          &opts.dir,
		"--ledger":       &opts.ledgerPath,
		"--board":        &opts.boardURL,
		"--append-tail":  &opts.appendTail,
		"--append-lines": &opts.appendLines,
	}
	for index := 0; index < len(argv); index++ {
		name, inline, inlineSet := strings.Cut(argv[index], "=")
		target, known := flags[name]
		if !known {
			return usage("unrecognized argument: " + argv[index])
		}
		if inlineSet {
			*target = inline
			continue
		}
		if index+1 >= len(argv) {
			return usage("argument " + name + ": expected one argument")
		}
		index++
		*target = argv[index]
	}
	if opts.round == "" {
		return usage("argument --round is required")
	}
	if opts.appendTail != "" && opts.appendLines != "" {
		return usage("argument --append-tail and --append-lines cannot be combined")
	}
	if !roundNameRe.MatchString(opts.round) {
		return usage("argument --round: unsafe round name " + opts.round)
	}
	if opts.session != "" && !sessionNameRe.MatchString(opts.session) {
		return usage("argument --session: unsafe session id " + opts.session)
	}
	return opts, 0, true
}

// buildScreen renders the one-screen short form from the render, the ledger and the board.
func buildScreen(opts options, renderPath, render string, errOut io.Writer, now func() string) (string, error) {
	items, ledgerOK := loadLedger(opts, errOut, now)
	return Render(Input{
		Round:      opts.round,
		RenderPath: renderPath,
		Render:     render,
		Ledger:     items,
		LedgerOK:   ledgerOK,
		BoardIDs:   boardIDsFor(opts.boardURL, errOut),
	})
}

// runRender writes the one-screen short form from the render, the ledger and the board. It
// first rewrites the render's section headings to the canonical ten `## <name>` headings
// (NormalizeHeadings), so the render on disk is the canonical one the probes read.
func runRender(opts options, screenPath, renderPath string, out, errOut io.Writer, now func() string) int {
	raw, err := os.ReadFile(renderPath)
	if err != nil {
		fmt.Fprintf(errOut, "fleet-screen: cannot read %s: %v\n", renderPath, err)
		return ExitFailed
	}
	render := NormalizeHeadings(string(raw))
	if render != string(raw) {
		if err := writeFileKeepingMode(renderPath, []byte(render)); err != nil {
			fmt.Fprintf(errOut, "fleet-screen: cannot write %s: %v\n", renderPath, err)
			return ExitFailed
		}
	}
	screen, renderErr := buildScreen(opts, renderPath, render, errOut, now)
	if err := writeFileKeepingMode(screenPath, []byte(screen)); err != nil {
		fmt.Fprintf(errOut, "fleet-screen: cannot write %s: %v\n", screenPath, err)
		return ExitFailed
	}
	if renderErr != nil {
		fmt.Fprintf(errOut, "fleet-screen: %v — screen written to %s\n", renderErr, screenPath)
		return ExitOverflow
	}
	fmt.Fprintln(out, screenPath)
	return 0
}

// runAppendTail appends the tail's verdict lines to both files. A missing screen is rebuilt
// from the render when the render exists (a round whose screen was never written); only a
// round whose row 20 was skipped (budget exit 14, no render either) gets the minimal header
// screen. The render is written first and the screen last, so the screen never carries
// verdicts the render lacks.
func runAppendTail(opts options, screenPath, renderPath string, out, errOut io.Writer, now func() string) int {
	tail, err := os.ReadFile(opts.appendTail)
	if err != nil {
		fmt.Fprintf(errOut, "fleet-screen: cannot read %s: %v\n", opts.appendTail, err)
		return ExitFailed
	}
	screen, screenExists, err := readOptional(screenPath)
	if err != nil {
		fmt.Fprintf(errOut, "fleet-screen: cannot read %s: %v\n", screenPath, err)
		return ExitFailed
	}
	render, renderExists, err := readOptional(renderPath)
	if err != nil {
		fmt.Fprintf(errOut, "fleet-screen: cannot read %s: %v\n", renderPath, err)
		return ExitFailed
	}
	if renderExists {
		render = NormalizeHeadings(render)
	}
	overflow := false
	if !screenExists {
		if renderExists {
			built, renderErr := buildScreen(opts, renderPath, render, errOut, now)
			screen = built
			overflow = renderErr != nil
		} else {
			screen = emptyScreenHeader(opts.round, renderPath)
		}
	}
	newScreen, newRender := AppendTail(screen, render, string(tail))
	if renderExists {
		if err := writeFileKeepingMode(renderPath, []byte(newRender)); err != nil {
			fmt.Fprintf(errOut, "fleet-screen: cannot write %s: %v\n", renderPath, err)
			return ExitFailed
		}
	}
	if err := writeFileKeepingMode(screenPath, []byte(newScreen)); err != nil {
		fmt.Fprintf(errOut, "fleet-screen: cannot write %s: %v\n", screenPath, err)
		return ExitFailed
	}
	if overflow || ScreenOverflow(newScreen) {
		fmt.Fprintf(errOut, "fleet-screen: %v — screen written to %s\n", ErrOverflow, screenPath)
		return ExitOverflow
	}
	if !renderExists {
		// Nothing was written to the render, so the confirmation must not claim it.
		fmt.Fprintf(out, "appended: %d verdict line(s) — %s (%d lines, %d bytes); no render for this round, %s not written\n",
			wcLineCount(newScreen)-wcLineCount(screen),
			screenPath, wcLineCount(newScreen), len(newScreen), renderPath)
		return 0
	}
	fmt.Fprintf(out, "appended: %d verdict line(s) — %s (%d lines, %d bytes), %s (%d lines, %d bytes)\n",
		wcLineCount(newRender)-wcLineCount(render), renderPath, wcLineCount(newRender), len(newRender),
		screenPath, wcLineCount(newScreen), len(newScreen))
	return 0
}

// runAppendLines appends every non-empty line of a file (the tail's flagged-drive lines) to
// both <round>.render and <round>.screen, so the manager's command names the round id and
// never the render path. It refuses a round that does not exist (either artifact missing) and
// an input with no line to append — never succeeding silently — and prints each line with
// the files it went to, which is the confirmation the manager reads instead of the files.
func runAppendLines(opts options, screenPath, renderPath string, out, errOut io.Writer) int {
	data, err := os.ReadFile(opts.appendLines)
	if err != nil {
		fmt.Fprintf(errOut, "fleet-screen: cannot read %s: %v\n", opts.appendLines, err)
		return ExitFailed
	}
	lines := []string{}
	for _, raw := range strings.Split(string(data), "\n") {
		if line := strings.TrimSpace(raw); line != "" {
			lines = append(lines, line)
		}
	}
	if len(lines) == 0 {
		fmt.Fprintf(errOut, "fleet-screen: no lines to append in %s\n", opts.appendLines)
		return ExitFailed
	}
	render, renderExists, err := readOptional(renderPath)
	if err != nil {
		fmt.Fprintf(errOut, "fleet-screen: cannot read %s: %v\n", renderPath, err)
		return ExitFailed
	}
	screen, screenExists, err := readOptional(screenPath)
	if err != nil {
		fmt.Fprintf(errOut, "fleet-screen: cannot read %s: %v\n", screenPath, err)
		return ExitFailed
	}
	if !renderExists || !screenExists {
		missing := renderPath
		if renderExists {
			missing = screenPath
		}
		fmt.Fprintf(errOut, "fleet-screen: round %s does not exist: %s missing\n", opts.round, missing)
		return ExitFailed
	}
	newScreen, newRender := screen, render
	appendedCount := 0
	for _, line := range lines {
		changed := false
		if !hasLine(newRender, line) {
			newRender = appendLine(newRender, line)
			changed = true
		}
		if !hasLine(newScreen, line) {
			newScreen = appendLine(newScreen, line)
			changed = true
		}
		if changed {
			appendedCount++
			fmt.Fprintf(out, "appended: %s — %s, %s\n", line, renderPath, screenPath)
		} else {
			fmt.Fprintf(out, "already present: %s — %s, %s\n", line, renderPath, screenPath)
		}
	}
	if newRender != render {
		if err := writeFileKeepingMode(renderPath, []byte(newRender)); err != nil {
			fmt.Fprintf(errOut, "fleet-screen: cannot write %s: %v\n", renderPath, err)
			return ExitFailed
		}
	}
	if newScreen != screen {
		if err := writeFileKeepingMode(screenPath, []byte(newScreen)); err != nil {
			fmt.Fprintf(errOut, "fleet-screen: cannot write %s: %v\n", screenPath, err)
			return ExitFailed
		}
	}
	if ScreenOverflow(newScreen) {
		fmt.Fprintf(errOut, "fleet-screen: %v — screen written to %s\n", ErrOverflow, screenPath)
		return ExitOverflow
	}
	fmt.Fprintf(out, "appended: %d line(s) — %s (%d lines, %d bytes), %s (%d lines, %d bytes)\n",
		appendedCount, renderPath, wcLineCount(newRender), len(newRender),
		screenPath, wcLineCount(newScreen), len(newScreen))
	return 0
}

// wcLineCount counts lines the way `wc -l` does: newline count, plus a final unterminated
// line.
func wcLineCount(text string) int {
	if text == "" {
		return 0
	}
	n := strings.Count(text, "\n")
	if !strings.HasSuffix(text, "\n") {
		n++
	}
	return n
}

// loadLedger reads the manager's open-items ledger: an explicit --ledger path, else the
// session's ledger through openitems.Load (which carries the legacy fallback and the
// migration heal). An unreadable ledger reports false so every item renders uncarded.
func loadLedger(opts options, errOut io.Writer, now func() string) ([]LedgerItem, bool) {
	if opts.ledgerPath != "" {
		data, err := os.ReadFile(opts.ledgerPath)
		if err != nil {
			fmt.Fprintf(errOut, "fleet-screen: ledger %s unreadable (%v) — every operator item is reported uncarded\n", opts.ledgerPath, err)
			return nil, false
		}
		parsed, err := DecodeLedger(data)
		if err != nil {
			fmt.Fprintf(errOut, "fleet-screen: ledger %s: %v — every operator item is reported uncarded\n", opts.ledgerPath, err)
			return nil, false
		}
		return parsed.Items, true
	}
	if opts.session == "" {
		return nil, false
	}
	ledger, err := openitems.Load(opts.session, now)
	if err != nil {
		fmt.Fprintf(errOut, "fleet-screen: ledger for session %s unreadable (%v) — every operator item is reported uncarded\n", opts.session, err)
		return nil, false
	}
	raw, err := json.Marshal(ledger["items"])
	if err != nil {
		fmt.Fprintf(errOut, "fleet-screen: ledger for session %s: %v\n", opts.session, err)
		return nil, false
	}
	var items []LedgerItem
	if err := json.Unmarshal(raw, &items); err != nil {
		fmt.Fprintf(errOut, "fleet-screen: ledger for session %s: %v\n", opts.session, err)
		return nil, false
	}
	return items, true
}

// boardIDsFor reads the attention store's open-card list; an unreadable board is reported
// on stderr and every operator item is then rendered uncarded.
func boardIDsFor(base string, errOut io.Writer) map[string]bool {
	ids, err := FetchBoardIDs(base)
	if err != nil {
		fmt.Fprintf(errOut, "fleet-screen: attention board unreadable (%v) — every operator item is reported uncarded\n", err)
		return nil
	}
	return ids
}

// emptyScreenHeader is the minimal screen a round without a row-20 render still prints.
func emptyScreenHeader(round, renderPath string) string {
	return strings.Join([]string{
		fmt.Sprintf("Fleet round %s · render: %s", round, renderPath),
		"changed: (none)",
		"done: (none)",
		"operator: (none)",
	}, "\n") + "\n"
}

// readOptional reads a file and reports whether it existed. Only a missing file is
// "absent"; any other read error is returned so the caller refuses instead of clobbering
// an unreadable file or silently skipping it.
func readOptional(path string) (string, bool, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return "", false, nil
		}
		return "", false, err
	}
	return string(data), true, nil
}

// writeFileKeepingMode writes data atomically with the file's existing mode, or 0o600 when
// the file does not exist yet — the render is created by the delegate's Write tool and its
// mode is preserved on the append.
func writeFileKeepingMode(path string, data []byte) error {
	mode := os.FileMode(0o600)
	if info, err := os.Stat(path); err == nil {
		mode = info.Mode().Perm()
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), ".fleet-screen-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	defer func() { _ = os.Remove(tmpName) }()
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Chmod(mode); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmpName, path)
}
