// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package escalationmanager

import (
	"context"
	"fmt"
	"io"
	"strings"
)

// usageLine is the argparse usage line the Python printed. The program name is the
// subcommand name, not the retired script's filename.
const usageLine = "usage: escalation-manager [-h] [--json] task_title\n"

// helpText mirrors argparse's `-h` output for this parser.
const helpText = usageLine + "\n" +
	"escalation-manager — the manager that owns one task, for a blocked `ESCALATION` row.\n" +
	"\n" +
	"positional arguments:\n" +
	"  task_title\n" +
	"\n" +
	"options:\n" +
	"  -h, --help  show this help message and exit\n" +
	"  --json      emit {manager, source}\n"

// Run is `escalation-manager [--json] task_title`.
func Run(argv []string, out, errOut io.Writer) int {
	return RunContext(context.Background(), argv, out, errOut)
}

// RunContext is Run with an explicit context for the live reads.
func RunContext(ctx context.Context, argv []string, out, errOut io.Writer) int {
	return runWithInputs(ctx, argv, out, errOut, DefaultInputs(ctx))
}

// RunWithInputs is Run with the resolution inputs injected, for tests.
func RunWithInputs(
	ctx context.Context,
	inputs Inputs,
	argv []string,
	out, errOut io.Writer,
) int {
	return runWithInputs(ctx, argv, out, errOut, inputs)
}

// parsedArgs is the argparse surface: one positional task title, `--json`, `-h`.
type parsedArgs struct {
	title    string
	titleSet bool
	jsonOut  bool
	help     bool
	err      string
	extra    []string
}

// longOptions are the long spellings argparse accepts, including unambiguous
// prefixes (`--js` → `--json`, `--he` → `--help`).
var longOptions = []string{"--help", "--json"}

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

// parseArgs parses argv the way argparse did: options anywhere, `--` ending them,
// unambiguous long-option prefixes, an explicit argument on a flag rejected with
// argparse's message, and an unknown option or extra positional collected as `extra`.
func parseArgs(argv []string) parsedArgs {
	var parsed parsedArgs
	for index := 0; index < len(argv); index++ {
		argument := argv[index]
		switch {
		case argument == "--":
			for _, rest := range argv[index+1:] {
				if !parsed.titleSet {
					parsed.title, parsed.titleSet = rest, true
					continue
				}
				parsed.extra = append(parsed.extra, rest)
			}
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
			case "--json":
				if hasValue {
					parsed.err = "argument --json: ignored explicit argument '" + value + "'"
					return parsed
				}
				parsed.jsonOut = true
			default:
				parsed.extra = append(parsed.extra, argument)
			}
		case strings.HasPrefix(argument, "-") && argument != "-":
			parsed.extra = append(parsed.extra, argument)
		default:
			if !parsed.titleSet {
				parsed.title, parsed.titleSet = argument, true
				continue
			}
			parsed.extra = append(parsed.extra, argument)
		}
	}
	return parsed
}

// runWithInputs is the CLI with the resolution inputs injected, for tests.
func runWithInputs(
	ctx context.Context,
	argv []string,
	out, errOut io.Writer,
	inputs Inputs,
) int {
	usage := func(message string) int {
		fmt.Fprint(errOut, usageLine)
		fmt.Fprintf(errOut, "escalation-manager: error: %s\n", message)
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
	if !parsed.titleSet {
		return usage("the following arguments are required: task_title")
	}
	if len(parsed.extra) > 0 {
		return usage("unrecognized arguments: " + strings.Join(parsed.extra, " "))
	}

	result, err := Resolve(ctx, inputs, parsed.title)
	if err != nil {
		fmt.Fprintf(errOut,
			"escalation-manager: %s — the manager is UNKNOWN, not `fleet`\n", err.Error())
		return 2
	}

	if parsed.jsonOut {
		// Python's json.dumps({"manager": ..., "source": ...}, sort_keys=True):
		// sorted keys, the default `", "` / `": "` separators, and ensure_ascii.
		fmt.Fprintf(out, "{\"manager\": %s, \"source\": %s}\n",
			jsonString(result.Manager), jsonString(string(result.Source)))
		return 0
	}

	fmt.Fprintln(out, result.Manager)
	return 0
}

// jsonString encodes one string exactly as Python's json.dumps does with its
// default ensure_ascii=True: `"` and `\` escaped, control characters and DEL as
// `\uXXXX`, non-ASCII as `\uXXXX` (surrogate pair above U+FFFF), `<`/`>`/`&` left
// alone. Go's json.Marshal differs on the last two (UTF-8 output, HTML escaping).
func jsonString(value string) string {
	var builder strings.Builder
	builder.WriteByte('"')
	for _, r := range value {
		switch r {
		case '"':
			builder.WriteString(`\"`)
		case '\\':
			builder.WriteString(`\\`)
		case '\b':
			builder.WriteString(`\b`)
		case '\f':
			builder.WriteString(`\f`)
		case '\n':
			builder.WriteString(`\n`)
		case '\r':
			builder.WriteString(`\r`)
		case '\t':
			builder.WriteString(`\t`)
		default:
			switch {
			case r < 0x20 || r == 0x7f:
				fmt.Fprintf(&builder, `\u%04x`, r)
			case r < 0x80:
				builder.WriteRune(r)
			case r <= 0xFFFF:
				fmt.Fprintf(&builder, `\u%04x`, r)
			default:
				r -= 0x10000
				fmt.Fprintf(&builder, `\u%04x\u%04x`,
					0xD800+(r>>10), 0xDC00+(r&0x3FF))
			}
		}
	}
	builder.WriteByte('"')
	return builder.String()
}
