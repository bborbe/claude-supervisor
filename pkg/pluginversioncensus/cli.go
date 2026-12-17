// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pluginversioncensus

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"unicode/utf8"

	"github.com/bborbe/errors"

	"github.com/bborbe/claude-supervisor/pkg"
)

// progName is the script's argv[0] basename as argparse prints it in the usage
// block. It is only ever printed, never executed.
var progName = "plugin-version-census" + ".py"

// usageBlock is argparse's usage block for the script's parser.
var usageBlock = "usage: " + progName + " [-h] [--json] [--reload]\n" +
	"                                [--marketplace MARKETPLACE] [--plugin PLUGIN]\n" +
	"                                [--cache-dir CACHE_DIR]\n" +
	"                                [--installed-json INSTALLED_JSON]\n" +
	"                                [--sessions-json SESSIONS_JSON] [--no-panes]\n"

// args is the parsed command line, mirroring the script's argparse parser.
type args struct {
	asJSON        bool
	reload        bool
	noPanes       bool
	marketplace   string
	plugin        string
	cacheDir      string
	installedJSON string
	sessionsJSON  string
}

// payload is the `--json` document.
type payload struct {
	Installed *string `json:"installed"`
	Rows      []Row   `json:"rows"`
	Lever     *Lever  `json:"lever,omitempty"`
}

// PaneReloader reloads one pane; injectable so tests can exercise the lever
// without a live terminal.
type PaneReloader func(
	ctx context.Context,
	paneID string,
	pid *int,
	cacheDir, marketplace, plugin string,
) LeverResult

// Deps are the injectable effects Run needs.
type Deps struct {
	Joiner pkg.PaneJoiner
	Reload PaneReloader
}

// Run executes the plugin-version-census CLI and returns its exit code.
func Run(ctx context.Context, argv []string, stdout, stderr io.Writer) int {
	return RunWithDeps(ctx, argv, stdout, stderr, Deps{
		Joiner: pkg.NewWeztermPaneJoiner(""),
		Reload: ReloadPane,
	})
}

// RunWithDeps executes the CLI with injected pane resolution and reload.
func RunWithDeps(
	ctx context.Context,
	argv []string,
	stdout, stderr io.Writer,
	deps Deps,
) int {
	parsed, code, handled := parseArgs(argv, stdout, stderr)
	if handled {
		return code
	}
	if parsed.reload && parsed.noPanes {
		fmt.Fprintln(stderr, "--reload needs pane resolution; --no-panes disables it")
		return 2
	}
	if deps.Joiner == nil {
		deps.Joiner = pkg.NewWeztermPaneJoiner("")
	}
	if deps.Reload == nil {
		deps.Reload = ReloadPane
	}
	installed := InstalledVersion(parsed.installedJSON, parsed.plugin, parsed.marketplace)
	sessions, err := readSessions(ctx, parsed)
	if err != nil {
		fmt.Fprintln(stderr, err.Error())
		return 2
	}
	rows := Census(sessions, installed, parsed.cacheDir, parsed.marketplace, parsed.plugin)
	stale := filterState(rows, "stale")
	panesResolved := len(stale) > 0 && !parsed.noPanes
	var panes map[int]string
	if panesResolved {
		panes = resolvePanes(ctx, stale, deps.Joiner, stderr)
		attachPanes(rows, panes)
	}
	var lever *Lever
	if parsed.reload {
		lever = applyLever(ctx, parsed, stale, deps.Reload, stdout)
		rows = Census(sessions, installed, parsed.cacheDir, parsed.marketplace, parsed.plugin)
		if panesResolved {
			attachPanes(rows, panes)
		}
	}
	if parsed.asJSON {
		return writePayload(stdout, stderr, payload{Installed: installed, Rows: rows, Lever: lever})
	}
	fmt.Fprintln(stdout, Render(rows, installed))
	if lever != nil {
		fmt.Fprintf(stdout, "lever: reached %d pane(s)\n", lever.Reached)
	}
	return 0
}

// writePayload prints the JSON document with the script's two-space indent and
// Python's ensure_ascii escaping.
func writePayload(stdout, stderr io.Writer, doc payload) int {
	var buffer bytes.Buffer
	encoder := json.NewEncoder(&buffer)
	encoder.SetIndent("", "  ")
	encoder.SetEscapeHTML(false)
	if err := encoder.Encode(doc); err != nil {
		fmt.Fprintln(stderr, err.Error())
		return 2
	}
	if _, err := stdout.Write(pythonASCIIEscapes(buffer.Bytes())); err != nil {
		fmt.Fprintln(stderr, err.Error())
		return 2
	}
	return 0
}

// pythonASCIIEscapes rewrites non-ASCII runes inside a JSON document as Python
// json.dumps does with its default ensure_ascii=True.
func pythonASCIIEscapes(raw []byte) []byte {
	var out bytes.Buffer
	out.Grow(len(raw))
	for index := 0; index < len(raw); {
		if raw[index] < utf8.RuneSelf {
			out.WriteByte(raw[index])
			index++
			continue
		}
		r, size := utf8.DecodeRune(raw[index:])
		writePythonUnicodeEscape(&out, r)
		index += size
	}
	return out.Bytes()
}

// writePythonUnicodeEscape writes one Python \uXXXX or surrogate pair escape.
func writePythonUnicodeEscape(out *bytes.Buffer, r rune) {
	if r <= 0xFFFF {
		fmt.Fprintf(out, `\u%04x`, r)
		return
	}
	r -= 0x10000
	fmt.Fprintf(out, `\u%04x\u%04x`, 0xD800+(r>>10), 0xDC00+(r&0x3FF))
}

// readSessions reads the live-session records from `--sessions-json` when set,
// otherwise from the Go liveness oracle.
func readSessions(ctx context.Context, parsed args) ([]Session, error) {
	if parsed.sessionsJSON == "" {
		return LiveSessions(ctx)
	}
	raw, err := os.ReadFile(parsed.sessionsJSON)
	if err != nil {
		return nil, errors.Errorf(ctx, "could not read %s: %v", parsed.sessionsJSON, err)
	}
	var probe any
	if err := json.Unmarshal(raw, &probe); err != nil {
		return nil, errors.Errorf(ctx, "could not read %s: %v", parsed.sessionsJSON, err)
	}
	list, ok := probe.([]any)
	if !ok {
		return nil, errors.Errorf(ctx, "%s must hold a list of session records", parsed.sessionsJSON)
	}
	for _, item := range list {
		if _, ok := item.(map[string]any); !ok {
			return nil, errors.Errorf(
				ctx, "%s must hold a list of session records", parsed.sessionsJSON,
			)
		}
	}
	var sessions []Session
	if err := json.Unmarshal(raw, &sessions); err != nil {
		return nil, errors.Errorf(ctx, "could not read %s: %v", parsed.sessionsJSON, err)
	}
	return sessions, nil
}

// resolvePanes resolves the pids to pane ids; a failed read is reported once
// and yields an empty map, never a per-row "no resolvable pane" claim.
func resolvePanes(
	ctx context.Context,
	stale []Row,
	joiner pkg.PaneJoiner,
	stderr io.Writer,
) map[int]string {
	pids := make([]int, 0, len(stale))
	for _, row := range stale {
		if row.PID != nil && *row.PID != 0 {
			pids = append(pids, *row.PID)
		}
	}
	panes, err := joiner.PanesForPIDs(ctx, pids)
	if err != nil {
		fmt.Fprintln(
			stderr,
			"pane read failed (wezterm or ps unreachable) — no jump targets resolved",
		)
		return map[int]string{}
	}
	return panes
}

// attachPanes sets each stale row's pane and jump target from the resolved map.
func attachPanes(rows []Row, panes map[int]string) {
	for index := range rows {
		row := &rows[index]
		if row.State != "stale" {
			continue
		}
		row.PanesResolved = true
		if row.PID == nil {
			continue
		}
		pane, ok := panes[*row.PID]
		if !ok {
			continue
		}
		value := pane
		row.Pane = &value
		jump := "/supervisor:jump " + pane
		row.Jump = &jump
	}
}

// applyLever reloads every stale row that has a pane, prints the per-row
// verdicts for the human report, and returns the lever record.
func applyLever(
	ctx context.Context,
	parsed args,
	stale []Row,
	reload PaneReloader,
	stdout io.Writer,
) *Lever {
	lever := &Lever{Results: make([]LeverResult, 0, len(stale))}
	for _, row := range stale {
		var result LeverResult
		if row.Pane == nil {
			result = LeverResult{SessionID: row.SessionID, OK: false, Why: "no resolvable pane"}
		} else {
			result = reload(
				ctx, *row.Pane, row.PID, parsed.cacheDir, parsed.marketplace, parsed.plugin,
			)
			result.SessionID = row.SessionID
			if result.OK {
				lever.Reached++
			}
		}
		lever.Results = append(lever.Results, result)
	}
	if !parsed.asJSON {
		for index, row := range stale {
			result := lever.Results[index]
			verdict := "not reloaded"
			if result.OK {
				verdict = "reloaded"
			}
			pane := "—"
			if row.Pane != nil {
				pane = *row.Pane
			}
			fmt.Fprintf(
				stdout, "  %s  pane %s  %s  (%s)\n", row.SID8, pane, verdict, result.Why,
			)
		}
	}
	return lever
}

// parseArgs reads the script's flags with argparse's contract: `--flag value`
// and `--flag=value` both accepted; an unknown flag or missing value exits 2
// with the usage block on stderr.
func parseArgs(argv []string, stdout, stderr io.Writer) (args, int, bool) {
	parsed := defaultArgs()
	for index := 0; index < len(argv); index++ {
		token := argv[index]
		if token == "-h" || token == "--help" {
			printHelp(stdout)
			return parsed, 0, true
		}
		if !strings.HasPrefix(token, "--") {
			return parsed, argparseError(stderr, "unrecognized arguments: "+token), true
		}
		name, value, hasValue := strings.Cut(token, "=")
		switch name {
		case "--json":
			parsed.asJSON = true
		case "--reload":
			parsed.reload = true
		case "--no-panes":
			parsed.noPanes = true
		case "--marketplace", "--plugin", "--cache-dir", "--installed-json", "--sessions-json":
			next, ok := flagValue(value, hasValue, argv, &index)
			if !ok {
				return parsed, argparseError(
					stderr, "argument "+name+": expected one argument",
				), true
			}
			assignValue(&parsed, name, next)
		default:
			return parsed, argparseError(stderr, "unrecognized arguments: "+token), true
		}
	}
	return parsed, 0, false
}

// defaultArgs holds the script's defaults.
func defaultArgs() args {
	home := os.Getenv("HOME")
	if home == "" {
		home, _ = os.UserHomeDir()
	}
	claudeDir := filepath.Join(home, ".claude")
	return args{
		marketplace:   DefaultMarketplace,
		plugin:        DefaultPlugin,
		cacheDir:      filepath.Join(claudeDir, "plugins", "cache"),
		installedJSON: filepath.Join(claudeDir, "plugins", "installed_plugins.json"),
	}
}

// flagValue returns a value-taking flag's argument, consuming the next argv
// element when the value was not given inline.
func flagValue(value string, hasValue bool, argv []string, index *int) (string, bool) {
	if hasValue {
		return value, true
	}
	if *index+1 >= len(argv) {
		return "", false
	}
	*index++
	return argv[*index], true
}

// assignValue stores one parsed flag value.
func assignValue(parsed *args, name, value string) {
	switch name {
	case "--marketplace":
		parsed.marketplace = value
	case "--plugin":
		parsed.plugin = value
	case "--cache-dir":
		parsed.cacheDir = value
	case "--installed-json":
		parsed.installedJSON = value
	case "--sessions-json":
		parsed.sessionsJSON = value
	}
}

// argparseError writes the usage block and the error line to stderr and returns
// the argparse exit code 2.
func argparseError(stderr io.Writer, message string) int {
	fmt.Fprintf(stderr, "%s%s: error: %s\n", usageBlock, progName, message)
	return 2
}

// printHelp writes argparse's help to stdout.
func printHelp(stdout io.Writer) {
	fmt.Fprint(stdout, usageBlock)
	fmt.Fprint(stdout, "\nWhich supervisor plugin version is each live session serving?\n\noptions:\n")
	fmt.Fprint(stdout, "  -h, --help            show this help message and exit\n")
	fmt.Fprint(stdout, "  --json                emit the rows as JSON\n")
	fmt.Fprint(stdout, "  --reload              type /reload-plugins into every stale session's pane\n")
	fmt.Fprint(stdout, "  --marketplace MARKETPLACE\n")
	fmt.Fprint(stdout, "  --plugin PLUGIN\n")
	fmt.Fprint(stdout, "  --cache-dir CACHE_DIR\n")
	fmt.Fprint(stdout, "  --installed-json INSTALLED_JSON\n")
	fmt.Fprint(stdout, "  --sessions-json SESSIONS_JSON\n")
	fmt.Fprint(stdout, "  --no-panes            skip pane resolution (no jump targets)\n")
}
