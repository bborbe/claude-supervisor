// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package collisioncandidates

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"strings"

	"github.com/bborbe/errors"
)

const programName = "collision-candidates"

const usageLine = "usage: collision-candidates [-h] [--stdin] [--task NAME=PATH] [--json]\n"

const helpText = usageLine + "\n" +
	"Enumerate collision candidates: session pairs whose task bodies name the same\n" +
	"artifact. A pair is a candidate only when both task bodies name the same\n" +
	"`repo:`/`owner/repo` and the same PR number on that repo, or the same\n" +
	"Deployment/StatefulSet/topic/queue being mutated; a shared subject alone\n" +
	"(same repo with different PRs, shared parent goal, overlapping name tokens)\n" +
	"yields no row.\n" +
	"\n" +
	"options:\n" +
	"  -h, --help        show this help message and exit\n" +
	"  --stdin           read <name>\\t<path> lines from stdin\n" +
	"  --task NAME=PATH  a session name and its resolved task file\n" +
	"  --json            emit JSON\n"

const unknownLine = "⚠️ COLLISION CHECK FAILED — the result is not clean, it is UNKNOWN."

type parsedArgs struct {
	stdin   bool
	jsonOut bool
	tasks   []string
	help    bool
	err     string
	extra   []string
}

// longOptions are the long spellings argparse accepts, including unambiguous
// prefixes (`--std` → `--stdin`).
var longOptions = []string{"--help", "--stdin", "--task", "--json"}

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
// them, unambiguous long-option prefixes, and an unknown option or positional
// collected as `extra`.
func parseArgs(argv []string) parsedArgs {
	var parsed parsedArgs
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
			case "--stdin":
				if hasValue {
					parsed.err = "argument --stdin: ignored explicit argument '" + value + "'"
					return parsed
				}
				parsed.stdin = true
			case "--json":
				if hasValue {
					parsed.err = "argument --json: ignored explicit argument '" + value + "'"
					return parsed
				}
				parsed.jsonOut = true
			case "--task":
				if hasValue {
					parsed.tasks = append(parsed.tasks, value)
					continue
				}
				if index+1 >= len(argv) || strings.HasPrefix(argv[index+1], "-") {
					parsed.err = "argument --task: expected one argument"
					return parsed
				}
				index++
				parsed.tasks = append(parsed.tasks, argv[index])
			default:
				parsed.extra = append(parsed.extra, argument)
			}
		default:
			parsed.extra = append(parsed.extra, argument)
		}
	}
	return parsed
}

// Run is `collision-candidates [--stdin] [--task NAME=PATH]... [--json]`.
func Run(argv []string, stdin io.Reader, out, errOut io.Writer) int {
	return RunContext(context.Background(), argv, stdin, out, errOut)
}

// RunContext is Run with an explicit context for the file reads.
func RunContext(ctx context.Context, argv []string, stdin io.Reader, out, errOut io.Writer) int {
	usageError := func(message string) int {
		fmt.Fprintln(out, unknownLine)
		fmt.Fprint(errOut, usageLine)
		fmt.Fprintf(errOut, "%s: error: %s\n", programName, message)
		return 2
	}
	parsed := parseArgs(argv)
	if parsed.help {
		fmt.Fprint(out, helpText)
		return 0
	}
	if parsed.err != "" {
		return usageError(parsed.err)
	}
	if len(parsed.extra) > 0 {
		return usageError("unrecognized arguments: " + strings.Join(parsed.extra, " "))
	}
	fail := func(err error) int {
		fmt.Fprintln(out, unknownLine)
		fmt.Fprintf(errOut, "   %v\n", err)
		return 2
	}
	sessions, err := readFlags(ctx, parsed.tasks)
	if err != nil {
		return fail(err)
	}
	if parsed.stdin {
		fromStdin, readErr := readStdin(ctx, stdin)
		if readErr != nil {
			return fail(readErr)
		}
		sessions = append(sessions, fromStdin...)
	}
	found, err := FindCandidates(ctx, sessions)
	if err != nil {
		return fail(err)
	}
	if parsed.jsonOut {
		encoded, marshalErr := json.MarshalIndent(found, "", "  ")
		if marshalErr != nil {
			return fail(marshalErr)
		}
		fmt.Fprintln(out, string(encoded))
		return 0
	}
	for _, candidate := range found {
		fmt.Fprintf(out, "%s ↔ %s · %s\n",
			candidate.A, candidate.B, strings.Join(candidate.Artifacts, ", "))
	}
	return 0
}

func readStdin(ctx context.Context, stdin io.Reader) ([]Session, error) {
	sessions := []Session{}
	scanner := bufio.NewScanner(stdin)
	scanner.Buffer(make([]byte, 0, 64*1024), 1024*1024)
	for scanner.Scan() {
		line := strings.TrimSuffix(scanner.Text(), "\r")
		if strings.TrimSpace(line) == "" {
			continue
		}
		if !strings.Contains(line, "\t") {
			return nil, errors.Errorf(ctx, "expected <name>\\t<path>, got: %q", line)
		}
		name, path, _ := strings.Cut(line, "\t")
		sessions = append(sessions, Session{
			Name: strings.TrimSpace(name),
			Path: strings.TrimSpace(path),
		})
	}
	if err := scanner.Err(); err != nil {
		return nil, errors.Wrap(ctx, err, "read stdin")
	}
	return sessions, nil
}

func readFlags(ctx context.Context, values []string) ([]Session, error) {
	sessions := []Session{}
	for _, value := range values {
		name, path, ok := strings.Cut(value, "=")
		if !ok {
			return nil, errors.Errorf(ctx, "expected NAME=PATH, got: %q", value)
		}
		sessions = append(sessions, Session{
			Name: strings.TrimSpace(name),
			Path: strings.TrimSpace(path),
		})
	}
	return sessions, nil
}
