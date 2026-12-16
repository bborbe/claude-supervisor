// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package escalationmanager

import (
	"bytes"
	"context"
	"encoding/json"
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
	extra    []string
}

// parseArgs parses argv the way argparse did: options anywhere, `--` ending them,
// an unknown option or an extra positional collected as `extra`.
func parseArgs(argv []string) parsedArgs {
	var parsed parsedArgs
	for index := 0; index < len(argv); index++ {
		argument := argv[index]
		switch {
		case argument == "-h" || argument == "--help":
			parsed.help = true
			return parsed
		case argument == "--json":
			parsed.jsonOut = true
		case argument == "--":
			for _, rest := range argv[index+1:] {
				if !parsed.titleSet {
					parsed.title, parsed.titleSet = rest, true
					continue
				}
				parsed.extra = append(parsed.extra, rest)
			}
			return parsed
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
		manager, err := jsonString(result.Manager)
		if err != nil {
			fmt.Fprintf(errOut, "escalation-manager: %v\n", err)
			return 2
		}
		source, err := jsonString(string(result.Source))
		if err != nil {
			fmt.Fprintf(errOut, "escalation-manager: %v\n", err)
			return 2
		}
		// Python's json.dumps({"manager": ..., "source": ...}, sort_keys=True):
		// sorted keys, and the default `", "` / `": "` separators.
		fmt.Fprintf(out, "{\"manager\": %s, \"source\": %s}\n", manager, source)
		return 0
	}

	fmt.Fprintln(out, result.Manager)
	return 0
}

// jsonString encodes one string the way Python's json.dumps does for ASCII input,
// without Go's HTML escaping of `<`, `>` and `&`.
func jsonString(value string) (string, error) {
	var buf bytes.Buffer
	encoder := json.NewEncoder(&buf)
	encoder.SetEscapeHTML(false)
	if err := encoder.Encode(value); err != nil {
		return "", err
	}
	return strings.TrimRight(buf.String(), "\n"), nil
}
