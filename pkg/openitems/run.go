// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package openitems

import (
	"context"
	"fmt"
	"io"
	"os"
	"regexp"
	"strings"
)

const progName = "open-items"

var negativeNumberRE = regexp.MustCompile(`^-\d+$|^-\d*\.\d+$`)

// looksLikeOption mirrors argparse's _parse_optional token test.
func looksLikeOption(token string) bool {
	if strings.Contains(token, " ") {
		return false
	}
	return len(token) > 1 && strings.HasPrefix(token, "-") && token != "-" && !negativeNumberRE.MatchString(token)
}

const globalUsage = "usage: open-items [-h] [--session SESSION] [--tasks-dir TASKS_DIR]\n" +
	"                     {add,set,answer,note,withdraw,close,list,classify,options,card-sync,card-answer} ...\n"

var subUsage = map[string]string{
	"add": "usage: open-items add [-h] --kind {asked-of-me,asked-of-you,pushed}\n" +
		"                         --text TEXT [--task TASK] [--resolves-on RESOLVES_ON]\n" +
		"                         [--held-in-pane HELD_IN_PANE] [--option OPTION]\n" +
		"                         [--recommend RECOMMEND]\n",
	"set":      "usage: open-items set [-h] --id ID --task TASK [--resolves-on RESOLVES_ON]\n",
	"answer":   "usage: open-items answer [-h] --id ID --answer ANSWER\n",
	"note":     "usage: open-items note [-h] --id ID --text TEXT\n",
	"withdraw": "usage: open-items withdraw [-h] --id ID --reason REASON\n",
	"close":    "usage: open-items close [-h] --id ID --evidence EVIDENCE\n",
	"list": "usage: open-items list [-h] [--state {all,open,closed}] [--include-closed]\n" +
		"                          [--format {text,json}]\n",
	"classify": "usage: open-items classify [-h] [--state {all,open,closed}]\n" +
		"                              [--include-closed] [--format {text,json}]\n",
	"options": "usage: open-items options [-h] --id ID --option OPTION\n" +
		"                             [--recommend RECOMMEND]\n",
	"card-sync":   "usage: open-items card-sync [-h]\n",
	"card-answer": "usage: open-items card-answer [-h] --item-id ITEM_ID --text TEXT\n",
}

var knownSubcommands = []string{
	"add", "set", "answer", "note", "withdraw", "close", "list", "classify",
	"options", "card-sync", "card-answer",
}

// Run is `claude-wrapper open-items <subcommand> …`.
func Run(ctx context.Context, argv []string, out, errOut io.Writer) int {
	globals, code, ok := parseGlobal(argv, out, errOut)
	if !ok {
		return code
	}
	globals.ctx = ctx
	switch globals.cmd {
	case "add":
		return runAdd(globals, out, errOut)
	case "set":
		return runSet(globals, out, errOut)
	case "answer":
		return runAnswer(globals, out, errOut)
	case "note":
		return runNote(globals, out, errOut)
	case "withdraw":
		return runWithdraw(globals, out, errOut)
	case "close":
		return runClose(globals, out, errOut)
	case "list":
		return runList(globals, out, errOut)
	case "classify":
		return runClassify(globals, out, errOut)
	case "options":
		return runOptions(globals, out, errOut)
	case "card-sync":
		return runCardSync(globals, out, errOut)
	case "card-answer":
		return runCardAnswer(globals, out, errOut)
	}
	return usageError(errOut, globalUsage, progName,
		fmt.Sprintf("argument cmd: invalid choice: '%s'", globals.cmd))
}

type globalArgs struct {
	ctx      context.Context
	session  *string
	tasksDir []string
	cmd      string
	rest     []string
}

// parseGlobal parses the global flags before the subcommand.
func parseGlobal(argv []string, out, errOut io.Writer) (globalArgs, int, bool) {
	result := globalArgs{}
	index := 0
	for index < len(argv) {
		argument := argv[index]
		if argument == "--" {
			index++
			if index >= len(argv) {
				return result, usageError(errOut, globalUsage, progName,
					"the following arguments are required: cmd"), false
			}
			argument = argv[index]
			if !containsString(knownSubcommands, argument) {
				return result, usageError(errOut, globalUsage, progName,
					fmt.Sprintf("argument cmd: invalid choice: '%s' (choose from %s)",
						argument, quotedChoices(knownSubcommands))), false
			}
			result.cmd = argument
			result.rest = argv[index+1:]
			return result, 0, true
		}
		if argument == "-h" || argument == "--help" {
			fmt.Fprint(out, globalUsage)
			return result, 0, false
		}
		if strings.HasPrefix(argument, "--") {
			name, value, hasValue := strings.Cut(argument, "=")
			matched, ambiguous := matchLong(name, []string{"--help", "--session", "--tasks-dir"})
			if ambiguous {
				return result, usageError(errOut, globalUsage, progName,
					"ambiguous option: "+name), false
			}
			switch matched {
			case "--help":
				if hasValue {
					return result, usageError(errOut, globalUsage, progName,
						"argument -h/--help: ignored explicit argument '"+value+"'"), false
				}
				fmt.Fprint(out, globalUsage)
				return result, 0, false
			case "--session":
				if !hasValue {
					index++
					if index >= len(argv) || looksLikeOption(argv[index]) {
						return result, usageError(errOut, globalUsage, progName,
							"argument --session: expected one argument"), false
					}
					value = argv[index]
				}
				session := value
				result.session = &session
			case "--tasks-dir":
				if !hasValue {
					index++
					if index >= len(argv) || looksLikeOption(argv[index]) {
						return result, usageError(errOut, globalUsage, progName,
							"argument --tasks-dir: expected one argument"), false
					}
					value = argv[index]
				}
				result.tasksDir = append(result.tasksDir, value)
			default:
				return result, usageError(errOut, globalUsage, progName,
					"unrecognized arguments: "+argument), false
			}
			index++
			continue
		}
		if strings.HasPrefix(argument, "-") && argument != "-" {
			return result, usageError(errOut, globalUsage, progName,
				"unrecognized arguments: "+argument), false
		}
		if !containsString(knownSubcommands, argument) {
			return result, usageError(errOut, globalUsage, progName,
				fmt.Sprintf("argument cmd: invalid choice: '%s' (choose from %s)",
					argument, quotedChoices(knownSubcommands))), false
		}
		result.cmd = argument
		result.rest = argv[index+1:]
		return result, 0, true
	}
	return result, usageError(errOut, globalUsage, progName,
		"the following arguments are required: cmd"), false
}

func usageError(errOut io.Writer, usage, prog, message string) int {
	fmt.Fprint(errOut, usage)
	fmt.Fprintf(errOut, "%s: error: %s\n", prog, message)
	return 2
}

func containsString(values []string, want string) bool {
	for _, value := range values {
		if value == want {
			return true
		}
	}
	return false
}

func quotedChoices(values []string) string {
	quoted := make([]string, len(values))
	for index, value := range values {
		quoted[index] = "'" + value + "'"
	}
	return strings.Join(quoted, ", ")
}

// matchLong matches an exact long option or an unambiguous prefix.
func matchLong(name string, options []string) (string, bool) {
	found := ""
	for _, option := range options {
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

const (
	optionValue = iota
	optionAppend
	optionFlag
)

type optionSpec struct {
	name     string
	kind     int
	required bool
	choices  []string
}

type parsedFlags struct {
	values  map[string]string
	lists   map[string][]string
	flags   map[string]bool
	present map[string]bool
}

func newParsedFlags() *parsedFlags {
	return &parsedFlags{
		values:  map[string]string{},
		lists:   map[string][]string{},
		flags:   map[string]bool{},
		present: map[string]bool{},
	}
}

func (p *parsedFlags) str(name string) string {
	return p.values[name]
}

func (p *parsedFlags) ptr(name string) *string {
	if !p.present[name] {
		return nil
	}
	value := p.values[name]
	return &value
}

func (p *parsedFlags) list(name string) []string {
	return p.lists[name]
}

func (p *parsedFlags) flag(name string) bool {
	return p.flags[name]
}

// parseSub parses one subcommand's argv.
func parseSub(
	sub string,
	argv []string,
	specs []optionSpec,
	out, errOut io.Writer,
) (*parsedFlags, int, bool) {
	usage := subUsage[sub]
	subProg := progName + " " + sub
	names := []string{"--help"}
	for _, spec := range specs {
		names = append(names, spec.name)
	}
	specByName := map[string]optionSpec{}
	for _, spec := range specs {
		specByName[spec.name] = spec
	}
	result := newParsedFlags()
	extras := []string{}
	index := 0
	for index < len(argv) {
		argument := argv[index]
		if argument == "--" {
			extras = append(extras, argv[index+1:]...)
			break
		}
		if done, code, ok := parseSubHelp(argument, out, errOut, usage, subProg); done {
			return result, code, ok
		}
		if strings.HasPrefix(argument, "--") {
			next, handled, done, code, ok := applySubLong(
				argument, argv, index, names, specByName, result, out, errOut, usage, subProg)
			if done {
				return result, code, ok
			}
			if handled {
				index = next
				continue
			}
			extras = append(extras, argument)
			index++
			continue
		}
		extras = append(extras, argument)
		index++
	}
	return finishSubParse(result, extras, specs, errOut, usage, subProg)
}

func parseSubHelp(argument string, out, errOut io.Writer, usage, subProg string) (bool, int, bool) {
	if argument == "-h" || argument == "--help" {
		fmt.Fprint(out, usage)
		return true, 0, false
	}
	if strings.HasPrefix(argument, "-h=") {
		return true, usageError(errOut, usage, subProg,
			"argument -h/--help: ignored explicit argument '"+
				strings.TrimPrefix(argument, "-h=")+"'"), false
	}
	return false, 0, false
}

func applySubLong(
	argument string,
	argv []string,
	index int,
	names []string,
	specByName map[string]optionSpec,
	result *parsedFlags,
	out, errOut io.Writer,
	usage, subProg string,
) (int, bool, bool, int, bool) {
	name, value, hasValue := strings.Cut(argument, "=")
	matched, ambiguous := matchLong(name, names)
	if ambiguous {
		return index, true, true, usageError(errOut, usage, subProg,
			"ambiguous option: "+name), false
	}
	if matched == "--help" {
		if hasValue {
			return index, true, true, usageError(errOut, usage, subProg,
				"argument -h/--help: ignored explicit argument '"+value+"'"), false
		}
		fmt.Fprint(out, usage)
		return index, true, true, 0, false
	}
	spec, found := specByName[matched]
	if !found {
		return index, false, false, 0, false
	}
	next, code, ok := applySubSpec(spec, value, hasValue, argv, index, result, errOut, usage, subProg)
	if !ok {
		return next, true, true, code, false
	}
	return next, true, false, 0, true
}

func applySubSpec(
	spec optionSpec,
	value string,
	hasValue bool,
	argv []string,
	index int,
	result *parsedFlags,
	errOut io.Writer,
	usage, subProg string,
) (int, int, bool) {
	if spec.kind == optionFlag {
		if hasValue {
			return index, usageError(errOut, usage, subProg,
				fmt.Sprintf("argument %s: ignored explicit argument '%s'",
					spec.name, value)), false
		}
		result.flags[spec.name] = true
		result.present[spec.name] = true
		return index + 1, 0, true
	}
	if !hasValue {
		index++
		if index >= len(argv) || looksLikeOption(argv[index]) {
			return index, usageError(errOut, usage, subProg,
				fmt.Sprintf("argument %s: expected one argument", spec.name)), false
		}
		value = argv[index]
	}
	if len(spec.choices) > 0 && !containsString(spec.choices, value) {
		return index, usageError(errOut, usage, subProg,
			fmt.Sprintf("argument %s: invalid choice: '%s' (choose from %s)",
				spec.name, value, quotedChoices(spec.choices))), false
	}
	result.present[spec.name] = true
	if spec.kind == optionAppend {
		result.lists[spec.name] = append(result.lists[spec.name], value)
	} else {
		result.values[spec.name] = value
	}
	return index + 1, 0, true
}

func finishSubParse(
	result *parsedFlags,
	extras []string,
	specs []optionSpec,
	errOut io.Writer,
	usage, subProg string,
) (*parsedFlags, int, bool) {
	if len(extras) > 0 {
		return result, usageError(errOut, globalUsage, progName,
			"unrecognized arguments: "+strings.Join(extras, " ")), false
	}
	missing := []string{}
	for _, spec := range specs {
		if spec.required && !result.present[spec.name] {
			missing = append(missing, spec.name)
		}
	}
	if len(missing) > 0 {
		return result, usageError(errOut, usage, subProg,
			"the following arguments are required: "+strings.Join(missing, ", ")), false
	}
	return result, 0, true
}

func sessionID(globals globalArgs, errOut io.Writer) (string, int, bool) {
	sid := ""
	if globals.session != nil {
		sid = *globals.session
	}
	if sid == "" {
		sid = os.Getenv("CLAUDE_CODE_SESSION_ID")
	}
	if sid == "" {
		sid = os.Getenv("CLAUDE_SESSION_ID")
	}
	if sid == "" {
		fmt.Fprintln(errOut,
			"error: no session id. Pass --session <your-session-id>.\n"+
				"note: Claude Code exports the session id as CLAUDE_CODE_SESSION_ID, so this\n"+
				"      default fires for any Bash a session runs. CLAUDE_SESSION_ID is kept as a\n"+
				"      fallback for callers written against the old name. Both are empty in a\n"+
				"      spawned child, which is deliberately stripped of them — there, pass --session\n"+
				"      explicitly from the session's own transcript path\n"+
				"      ~/.claude/projects/<project>/<session-id>.jsonl. Never guess it from the\n"+
				"      newest file in ~/.claude/state/context/: a wrong id silently splits the\n"+
				"      ledger in two and both halves look healthy.")
		return "", 1, false
	}
	return sid, 0, true
}
