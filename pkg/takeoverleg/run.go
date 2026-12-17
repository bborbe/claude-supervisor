// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package takeoverleg

import (
	"context"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/bborbe/claude-supervisor/pkg"
)

// programName is the argparse program name the Python printed. The Go parity
// test scrubs the `.py` suffix to the subcommand name.
const programName = "takeover-leg.py"

// usageLine is argparse's wrapped usage line for this parser.
const usageLine = "usage: takeover-leg.py [-h] [--vault VAULT] [--tier {goal,topic,fleet}]\n" +
	"                       [--action {nudge,reap,open}] [--goal GOAL]\n" +
	"                       [--task-topic TASK_TOPIC] [--dir DIR]\n" +
	"                       [--topics-dir TOPICS_DIR]\n"

// helpText mirrors argparse's `-h` output for this parser.
const helpText = usageLine + "\n" +
	"May this tier act on a row? The takeover gate.\n" +
	"\n" +
	"options:\n" +
	"  -h, --help            show this help message and exit\n" +
	"  --vault VAULT         the vault ROOT path\n" +
	"  --tier {goal,topic,fleet}\n" +
	"                        the tier asking (default: topic)\n" +
	"  --action {nudge,reap,open}\n" +
	"                        the action it wants to perform (default: nudge)\n" +
	"  --goal GOAL           a goal the row declares; repeatable, tried in order\n" +
	"  --task-topic TASK_TOPIC\n" +
	"                        a topic the row sits under with no goal; repeatable\n" +
	"  --dir DIR             override the subject directory\n" +
	"  --topics-dir TOPICS_DIR\n" +
	"                        override the topics directory\n"

// Run is `takeover-leg --vault ROOT [--tier TIER] [--action ACTION]`.
func Run(argv []string, out, errOut io.Writer) int {
	return RunContext(context.Background(), argv, out, errOut)
}

// RunContext is Run with an explicit context for the live resolver.
func RunContext(ctx context.Context, argv []string, out, errOut io.Writer) int {
	return runWithResolver(ctx, argv, out, errOut, defaultResolver)
}

// RunWithResolver is Run with the keeper resolver injected, for tests.
func RunWithResolver(
	ctx context.Context,
	resolver Resolver,
	argv []string,
	out, errOut io.Writer,
) int {
	return runWithResolver(ctx, argv, out, errOut, resolver)
}

// defaultResolver is the production wiring: the Go ownership resolver.
func defaultResolver(
	ctx context.Context,
	vault string,
	goals []string,
	taskTopics []string,
	directory string,
	topicsDir string,
) (string, *pkg.Ownership, []pkg.FellThrough) {
	return pkg.KeeperDetail(ctx, pkg.OwnershipProbes{}, vault, goals, taskTopics, directory, topicsDir)
}

// parsedArgs is the argparse surface: --vault, --tier, --action, --goal,
// --task-topic, --dir, --topics-dir, -h.
type parsedArgs struct {
	vault      string
	tier       string
	action     string
	goals      []string
	taskTopics []string
	dir        string
	topicsDir  string
	help       bool
	err        string
}

// longOptions are the long spellings argparse accepts, including unambiguous
// prefixes.
var longOptions = []string{
	"--help", "--vault", "--tier", "--action", "--goal", "--task-topic", "--dir", "--topics-dir",
}

// matchLongOption returns the canonical option name for an exact match or an
// unambiguous prefix, or "" when nothing (or more than one) matches.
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

// takesValue reports whether an option consumes an argument.
func takesValue(option string) bool {
	switch option {
	case "--vault", "--tier", "--action", "--goal", "--task-topic", "--dir", "--topics-dir":
		return true
	}
	return false
}

// parseArgs parses argv the way argparse did: options anywhere, `--` ending
// them, unambiguous long-option prefixes, `--name=value`, an explicit argument
// on a boolean flag rejected, and unknown options or positionals collected as
// unrecognized arguments.
//
//nolint:gocognit,gocyclo,funlen // argparse-compatible parser: long-option prefixes, --name=value, choices and unrecognized-argument wording.
func parseArgs(argv []string) parsedArgs {
	parsed := parsedArgs{tier: TierTopic, action: ActionNudge}
	var extras []string
	setValue := func(option, value string) {
		switch option {
		case "--vault":
			parsed.vault = value
		case "--tier":
			parsed.tier = value
		case "--action":
			parsed.action = value
		case "--goal":
			parsed.goals = append(parsed.goals, value)
		case "--task-topic":
			parsed.taskTopics = append(parsed.taskTopics, value)
		case "--dir":
			parsed.dir = value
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
			if takesValue(option) {
				if !optionValue(&index, option, inline, hasInline) {
					return parsed
				}
				continue
			}
			extras = append(extras, argument)
		case strings.HasPrefix(argument, "-") && argument != "-":
			extras = append(extras, argument)
		default:
			extras = append(extras, argument)
		}
	}
	if parsed.err != "" {
		return parsed
	}
	if parsed.help {
		return parsed
	}
	if len(extras) > 0 {
		parsed.err = "unrecognized arguments: " + strings.Join(extras, " ")
		return parsed
	}
	if parsed.tier != TierGoal && parsed.tier != TierTopic && parsed.tier != TierFleet {
		parsed.err = fmt.Sprintf(
			"argument --tier: invalid choice: '%s' (choose from 'goal', 'topic', 'fleet')",
			parsed.tier,
		)
		return parsed
	}
	if parsed.action != ActionNudge && parsed.action != ActionReap && parsed.action != ActionOpen {
		parsed.err = fmt.Sprintf(
			"argument --action: invalid choice: '%s' (choose from 'nudge', 'reap', 'open')",
			parsed.action,
		)
		return parsed
	}
	return parsed
}

// runWithResolver is the shared body of Run and RunWithResolver.
func runWithResolver(
	ctx context.Context,
	argv []string,
	out, errOut io.Writer,
	resolver Resolver,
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
	if strings.TrimSpace(args.vault) == "" {
		fmt.Fprintln(out, "hold\t\tmissing --vault")
		return 2
	}
	if info, err := os.Stat(args.vault); err != nil || !info.IsDir() {
		fmt.Fprintf(out, "hold\t\tvault not found: %s\n", args.vault)
		return 2
	}
	if len(args.goals) == 0 && len(args.taskTopics) == 0 {
		fmt.Fprintln(out, "hold\t\tno subject (--goal or --task-topic)")
		return 2
	}
	keeper, own, _ := resolver(
		ctx, args.vault, args.goals, args.taskTopics, args.dir, args.topicsDir,
	)
	decision, reason := Decide(args.tier, args.action, keeper, own)
	fmt.Fprintf(out, "%s\t%s\t%s\n", decision, keeper, reason)
	return 0
}
