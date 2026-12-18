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
	"unicode"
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
		// attachPanes writes into rows, so the pre-attach copy would keep every
		// Pane nil and make the reload lever a no-op; re-filter after attaching.
		stale = filterState(rows, "stale")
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

// marshalNoEscape encodes one JSON value without Go's HTML escaping of <, >
// and &, matching Python's json.dumps output.
func marshalNoEscape(value any) ([]byte, error) {
	var buffer bytes.Buffer
	encoder := json.NewEncoder(&buffer)
	encoder.SetEscapeHTML(false)
	if err := encoder.Encode(value); err != nil {
		return nil, err
	}
	return bytes.TrimRight(buffer.Bytes(), "\n"), nil
}

// pythonRepr renders a string the way Python's repr() does inside argparse's
// error messages.
func pythonRepr(value string) string {
	quote := byte('\'')
	if strings.ContainsRune(value, '\'') && !strings.ContainsRune(value, '"') {
		quote = '"'
	}
	var out strings.Builder
	out.WriteByte(quote)
	for _, r := range value {
		switch {
		case r == '\\':
			out.WriteString(`\\`)
		case r == rune(quote):
			out.WriteByte('\\')
			out.WriteRune(r)
		case r == '\n':
			out.WriteString(`\n`)
		case r == '\r':
			out.WriteString(`\r`)
		case r == '\t':
			out.WriteString(`\t`)
		case r < 0x20 || r == 0x7f:
			fmt.Fprintf(&out, `\x%02x`, r)
		case r > 0x7f && !unicode.IsPrint(r):
			if r <= 0xffff {
				fmt.Fprintf(&out, `\u%04x`, r)
			} else {
				fmt.Fprintf(&out, `\U%08x`, r)
			}
		default:
			out.WriteRune(r)
		}
	}
	out.WriteByte(quote)
	return out.String()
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
			if result.Pane == nil {
				pane := *row.Pane
				result.Pane = &pane
			}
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

// longOption is one long option argparse accepts.
type longOption struct {
	name       string
	takesValue bool
}

// longOptions lists the script's long options for exact and abbreviation
// matching, in the order argparse's parser declares them.
var longOptions = []longOption{
	{"--help", false},
	{"--json", false},
	{"--reload", false},
	{"--marketplace", true},
	{"--plugin", true},
	{"--cache-dir", true},
	{"--installed-json", true},
	{"--sessions-json", true},
	{"--no-panes", false},
}

// resolveLong matches name against the long options the way argparse does:
// an exact match, or a unique prefix abbreviation.
func resolveLong(name string) (longOption, bool, bool) {
	for _, option := range longOptions {
		if option.name == name {
			return option, true, false
		}
	}
	matched := make([]longOption, 0)
	for _, option := range longOptions {
		if strings.HasPrefix(option.name, name) {
			matched = append(matched, option)
		}
	}
	if len(matched) == 1 {
		return matched[0], true, false
	}
	return longOption{}, false, len(matched) > 1
}

// parseArgs reads the script's flags with argparse's contract: `--flag value`
// and `--flag=value` both accepted, unique prefixes abbreviated, unknown tokens
// collected and reported together; a parse error exits 2 with the usage block
// on stderr.
func parseArgs(argv []string, stdout, stderr io.Writer) (args, int, bool) {
	parsed := defaultArgs()
	var extras []string
	for index := 0; index < len(argv); index++ {
		token := argv[index]
		if token == "-h" {
			printHelp(stdout)
			return parsed, 0, true
		}
		if token == "--" {
			extras = append(extras, argv[index:]...)
			break
		}
		if !strings.HasPrefix(token, "--") {
			extras = append(extras, token)
			continue
		}
		name, value, hasValue := strings.Cut(token, "=")
		option, ok, ambiguous := resolveLong(name)
		if ambiguous {
			return parsed, argparseError(stderr, "ambiguous option: "+name), true
		}
		if !ok {
			extras = append(extras, token)
			continue
		}
		if option.name == "--help" {
			printHelp(stdout)
			return parsed, 0, true
		}
		if !option.takesValue {
			if hasValue {
				return parsed, argparseError(
					stderr,
					"argument "+option.name+": ignored explicit argument "+pythonRepr(value),
				), true
			}
			assignBool(&parsed, option.name)
			continue
		}
		if hasValue {
			assignValue(&parsed, option.name, value)
			continue
		}
		next, ok := flagValue(argv, &index)
		if !ok {
			return parsed, argparseError(
				stderr, "argument "+option.name+": expected one argument",
			), true
		}
		assignValue(&parsed, option.name, next)
	}
	if len(extras) > 0 {
		return parsed, argparseError(stderr, "unrecognized arguments: "+strings.Join(extras, " ")), true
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

// flagValue consumes the next argv element for a value-taking flag. A token
// that looks like an option is refused, as argparse does — except "-" and a
// negative number, which argparse accepts as values.
func flagValue(argv []string, index *int) (string, bool) {
	if *index+1 >= len(argv) {
		return "", false
	}
	next := argv[*index+1]
	if looksLikeOption(next) {
		return "", false
	}
	*index++
	return next, true
}

// looksLikeOption reports whether argparse would read token as an option
// rather than a flag value.
func looksLikeOption(token string) bool {
	if token == "" || token == "-" || !strings.HasPrefix(token, "-") {
		return false
	}
	return !isNegativeNumber(token)
}

// isNegativeNumber reports whether token is a negative number argparse would
// accept as a value.
func isNegativeNumber(token string) bool {
	if len(token) < 2 || token[0] != '-' || token[1] == '-' {
		return false
	}
	for _, r := range token[1:] {
		if (r < '0' || r > '9') && r != '.' {
			return false
		}
	}
	return true
}

// assignBool stores one parsed boolean flag.
func assignBool(parsed *args, name string) {
	switch name {
	case "--json":
		parsed.asJSON = true
	case "--reload":
		parsed.reload = true
	case "--no-panes":
		parsed.noPanes = true
	}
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

// printHelp writes argparse's help to stdout, byte-for-byte as the Python's
// parser renders it.
func printHelp(stdout io.Writer) {
	fmt.Fprint(stdout, usageBlock)
	fmt.Fprint(stdout, "\nWhich supervisor plugin version is each live session serving?\n\noptions:\n")
	fmt.Fprint(stdout, "  -h, --help            show this help message and exit\n")
	fmt.Fprint(stdout, "  --json                emit the rows as JSON\n")
	fmt.Fprint(stdout, "  --reload              THE LEVER: type /reload-plugins into every stale\n")
	fmt.Fprint(stdout, "                        session's pane, then re-read\n")
	fmt.Fprint(stdout, "  --marketplace MARKETPLACE\n")
	fmt.Fprint(stdout, "  --plugin PLUGIN\n")
	fmt.Fprint(stdout, "  --cache-dir CACHE_DIR\n")
	fmt.Fprint(stdout, "  --installed-json INSTALLED_JSON\n")
	fmt.Fprint(stdout, "  --sessions-json SESSIONS_JSON\n")
	fmt.Fprint(stdout, "                        read the live-session records from this file instead\n")
	fmt.Fprint(stdout, "                        of liveness-oracle"+".py\n")
	fmt.Fprint(stdout, "  --no-panes            skip pane resolution (no jump targets)\n")
}
