// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package goalfinishreport

import (
	"context"
	"fmt"
	"io"
	"strings"
)

const programName = "goal-finish-report.py"

const usageLine = "usage: goal-finish-report.py [-h] --vault VAULT --goal GOAL\n" +
	"                             [--goals-dir GOALS_DIR] [--topics-dir TOPICS_DIR]\n" +
	"                             [--apply]\n"

const helpText = usageLine + "\n" +
	"A finished goal manager's last act: report UP the chain, then stand itself\n" +
	"down.\n" +
	"\n" +
	"options:\n" +
	"  -h, --help            show this help message and exit\n" +
	"  --vault VAULT         the vault ROOT path\n" +
	"  --goal GOAL           the goal whose manager has finished\n" +
	"  --goals-dir GOALS_DIR\n" +
	"                        where the goal pages live\n" +
	"  --topics-dir TOPICS_DIR\n" +
	"                        override the topics directory\n" +
	"  --apply               record the stop and clear running once the goal reads\n" +
	"                        finished\n"

func Run(argv []string, out, errOut io.Writer) int {
	return RunContext(context.Background(), argv, out, errOut)
}

func RunContext(ctx context.Context, argv []string, out, errOut io.Writer) int {
	return runWithDeps(ctx, argv, out, errOut, DefaultResolver{}, ExecRunner{})
}

func RunWithDeps(
	ctx context.Context,
	argv []string,
	out, errOut io.Writer,
	resolver Resolver,
	runner Runner,
) int {
	return runWithDeps(ctx, argv, out, errOut, resolver, runner)
}

type parsedArgs struct {
	vault     string
	goal      string
	goalsDir  string
	topicsDir string
	apply     bool
	help      bool
	err       string
}

var longOptions = []string{
	"--help", "--vault", "--goal", "--goals-dir", "--topics-dir", "--apply",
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
	case "--vault", "--goal", "--goals-dir", "--topics-dir":
		return true
	}
	return false
}

//nolint:gocognit,gocyclo,funlen // argparse-compatible parser: long-option prefixes, --name=value, required flags and argparse wording.
func parseArgs(argv []string) parsedArgs {
	parsed := parsedArgs{goalsDir: "24 Goals"}
	var extras []string
	setValue := func(option, value string) {
		switch option {
		case "--vault":
			parsed.vault = value
		case "--goal":
			parsed.goal = value
		case "--goals-dir":
			parsed.goalsDir = value
		case "--topics-dir":
			parsed.topicsDir = value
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
				if hasInline {
					parsed.err = fmt.Sprintf("argument -h/--help: ignored explicit argument '%s'", inline)
					return parsed
				}
				parsed.help = true
				continue
			}
			if option == "--apply" {
				if hasInline {
					parsed.err = fmt.Sprintf("argument --apply: ignored explicit argument '%s'", inline)
					return parsed
				}
				parsed.apply = true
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
	var missing []string
	if parsed.vault == "" {
		missing = append(missing, "--vault")
	}
	if parsed.goal == "" {
		missing = append(missing, "--goal")
	}
	if len(missing) > 0 {
		parsed.err = "the following arguments are required: " + strings.Join(missing, ", ")
		return parsed
	}
	return parsed
}

//nolint:funlen // the CLI body mirrors the Python main's flow.
func runWithDeps(
	ctx context.Context,
	argv []string,
	out, errOut io.Writer,
	resolver Resolver,
	runner Runner,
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
	path := resolver.PagePath(args.vault, args.goal, args.goalsDir)
	if path == "" {
		fmt.Fprintf(errOut, "goal-finish-report: no page for %s under %s\n", args.goal, args.goalsDir)
		return 2
	}
	status, body, stateErr := resolver.GoalState(ctx, args.vault, args.goal, args.goalsDir)
	if stateErr != nil {
		fmt.Fprintf(errOut, "goal-finish-report: %s is unreadable (%v)\n", path, stateErr)
		return 2
	}
	tier, subject, session, undecided := ReportTarget(ctx, resolver, args.vault, args.goal, args.topicsDir)
	done := Finished(status, body)
	fmt.Fprintf(out, "report-to: %s\n", tier)
	sessionText := session
	if sessionText == "" {
		sessionText = "-"
	}
	fmt.Fprintf(out, "session: %s\n", sessionText)
	fmt.Fprintf(out, "subject: %s\n", subject)
	finishedText := "no"
	if done {
		finishedText = "yes"
	}
	fmt.Fprintf(out, "finished: %s\n", finishedText)
	if !done || undecided != "" {
		fmt.Fprintln(out, "action: refused")
		if !done {
			fmt.Fprintf(out, "%s is not finished — every criterion ticked and `status: completed` "+
				"are both required before a manager stands down\n", args.goal)
		}
		if undecided != "" {
			fmt.Fprintf(out, "%s: the manager of declaring topic %s is undecidable — "+
				"%s; no report target is named and no stand-down is written, "+
				"because an undecidable manager is neither a live one to report to nor a "+
				"gone one to report past\n", args.goal, subject, undecided)
		}
		return 1
	}
	if !args.apply {
		fmt.Fprintln(out, "action: report")
		target := session
		if target == "" {
			target = "the fleet registration"
		}
		fmt.Fprintf(out, "report to %s (%s), then re-run with --apply to stand down\n", subject, target)
		return 0
	}
	rc, message := StandDown(ctx, runner, args.goal)
	if rc != 0 {
		fmt.Fprintln(out, "action: refused")
		fmt.Fprintf(out, "manager-liveness --stop exited %d (%s); no stand-down was written\n", rc, message)
		return 2
	}
	clearError := ClearRunning(ctx, runner, args.goal, args.vault)
	if clearError != "" {
		fmt.Fprintln(out, "action: refused")
		fmt.Fprintf(out, "vault-cli could not clear running (%s); "+
			"the stop was recorded but the page was not cleared\n", clearError)
		return 2
	}
	fmt.Fprintln(out, "action: stand-down")
	fmt.Fprintf(out, "%s: stand-down recorded; the session may now close\n", args.goal)
	return 0
}
