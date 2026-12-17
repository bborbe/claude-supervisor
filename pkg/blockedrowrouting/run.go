// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package blockedrowrouting

import (
	"context"
	"fmt"
	"io"
	"strings"
)

// usageLine is the argparse usage line the Python printed. The program name is
// the subcommand name, not the retired script's filename.
const usageLine = "usage: blocked-row-routing [-h] --closer CLOSER [--row ROW] --task TASK\n"

// helpText mirrors argparse's `-h` output for this parser.
const helpText = usageLine + "\n" +
	"blocked-row-routing — the routing record for a 🔴 BLOCKED row that names no\n" +
	"owner.\n" +
	"\n" +
	"options:\n" +
	"  -h, --help       show this help message and exit\n" +
	"  --closer CLOSER  the closer's 👤 You: body\n" +
	"  --row ROW        the whole closer message (for ⏰ Ends:)\n" +
	"  --task TASK      the subject's task title\n"

// Run is `blocked-row-routing --closer BODY [--row ROW] --task TITLE`.
func Run(argv []string, out, errOut io.Writer) int {
	return RunContext(context.Background(), argv, out, errOut)
}

// RunContext is Run with an explicit context for the live reads.
func RunContext(ctx context.Context, argv []string, out, errOut io.Writer) int {
	return runWithResolver(ctx, argv, out, errOut, nil)
}

// RunWithResolver is Run with the resolver injected, for tests.
func RunWithResolver(
	ctx context.Context,
	resolver Resolver,
	argv []string,
	out, errOut io.Writer,
) int {
	return runWithResolver(ctx, argv, out, errOut, resolver)
}

// parsedArgs is the argparse surface: --closer, --row, --task, -h.
type parsedArgs struct {
	closer    string
	closerSet bool
	row       string
	rowSet    bool
	task      string
	taskSet   bool
	help      bool
	err       string
	extra     []string
}

// longOptions are the long spellings argparse accepts, including unambiguous
// prefixes (`--clo` → `--closer`, `--t` → `--task`).
var longOptions = []string{"--help", "--closer", "--row", "--task"}

// matchLongOption returns the canonical option name for an exact match or an
// unambiguous prefix, or "" when nothing (or more than one) matches.
func matchLongOption(name string) string {
	if len(name) <= 2 {
		return ""
	}
	found := ""
	for _, option := range longOptions {
		if option == name {
			return option
		}
		if strings.HasPrefix(option, name) {
			if found != "" {
				return ""
			}
			found = option
		}
	}
	return found
}

// parseArgs parses argv the way argparse did: options anywhere, `--` ending
// them, unambiguous long-option prefixes, an explicit argument on a flag
// rejected with argparse's message, and an unknown option or extra positional
// collected as `extra`.
func parseArgs(argv []string) parsedArgs {
	var parsed parsedArgs
	setValue := func(option, value string) {
		switch option {
		case "--closer":
			parsed.closer, parsed.closerSet = value, true
		case "--row":
			parsed.row, parsed.rowSet = value, true
		case "--task":
			parsed.task, parsed.taskSet = value, true
		}
	}
	optionValue := func(index *int, option, inline string, hasInline bool) bool {
		if hasInline {
			setValue(option, inline)
			return true
		}
		if *index+1 >= len(argv) || strings.HasPrefix(argv[*index+1], "-") {
			parsed.err = fmt.Sprintf("argument %s: expected one argument", option)
			return false
		}
		*index++
		setValue(option, argv[*index])
		return true
	}
	for index := 0; index < len(argv); index++ {
		argument := argv[index]
		switch {
		case argument == "--":
			parsed.extra = append(parsed.extra, argv[index+1:]...)
			return parsed
		case argument == "-h":
			parsed.help = true
			return parsed
		case strings.HasPrefix(argument, "-h="):
			parsed.err = "argument -h/--help: ignored explicit argument '" +
				strings.TrimPrefix(argument, "-h=") + "'"
			return parsed
		case strings.HasPrefix(argument, "--"):
			name, value, hasValue := strings.Cut(argument, "=")
			switch matchLongOption(name) {
			case "--help":
				if hasValue {
					parsed.err = "argument -h/--help: ignored explicit argument '" + value + "'"
					return parsed
				}
				parsed.help = true
				return parsed
			case "--closer", "--row", "--task":
				if !optionValue(&index, matchLongOption(name), value, hasValue) {
					return parsed
				}
			default:
				parsed.extra = append(parsed.extra, argument)
			}
		case strings.HasPrefix(argument, "-") && argument != "-":
			parsed.extra = append(parsed.extra, argument)
		default:
			parsed.extra = append(parsed.extra, argument)
		}
	}
	return parsed
}

// runWithResolver is the CLI with the resolver injected, for tests.
func runWithResolver(
	ctx context.Context,
	argv []string,
	out, errOut io.Writer,
	resolver Resolver,
) int {
	usage := func(message string) int {
		fmt.Fprint(errOut, usageLine)
		fmt.Fprintf(errOut, "blocked-row-routing: error: %s\n", message)
		return 2
	}

	parsed := parseArgs(argv)
	if parsed.help {
		fmt.Fprint(out, helpText)
		return 0
	}
	if parsed.err != "" {
		return usage(parsed.err)
	}
	var missing []string
	if !parsed.closerSet {
		missing = append(missing, "--closer")
	}
	if !parsed.taskSet {
		missing = append(missing, "--task")
	}
	if len(missing) > 0 {
		return usage("the following arguments are required: " + strings.Join(missing, ", "))
	}
	if len(parsed.extra) > 0 {
		return usage("unrecognized arguments: " + strings.Join(parsed.extra, " "))
	}

	row := parsed.closer
	if parsed.rowSet {
		row = parsed.row
	}
	record, err := Routing(ctx, parsed.closer, row, parsed.task, resolver)
	if err != nil {
		// An unreadable board is NOT "no routing": silence would look like an owner was
		// found, which is the failure this script exists to end.
		fmt.Fprintf(errOut,
			"blocked-row-routing: %s — routing UNKNOWN, not skipped\n", err.Error())
		return 2
	}

	if record == nil {
		fmt.Fprintln(out, "NO-ROUTE\tthis closer already names an owner")
		return 0
	}
	fmt.Fprintf(out, "ROUTE\t%s\t%s\n", record.Manager, record.Source)
	return 0
}
