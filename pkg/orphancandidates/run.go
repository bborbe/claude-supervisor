// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.
package orphancandidates

import (
	"context"
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"
)

const programName = "orphan-candidates.py"
const usageLine = "usage: orphan-candidates.py [-h] --tasks-dir TASKS_DIR\n" +
	"                            [--fleet-sessions FLEET_SESSIONS]\n" +
	"                            [--max-age-days MAX_AGE_DAYS] [--json]\n"
const helpText = usageLine + "\n" +
	"Enumerate orphan candidates: open work whose owning session is gone. The\n" +
	"reverse index for the fleet sweep. Steps 0-2 run forward (live session ->\n" +
	"task) and structurally cannot see abandoned work: a task whose session died is\n" +
	"invisible because there is no live session to sweep from. This walks the other\n" +
	"direction. A candidate is an `in_progress` task carrying a `claude_session_id`\n" +
	"whose id is not in the live set, and which is neither parked nor stale\n" +
	"backlog. Two filters, applied in order: 1. PARK -- a parked routine and an\n" +
	"orphan are BOTH genuinely dead, so no liveness evidence separates them. The\n" +
	"discriminator has to be task-semantic, and it takes two signals in union: (a)\n" +
	"a future `defer_date` -- scheduled, not abandoned (b) `created_by: recurring-\n" +
	"task-creator` -- the routine class that carries no `defer_date` (`Start Day`,\n" +
	"`Plan Week`, ...) Neither alone suffices: some routines carry no `defer_date`,\n" +
	"and some parked tasks carry no `created_by`. Both fail LOUD if the vault stops\n" +
	"writing them -- tasks read unparked, the set floods, and the check over-\n" +
	"reports. That is the safe direction. 2. RECENCY -- upper bound only. Older\n" +
	"than `--max-age-days` is backlog, not a worker that died mid-flight. There is\n" +
	"deliberately NO lower bound: one used to exist (>=4h) and it excluded the\n" +
	"recently-died orphans this check exists to find, because a session that dies\n" +
	"mid-work leaves a task file that is only minutes stale. Frontmatter only. Task\n" +
	"bodies quote these keys in prose, so a whole-file scan reads a task as parked\n" +
	"on the strength of a sentence *about* parking.\n" +
	"\n" +
	"options:\n" +
	"  -h, --help            show this help message and exit\n" +
	"  --tasks-dir TASKS_DIR\n" +
	"                        directory of task .md files\n" +
	"  --fleet-sessions FLEET_SESSIONS\n" +
	"                        path to fleet-sessions.py (default: the sibling copy)\n" +
	"  --max-age-days MAX_AGE_DAYS\n" +
	"                        drop candidates older than this (default 7; 0\n" +
	"                        disables)\n" +
	"  --json                emit JSON\n"

func Run(argv []string, out, errOut io.Writer) int {
	return RunContext(context.Background(), argv, out, errOut)
}
func RunContext(ctx context.Context, argv []string, out, errOut io.Writer) int {
	return runWithDeps(ctx, argv, out, errOut, DefaultDeps())
}
func RunWithDeps(
	ctx context.Context, argv []string, out, errOut io.Writer, deps Deps,
) int {
	return runWithDeps(ctx, argv, out, errOut, deps)
}

type parsedArgs struct {
	tasksDir      string
	fleetSessions string
	maxAgeDays    int
	jsonOut       bool
	help          bool
	err           string
}

var longOptions = []string{
	"--help", "--tasks-dir", "--fleet-sessions", "--max-age-days", "--json",
}

func matchLongOption(name string) (string, bool) {
	if len(name) <= 2 {
		return "", false
	}
	found := ""
	for _, option := range longOptions {
		if option == name {
			return option, false
		}
		if strings.HasPrefix(option, name) {
			if found != "" {
				return "", true
			}
			found = option
		}
	}
	return found, false
}
func takesValue(option string) bool {
	switch option {
	case "--tasks-dir", "--fleet-sessions", "--max-age-days":
		return true
	}
	return false
}

//nolint:gocognit,gocyclo,funlen // argparse-compatible parser: prefixes, --name=value, typed int and required flag.
func parseArgs(argv []string) parsedArgs {
	parsed := parsedArgs{maxAgeDays: 7}
	var extras []string
	setValue := func(option, value string) bool {
		switch option {
		case "--tasks-dir":
			parsed.tasksDir = value
		case "--fleet-sessions":
			parsed.fleetSessions = value
		case "--max-age-days":
			n, err := strconv.Atoi(value)
			if err != nil {
				parsed.err = fmt.Sprintf("argument --max-age-days: invalid int value: '%s'", value)
				return false
			}
			parsed.maxAgeDays = n
		}
		return true
	}
	optionValue := func(index *int, option, inline string, hasInline bool) bool {
		if hasInline {
			return setValue(option, inline)
		}
		if *index+1 >= len(argv) || strings.HasPrefix(argv[*index+1], "-") {
			parsed.err = fmt.Sprintf("argument %s: expected one argument", option)
			return false
		}
		*index++
		return setValue(option, argv[*index])
	}
	for index := 0; index < len(argv); index++ {
		argument := argv[index]
		switch {
		case argument == "--":
			extras = append(extras, argv[index+1:]...)
			index = len(argv)
		case argument == "-h" || argument == "--help":
			parsed.help = true
		case strings.HasPrefix(argument, "--"):
			name, inline, hasInline := argument, "", false
			if before, after, found := strings.Cut(argument, "="); found {
				name, inline, hasInline = before, after, true
			}
			option, ambiguous := matchLongOption(name)
			if ambiguous {
				parsed.err = fmt.Sprintf("ambiguous option: %s", name)
				return parsed
			}
			if option == "" {
				extras = append(extras, argument)
				continue
			}
			if option == "--help" {
				if hasInline {
					parsed.err = fmt.Sprintf("argument -h/--help: ignored explicit argument '%s'", inline)
					return parsed
				}
				parsed.help = true
				continue
			}
			if option == "--json" {
				if hasInline {
					parsed.err = fmt.Sprintf("argument --json: ignored explicit argument '%s'", inline)
					return parsed
				}
				parsed.jsonOut = true
				continue
			}
			if takesValue(option) {
				if !optionValue(&index, option, inline, hasInline) {
					return parsed
				}
				continue
			}
			extras = append(extras, argument)
		default:
			extras = append(extras, argument)
		}
	}
	if parsed.err != "" || parsed.help {
		return parsed
	}
	if len(extras) > 0 {
		parsed.err = "unrecognized arguments: " + strings.Join(extras, " ")
		return parsed
	}
	if parsed.tasksDir == "" {
		parsed.err = "the following arguments are required: --tasks-dir"
	}
	return parsed
}

// resolveFleetSessions resolves the claude-wrapper binary whose `fleet-sessions` subcommand
// is the Go home of `fleet-sessions.py`. `--fleet-sessions` is kept for CLI parity and, when
// given, names the binary.
func resolveFleetSessions(explicit string) string {
	if explicit != "" {
		return explicit
	}
	if override := os.Getenv("CLAUDE_WRAPPER_BIN"); override != "" {
		return override
	}
	path := expandHome("/opt/homebrew/bin/claude-wrapper")
	//nolint:gosec // path is the installed cask location or the explicit flag.
	if _, err := os.Stat(path); err == nil {
		return path
	}
	return ""
}
func liveIDs(ctx context.Context, runner Runner, wrapper string) (map[string]bool, string, int) {
	if wrapper == "" {
		return nil, "", 0
	}
	rc, stdout, _, err := runner.Run(ctx, []string{wrapper, "fleet-sessions"})
	if err != nil {
		return nil, wrapper, 1
	}
	if rc != 0 {
		return nil, wrapper, rc
	}
	return ParseLiveIDs(stdout), wrapper, 0
}
func pythonFloatRepr(value float64) string {
	if value == float64(int64(value)) {
		return strconv.FormatFloat(value, 'f', 1, 64)
	}
	return strconv.FormatFloat(value, 'f', -1, 64)
}
func marshalCandidates(found []Candidate) string {
	if len(found) == 0 {
		return "[]"
	}
	var b strings.Builder
	b.WriteString("[\n")
	for i, c := range found {
		line := "  {\n" +
			"    \"task\": " + jsonString(c.Task) + ",\n" +
			"    \"session_id\": " + jsonString(c.SessionID) + ",\n" +
			"    \"age_hours\": " + pythonFloatRepr(c.AgeHours) + "\n" +
			"  }"
		if i < len(found)-1 {
			line += ","
		}
		b.WriteString(line)
		b.WriteString("\n")
	}
	b.WriteString("]")
	return b.String()
}
func jsonString(value string) string {
	var b strings.Builder
	b.WriteByte('"')
	for _, r := range value {
		switch r {
		case '"':
			b.WriteString(`\"`)
		case '\\':
			b.WriteString(`\\`)
		case '\n':
			b.WriteString(`\n`)
		case '\r':
			b.WriteString(`\r`)
		case '\t':
			b.WriteString(`\t`)
		default:
			if r < 0x20 {
				fmt.Fprintf(&b, `\u%04x`, r)
			} else if r > 0xFFFF {
				r1 := 0xD800 + ((r - 0x10000) >> 10)
				r2 := 0xDC00 + ((r - 0x10000) & 0x3FF)
				fmt.Fprintf(&b, `\u%04x\u%04x`, r1, r2)
			} else if r > 0x7f {
				fmt.Fprintf(&b, `\u%04x`, r)
			} else {
				b.WriteRune(r)
			}
		}
	}
	b.WriteByte('"')
	return b.String()
}

//nolint:funlen // the CLI body mirrors the Python main's flow.
func runWithDeps(
	ctx context.Context,
	argv []string,
	out, errOut io.Writer,
	deps Deps,
) int {
	args := parseArgs(argv)
	if args.err != "" {
		fmt.Fprint(errOut, usageLine)
		fmt.Fprintf(errOut, "%s: error: %s\n", programName, args.err)
		return 2
	}
	if args.help {
		fmt.Fprint(out, helpText)
		return 0
	}
	info, err := os.Stat(args.tasksDir)
	if err != nil || !info.IsDir() {
		fmt.Fprintf(errOut, "error: not a directory: %s\n", args.tasksDir)
		return 2
	}
	script := resolveFleetSessions(args.fleetSessions)
	live, usedScript, rc := liveIDs(ctx, deps.Runner, script)
	if live == nil {
		if script != "" {
			fmt.Fprintf(errOut, "error: %s exited %d\n", script, rc)
		}
		fmt.Fprintln(out, "⚠️ ORPHAN CHECK FAILED — the result is not clean, it is UNKNOWN.")
		probe := usedScript
		if probe == "" {
			probe = "claude-wrapper not found (fleet-sessions subcommand)"
		}
		fmt.Fprintf(out, "   liveness probe unavailable: %s\n", probe)
		return 2
	}
	now := deps.Now()
	var warnings strings.Builder
	found, err := Candidates(ctx, deps, args.tasksDir, now, args.maxAgeDays, live, &warnings)
	if warnings.Len() > 0 {
		fmt.Fprint(errOut, warnings.String())
	}
	if err != nil {
		fmt.Fprintf(errOut, "error: %v\n", err)
		return 2
	}
	if args.jsonOut {
		rounded := make([]Candidate, len(found))
		for i, c := range found {
			rounded[i] = Candidate{Task: c.Task, SessionID: c.SessionID, AgeHours: Round1(c.AgeHours)}
		}
		fmt.Fprintln(out, marshalCandidates(rounded))
		return 0
	}
	for _, c := range found {
		short := c.SessionID
		if len(short) > 8 {
			short = short[:8]
		}
		fmt.Fprintf(out, "orphan: %s  (%s, %sh)\n", c.Task, short, Format0(c.AgeHours))
	}
	return 0
}
