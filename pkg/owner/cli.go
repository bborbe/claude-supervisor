// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package owner

// This file ports the CLI of `scripts/owner.py` (`main`, argparse 989-1051):
// `claude-wrapper owner`. The resolution layer already lives in the root `pkg`
// package (`OfCaller`, `OfSubject`, `OfSession`, `KeeperDetail`); this file adds
// only the argument parsing, dispatch and the five-field stdout line.

import (
	"context"
	"fmt"
	"io"
	"strings"

	"github.com/bborbe/claude-supervisor/pkg"
)

// The exact stderr lines owner.py prints on its three custom refusals.
const (
	errNonEmpty    = "owner.py: --session, --subject and --vault must all be non-empty"
	errNeedsFlags  = "owner.py needs --session, or --subject with --vault"
	errKeeperVault = "owner.py --keeper needs --vault"
)

const usageText = "usage: owner.py [-h] [--session SESSION] [--subject SUBJECT]\n" +
	"                [--branch {goal,topic,fleet,task}] [--vault VAULT] [--dir DIR]\n" +
	"                [--topics-dir TOPICS_DIR] [--keeper] [--goal GOAL]\n" +
	"                [--task-topic TASK_TOPIC]\n"

const helpText = usageText + `
Does this session OWN this subject? The one definition, and the one read
behind it.

options:
  -h, --help            show this help message and exit
  --session SESSION     a manager session id; its subject comes from its
                        registration
  --subject SUBJECT     a goal or topic name
  --branch {goal,topic,fleet,task}
  --vault VAULT         the vault ROOT path, to read the subject's page
  --dir DIR             override the subject directory
  --topics-dir TOPICS_DIR
                        override the topics directory (goal→declaring-topic
                        resolution)
  --keeper              print the tier that KEEPS the row (goal|topic|fleet),
                        not an Ownership
  --goal GOAL           a goal the row declares; repeatable, tried in order
                        (--keeper)
  --task-topic TASK_TOPIC
                        a topic the row sits under with no goal; repeatable
                        (--keeper)
`

var branchChoices = map[string]bool{
	"goal": true, "topic": true, "fleet": true, "task": true,
}

type options struct {
	session    string
	sessionSet bool
	subject    string
	subjectSet bool
	branch     string
	vault      string
	vaultSet   bool
	dir        string
	topicsDir  string
	keeper     bool
	goals      []string
	taskTopics []string
}

func splitFlag(arg string) (name, value string, hasValue bool) {
	if strings.HasPrefix(arg, "--") {
		if before, after, found := strings.Cut(arg, "="); found {
			return before, after, true
		}
	}
	return arg, "", false
}

func usageError(stderr io.Writer, message string) int {
	fmt.Fprint(stderr, usageText)
	fmt.Fprintf(stderr, "owner.py: error: %s\n", message)
	return 2
}

func parseArgs(argv []string, stdout, stderr io.Writer) (options, int, bool) {
	opts := options{branch: "goal"}
	for index := 0; index < len(argv); index++ {
		arg := argv[index]
		if arg == "-h" || arg == "--help" {
			fmt.Fprint(stdout, helpText)
			return opts, 0, true
		}
		name, value, hasValue := splitFlag(arg)
		takeValue := func() (string, bool) {
			if hasValue {
				return value, true
			}
			// ⚠️ A missing value must not swallow the next flag: argparse
			// refuses `--subject --vault x` with exit 2 rather than reading
			// `--vault` as the subject name.
			if index+1 >= len(argv) {
				return "", false
			}
			next := argv[index+1]
			if strings.HasPrefix(next, "-") && next != "-" {
				return "", false
			}
			index++
			return argv[index], true
		}
		switch name {
		case "--session", "--subject", "--branch", "--vault", "--dir", "--topics-dir", "--goal", "--task-topic":
			v, ok := takeValue()
			if !ok {
				return opts, usageError(stderr,
					fmt.Sprintf("argument %s: expected one argument", name)), true
			}
			switch name {
			case "--session":
				opts.session, opts.sessionSet = v, true
			case "--subject":
				opts.subject, opts.subjectSet = v, true
			case "--branch":
				if !branchChoices[v] {
					return opts, usageError(stderr, fmt.Sprintf(
						"argument --branch: invalid choice: '%s' (choose from 'goal', 'topic', 'fleet', 'task')", v,
					)), true
				}
				opts.branch = v
			case "--vault":
				opts.vault, opts.vaultSet = v, true
			case "--dir":
				opts.dir = v
			case "--topics-dir":
				opts.topicsDir = v
			case "--goal":
				opts.goals = append(opts.goals, v)
			case "--task-topic":
				opts.taskTopics = append(opts.taskTopics, v)
			}
		case "--keeper":
			if hasValue {
				return opts, usageError(stderr,
					fmt.Sprintf("argument --keeper: ignored explicit argument '%s'", value)), true
			}
			opts.keeper = true
		default:
			return opts, usageError(stderr, "unrecognized arguments: "+arg), true
		}
	}
	return opts, 0, false
}

// Run is the `claude-wrapper owner` CLI: the port of `owner.py`'s `main()`. It
// returns the process exit code.
func Run(
	ctx context.Context,
	argv []string,
	stdout io.Writer,
	stderr io.Writer,
	probes pkg.OwnershipProbes,
) int {
	opts, code, done := parseArgs(argv, stdout, stderr)
	if done {
		return code
	}

	// ⚠️ `--keeper` is its own mode, before every Ownership branch. It answers a
	// different question — WHICH TIER keeps the row — and its one caller is a
	// round deciding whether it may act.
	if opts.keeper {
		if opts.vault == "" {
			fmt.Fprintln(stderr, errKeeperVault)
			return 2
		}
		tier, own, _ := pkg.KeeperDetail(
			ctx, probes, opts.vault, opts.goals, opts.taskTopics, opts.dir, opts.topicsDir,
		)
		// ⚠️ Line 1 is what a round acts on, so an unmeasurable rung never prints
		// its tier.
		if own != nil && own.IsCannotTell() {
			fmt.Fprintln(stdout, pkg.OwnershipCannotTell)
		} else {
			fmt.Fprintln(stdout, tier)
		}
		if own != nil {
			sessionID := own.SessionID
			if sessionID == "" {
				sessionID = pkg.SessionVerdictNone
			}
			fmt.Fprintln(stdout, strings.Join(
				[]string{tier, own.Verdict, own.Reason, sessionID, own.Loop}, "\t",
			))
		}
		return 0
	}

	// ⚠️ Dispatch on PRESENCE, never on truthiness. `--session ""` is what a
	// spawned child gets when CLAUDE_CODE_SESSION_ID is unset, and truthiness
	// sent it to of_subject() — whose `owner` verdict for a live foreign manager
	// is exactly the answer the caller-anchored path exists to refuse.
	callerCall := opts.sessionSet && opts.subjectSet && opts.vaultSet
	var result pkg.Ownership
	switch {
	case callerCall:
		if strings.TrimSpace(opts.session) == "" ||
			strings.TrimSpace(opts.subject) == "" ||
			strings.TrimSpace(opts.vault) == "" {
			fmt.Fprintln(stderr, errNonEmpty)
			return 2
		}
		result = pkg.OfCaller(
			ctx, probes, opts.session, opts.vault, opts.subject, opts.branch, opts.dir,
		)
	case opts.subject != "" && opts.vault != "":
		result = pkg.OfSubject(
			ctx, probes, opts.vault, opts.subject, opts.branch, opts.dir, opts.topicsDir,
		)
	case opts.session != "":
		result = pkg.OfSession(ctx, probes, opts.session, opts.subject, opts.branch)
	default:
		// ⚠️ `--subject` without `--vault` is a REFUSAL, never a verdict: the page
		// is where the subject's manager is recorded, so a run that cannot read it
		// has not established that nobody owns the subject.
		fmt.Fprintln(stderr, errNeedsFlags)
		return 2
	}
	fmt.Fprintln(stdout, strings.Join(
		[]string{result.Verdict, result.Reason, result.Session, result.Loop, result.Detail}, "\t",
	))
	return 0
}

// DefaultProbes wires the real ownership probes.
func DefaultProbes() pkg.OwnershipProbes {
	return pkg.DefaultOwnershipProbes()
}
