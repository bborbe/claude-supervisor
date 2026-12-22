// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package fleetreadingsgate

import (
	"fmt"
	"io"
	"os"
	"regexp"
	"strings"
)

const (
	exitNoChange = 0
	exitChange   = 10
	exitFailed   = 2
)

// progName is argparse's `prog` when the script was run as `python3
// scripts/fleet-readings-gate.py` — the name the usage block prints.
const progName = "fleet-readings-gate.py"

const usageBlock = "usage: " + progName + " [-h] --tasks-dir TASKS_DIR [--vault VAULT]\n" +
	"                              [--session SESSION] [--state STATE]\n" +
	"                              [--plugin-root PLUGIN_ROOT]\n" +
	"                              [--alerts-script ALERTS_SCRIPT] [--save]\n" +
	"                              [--frozen-crossing] [--now NOW]\n"

const helpBody = "\n" +
	"The fleet readings gate — decide whether the readings block would render\n" +
	"differently.\n" +
	"\n" +
	"options:\n" +
	"  -h, --help            show this help message and exit\n" +
	"  --tasks-dir TASKS_DIR\n" +
	"                        the vault's tasks directory\n" +
	"  --vault VAULT         the vault root (default: the tasks dir's parent)\n" +
	"  --session SESSION     the fleet manager's session id; keys the digest store\n" +
	"  --state STATE         the digest store (default: one per --session under\n" +
	"                        $XDG_STATE_HOME/claude-supervisor/fleet-readings)\n" +
	"  --plugin-root PLUGIN_ROOT\n" +
	"  --alerts-script ALERTS_SCRIPT\n" +
	"  --save                record the digest after the verdict\n" +
	"  --frozen-crossing     a row crossed the frozen-file threshold — force CHANGE\n" +
	"  --now NOW             ISO date or timestamp to evaluate against\n"

type cliArgs struct {
	tasksDir     string
	tasksDirSet  bool
	vault        string
	session      string
	state        string
	pluginRoot   string
	alertsScript string
	save         bool
	frozenCross  bool
	now          string
	nowSet       bool
}

type optionSpec struct {
	name       string
	takesValue bool
}

// options is the parser's option table in registration order — the order argparse's
// ambiguous-option message and help list use.
var options = []optionSpec{
	{name: "--help", takesValue: false},
	{name: "--tasks-dir", takesValue: true},
	{name: "--vault", takesValue: true},
	{name: "--session", takesValue: true},
	{name: "--state", takesValue: true},
	{name: "--plugin-root", takesValue: true},
	{name: "--alerts-script", takesValue: true},
	{name: "--save", takesValue: false},
	{name: "--frozen-crossing", takesValue: false},
	{name: "--now", takesValue: true},
}

// parseArgs mirrors the script's argparse surface: long flags (with `=` or a following
// value), unambiguous abbreviations, `-h`/`--help`, and the usage errors argparse
// prints. ok=false means the caller returns code without running the gate.
func parseArgs(argv []string, stdout, stderr io.Writer) (*cliArgs, int, bool) {
	args := &cliArgs{session: os.Getenv("CLAUDE_CODE_SESSION_ID")}
	extras := make([]string, 0)
	for index := 0; index < len(argv); index++ {
		token := argv[index]
		if token == "-h" {
			fmt.Fprint(stdout, usageBlock+helpBody)
			return nil, 0, false
		}
		if token == "--" {
			// argparse's end-of-options marker: this parser declares no positionals, so
			// the marker itself and everything after it land in the unrecognized list.
			extras = append(extras, token)
			extras = append(extras, argv[index+1:]...)
			break
		}
		if !strings.HasPrefix(token, "--") {
			extras = append(extras, token)
			continue
		}
		result := applyLongOption(args, argv, index, token, stdout, stderr)
		if result.exit {
			return nil, result.code, false
		}
		if result.recognized {
			index = result.nextIndex
			continue
		}
		extras = append(extras, token)
	}
	if !args.tasksDirSet {
		return nil, usageError(
			stderr, "the following arguments are required: --tasks-dir",
		), false
	}
	if len(extras) > 0 {
		return nil, usageError(
			stderr, "unrecognized arguments: "+strings.Join(extras, " "),
		), false
	}
	return args, 0, true
}

type parseResult struct {
	nextIndex  int
	code       int
	exit       bool
	recognized bool
}

func applyLongOption(
	args *cliArgs,
	argv []string,
	index int,
	token string,
	stdout, stderr io.Writer,
) parseResult {
	name, value, hasValue := strings.Cut(token, "=")
	matched, ambiguous := matchOption(name)
	if ambiguous != "" {
		return parseResult{code: usageError(stderr, ambiguous), exit: true, recognized: true}
	}
	if matched == "" {
		return parseResult{nextIndex: index}
	}
	spec := specFor(matched)
	if !spec.takesValue {
		return applyFlagOption(args, matched, value, hasValue, stdout, stderr, index)
	}
	if !hasValue {
		if index+1 >= len(argv) || looksLikeOption(argv[index+1]) {
			return parseResult{
				code:       usageError(stderr, fmt.Sprintf("argument %s: expected one argument", matched)),
				exit:       true,
				recognized: true,
			}
		}
		index++
		value = argv[index]
	}
	setValue(args, matched, value)
	return parseResult{nextIndex: index, recognized: true}
}

func applyFlagOption(
	args *cliArgs,
	matched, value string,
	hasValue bool,
	stdout, stderr io.Writer,
	index int,
) parseResult {
	if hasValue {
		return parseResult{
			code: usageError(stderr, fmt.Sprintf(
				"argument %s: ignored explicit argument '%s'", matched, value,
			)),
			exit:       true,
			recognized: true,
		}
	}
	if matched == "--help" {
		fmt.Fprint(stdout, usageBlock+helpBody)
		return parseResult{code: 0, exit: true, recognized: true}
	}
	setFlag(args, matched)
	return parseResult{nextIndex: index, recognized: true}
}

func usageError(stderr io.Writer, message string) int {
	fmt.Fprint(stderr, usageBlock)
	fmt.Fprintf(stderr, "%s: error: %s\n", progName, message)
	return exitFailed
}

func specFor(name string) optionSpec {
	for _, spec := range options {
		if spec.name == name {
			return spec
		}
	}
	return optionSpec{}
}

// matchOption resolves an option name the way argparse does: exact match, else a unique
// prefix; several prefix matches are an ambiguous-option error.
func matchOption(name string) (string, string) {
	exact := ""
	candidates := make([]string, 0)
	for _, spec := range options {
		if spec.name == name {
			exact = spec.name
			break
		}
		if strings.HasPrefix(spec.name, name) {
			candidates = append(candidates, spec.name)
		}
	}
	if exact != "" {
		return exact, ""
	}
	if len(candidates) == 1 {
		return candidates[0], ""
	}
	if len(candidates) > 1 {
		return "", fmt.Sprintf(
			"ambiguous option: %s could match %s", name, strings.Join(candidates, ", "),
		)
	}
	return "", ""
}

// negativeNumber matches argparse's negative-number matcher: a `-`-prefixed numeric
// value is a value, not an option, when no option looks like a negative number.
var negativeNumber = regexp.MustCompile(`^-\d+$|^-\d*\.\d+$`)

func looksLikeOption(token string) bool {
	if token == "" || token == "-" {
		return false
	}
	if !strings.HasPrefix(token, "-") {
		return false
	}
	return !negativeNumber.MatchString(token)
}

func setFlag(args *cliArgs, name string) {
	switch name {
	case "--save":
		args.save = true
	case "--frozen-crossing":
		args.frozenCross = true
	}
}

func setValue(args *cliArgs, name, value string) {
	switch name {
	case "--tasks-dir":
		args.tasksDir = value
		args.tasksDirSet = true
	case "--vault":
		args.vault = value
	case "--session":
		args.session = value
	case "--state":
		args.state = value
	case "--plugin-root":
		args.pluginRoot = value
	case "--alerts-script":
		args.alertsScript = value
	case "--now":
		args.now = value
		args.nowSet = true
	}
}
