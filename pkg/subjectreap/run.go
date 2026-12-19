// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package subjectreap

import (
	"context"
	"fmt"
	"io"
	"strings"
)

const programName = "subject-reap.py"

const usageLine = "usage: subject-reap.py [-h] [--vault-root VAULT_ROOT] [--endpoint ENDPOINT]\n" +
	"                       [--registry-dir REGISTRY_DIR] [--post-cards]\n" +
	"                       [--producer-id PRODUCER_ID] [--json]\n"

const helpText = usageLine + "\n" +
	"Reap a manager whose goal or topic subject is terminal.\n" +
	"\n" +
	"options:\n" +
	"  -h, --help            show this help message and exit\n" +
	"  --vault-root VAULT_ROOT\n" +
	"                        a vault root to scan (repeatable); default: every\n" +
	"                        configured vault\n" +
	"  --endpoint ENDPOINT   override the attention store base URL (passed to\n" +
	"                        liveness-oracle.py)\n" +
	"  --registry-dir REGISTRY_DIR\n" +
	"                        override the identity registry path (passed to\n" +
	"                        liveness-oracle.py)\n" +
	"  --post-cards          post the one ack card per reaped subject\n" +
	"  --producer-id PRODUCER_ID\n" +
	"                        with --post-cards: the card's producer\n" +
	"  --json                print the whole computation as JSON and nothing else\n"

func Run(argv []string, out, errOut io.Writer) int {
	return RunContext(context.Background(), argv, out, errOut)
}
func RunContext(ctx context.Context, argv []string, out, errOut io.Writer) int {
	return runWithDeps(ctx, argv, out, errOut, DefaultDeps())
}
func RunWithDeps(ctx context.Context, argv []string, out, errOut io.Writer, deps Deps) int {
	return runWithDeps(ctx, argv, out, errOut, deps)
}

type parsedArgs struct {
	vaultRoots  []string
	endpoint    string
	registryDir string
	postCards   bool
	producerID  string
	jsonOut     bool
	help        bool
	err         string
}

var longOptions = []string{
	"--help", "--vault-root", "--endpoint", "--registry-dir", "--post-cards",
	"--producer-id", "--json",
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
	case "--vault-root", "--endpoint", "--registry-dir", "--producer-id":
		return true
	}
	return false
}

//nolint:gocognit,gocyclo,funlen // argparse-compatible parser.
func parseArgs(argv []string) parsedArgs {
	parsed := parsedArgs{}
	var extras []string
	setValue := func(option, value string) {
		switch option {
		case "--vault-root":
			parsed.vaultRoots = append(parsed.vaultRoots, value)
		case "--endpoint":
			parsed.endpoint = value
		case "--registry-dir":
			parsed.registryDir = value
		case "--producer-id":
			parsed.producerID = value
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
				parsed.help = true
				continue
			}
			if option == "--post-cards" || option == "--json" {
				if hasInline {
					parsed.err = fmt.Sprintf("argument %s: ignored explicit argument '%s'", option, inline)
					return parsed
				}
				if option == "--post-cards" {
					parsed.postCards = true
				} else {
					parsed.jsonOut = true
				}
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
	}
	return parsed
}

//nolint:funlen // the CLI body mirrors the Python main's flow.
func runWithDeps(ctx context.Context, argv []string, out, errOut io.Writer, deps Deps) int {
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
	var errBuf strings.Builder
	var roots []Root
	var rootsOK bool
	if len(args.vaultRoots) > 0 {
		roots, rootsOK = RootsFromArgs(args.vaultRoots, &errBuf)
	} else {
		roots, rootsOK = Vaults(ctx, deps, &errBuf)
	}
	if !rootsOK {
		fmt.Fprint(errOut, errBuf.String())
		fmt.Fprintln(errOut, "UNKNOWN — the vault set could not be read; nothing was scanned")
		return 2
	}
	fmt.Fprint(errOut, errBuf.String())
	scanned, ok := Subjects(ctx, deps, roots, &errBuf)
	if !ok {
		fmt.Fprint(errOut, errBuf.String())
		fmt.Fprintln(errOut, "UNKNOWN — a goals or topics directory could not be read; the subject set is unknown, never empty")
		return 2
	}
	names := roster(ctx, deps, args.endpoint, args.registryDir)
	rows := make([]Row, len(scanned))
	for i, row := range scanned {
		if ctx.Err() != nil {
			fmt.Fprintln(errOut, "UNKNOWN — cancelled")
			return 2
		}
		rows[i] = Classify(ctx, deps, row, args.endpoint, args.registryDir, names)
	}
	if args.postCards {
		for i, row := range rows {
			if ctx.Err() != nil {
				fmt.Fprintln(errOut, "UNKNOWN — cancelled")
				return 2
			}
			if row.Verdict == "reap" {
				rows[i].Card = PostCard(ctx, deps, row, args.producerID, &errBuf)
			}
		}
		fmt.Fprint(errOut, errBuf.String())
	}
	if args.jsonOut {
		fmt.Fprintln(out, MarshalJSON(deps, rows))
		return 0
	}
	for _, line := range Render(deps, rows) {
		fmt.Fprintln(out, line)
	}
	return 0
}
