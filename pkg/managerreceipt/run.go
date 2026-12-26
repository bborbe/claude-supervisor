// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package managerreceipt

import (
	"context"
	"fmt"
	"strconv"
	"strings"
)

const usageLine = `usage: manager-receipt [-h] (--start | --finish | --record |
                       --sweep-seconds N | --handback | --check | --budget |
                       --debt | --abandon | --gate | --render-cached |
                       --tokens | --snapshot | --count | --record-verdict |
                       --record-outcome) [--goal GOAL] [--vault VAULT]
                       [--verdict {resume,restart}] [--session SESSION]
                       [--outcome OUTCOME] [--topic TOPIC] [--subject SUBJECT]
                       [--branch BRANCH] [--tier {goal,topic}]
                       [--step {needs-you,sweep,readings,drive,re-arm,digest}]
                       [--path PATH] [--force] [--reason REASON] [--text TEXT]
                       [--round ROUND] [--only STEP]`

// modeFlags are the mutually exclusive verbs, in the reference's group order.
var modeFlags = []string{
	"--start", "--finish", "--record", "--sweep-seconds", "--handback", "--check",
	"--budget", "--debt", "--abandon", "--gate", "--gated", "--render-cached", "--tokens",
	"--snapshot", "--count", "--record-verdict", "--record-outcome",
}

// modeFlagsReference is the reference helper's verb list, printed verbatim in the
// "one of the arguments … is required" usage error so the parity fixture stays
// exact; --gated is Go-only and absent from the captured help.
var modeFlagsReference = []string{
	"--start", "--finish", "--record", "--sweep-seconds", "--handback", "--check",
	"--budget", "--debt", "--abandon", "--gate", "--render-cached", "--tokens",
	"--snapshot", "--count", "--record-verdict", "--record-outcome",
}

// options is the parsed CLI surface.
type options struct {
	modes     []string
	firstMode string

	start         bool
	finish        bool
	record        bool
	handback      bool
	check         bool
	budget        bool
	debt          bool
	abandon       bool
	gate          bool
	gated         bool
	renderCached  bool
	tokens        bool
	snapshot      bool
	count         bool
	recordVerdict bool
	recordOutcome bool
	sweepSeconds  *string

	goal     string
	vault    string
	verdict  string
	session  string
	outcome  string
	topic    string
	subject  string
	branch   string
	tier     string
	step     string
	path     string
	reason   string
	text     string
	round    string
	roundSet bool
	force    bool
	only     []string
}

// usageError is argparse's `parser.error`: usage plus the message on stderr,
// exit 2.
type usageError struct{ message string }

func (e *usageError) Error() string { return e.message }

// usageFail prints the argparse-style usage and error, returning exit 2.
func (r *Runner) usageFail(message string) int {
	fmt.Fprintln(r.Err, usageLine)
	fmt.Fprintf(r.Err, "manager-receipt: error: %s\n", message)
	return ExitUsage
}

// parseArgs mirrors the reference's argparse surface.
func parseArgs(args []string) (*options, error) {
	opts := &options{tier: "goal"}
	unrecognized := []string{}
	for index := 0; index < len(args); index++ {
		arg := args[index]
		name, value, hasValue := strings.Cut(arg, "=")
		if !strings.HasPrefix(name, "--") || len(name) <= 2 {
			unrecognized = append(unrecognized, arg)
			continue
		}
		takesValue := true
		isMode := false
		switch name {
		case "--start", "--finish", "--record", "--handback", "--check", "--budget",
			"--debt", "--abandon", "--gate", "--gated", "--render-cached", "--tokens",
			"--snapshot", "--count", "--record-verdict", "--record-outcome":
			takesValue = false
			isMode = true
		case "--sweep-seconds":
			isMode = true
		case "--force":
			takesValue = false
		case "--goal", "--vault", "--verdict", "--session", "--outcome", "--topic",
			"--subject", "--branch", "--tier", "--step", "--path", "--reason",
			"--text", "--round", "--only":
		default:
			unrecognized = append(unrecognized, arg)
			continue
		}
		if !takesValue {
			if hasValue {
				return nil, &usageError{fmt.Sprintf("argument %s: ignored explicit argument %s",
					name, pyRepr(value))}
			}
			if isMode {
				if err := opts.addMode(name); err != nil {
					return nil, err
				}
				continue
			}
			if name == "--force" {
				opts.force = true
				continue
			}
		}
		if !hasValue {
			if index+1 >= len(args) || (strings.HasPrefix(args[index+1], "-") && !looksNumeric(args[index+1])) {
				return nil, &usageError{fmt.Sprintf("argument %s: expected one argument", name)}
			}
			index++
			value = args[index]
		}
		if err := opts.setValue(name, value); err != nil {
			return nil, err
		}
	}
	if len(unrecognized) > 0 {
		return nil, &usageError{"unrecognized arguments: " + strings.Join(unrecognized, " ")}
	}
	if len(opts.modes) == 0 {
		return nil, &usageError{"one of the arguments " + strings.Join(modeFlagsReference, " ") + " is required"}
	}
	return opts, nil
}

// addMode records a mutually exclusive verb.
func (o *options) addMode(name string) error {
	if len(o.modes) > 0 {
		return &usageError{fmt.Sprintf("argument %s: not allowed with argument %s",
			name, o.firstMode)}
	}
	o.firstMode = name
	o.modes = append(o.modes, name)
	switch name {
	case "--start":
		o.start = true
	case "--finish":
		o.finish = true
	case "--record":
		o.record = true
	case "--handback":
		o.handback = true
	case "--check":
		o.check = true
	case "--budget":
		o.budget = true
	case "--debt":
		o.debt = true
	case "--abandon":
		o.abandon = true
	case "--gate":
		o.gate = true
	case "--gated":
		o.gated = true
	case "--render-cached":
		o.renderCached = true
	case "--tokens":
		o.tokens = true
	case "--snapshot":
		o.snapshot = true
	case "--count":
		o.count = true
	case "--record-verdict":
		o.recordVerdict = true
	case "--record-outcome":
		o.recordOutcome = true
	}
	return nil
}

// setValue assigns one flag value with argparse's choice validation.
func (o *options) setValue(name, value string) error {
	switch name {
	case "--sweep-seconds":
		if len(o.modes) > 0 {
			return &usageError{fmt.Sprintf("argument --sweep-seconds: not allowed with argument %s",
				o.firstMode)}
		}
		o.firstMode = name
		o.modes = append(o.modes, name)
		o.sweepSeconds = &value
	case "--goal":
		o.goal = value
	case "--vault":
		o.vault = value
	case "--verdict":
		if !contains([]string{"resume", "restart"}, value) {
			return &usageError{fmt.Sprintf(
				"argument --verdict: invalid choice: %s (choose from 'resume', 'restart')",
				pyRepr(value))}
		}
		o.verdict = value
	case "--session":
		o.session = value
	case "--outcome":
		o.outcome = value
	case "--topic":
		o.topic = value
	case "--subject":
		o.subject = value
	case "--branch":
		o.branch = value
	case "--tier":
		if !contains(Tiers, value) {
			return &usageError{fmt.Sprintf(
				"argument --tier: invalid choice: %s (choose from 'goal', 'topic')", pyRepr(value))}
		}
		o.tier = value
	case "--step":
		if !contains(AllSteps, value) {
			return &usageError{fmt.Sprintf(
				"argument --step: invalid choice: %s (choose from 'needs-you', 'sweep', "+
					"'readings', 'drive', 're-arm', 'digest')", pyRepr(value))}
		}
		o.step = value
	case "--path":
		o.path = value
	case "--reason":
		o.reason = value
	case "--text":
		o.text = value
	case "--round":
		o.round = value
		o.roundSet = true
	case "--only":
		if !contains(FleetSteps, value) {
			return &usageError{fmt.Sprintf(
				"argument --only: invalid choice: %s (choose from 're-arm', 'digest')",
				pyRepr(value))}
		}
		o.only = append(o.only, value)
	}
	return nil
}

// looksNumeric reports whether text parses as a number.
func looksNumeric(text string) bool {
	_, err := strconv.ParseFloat(strings.TrimSpace(text), 64)
	return err == nil
}

// dispatch validates the parsed options and runs the selected verb.
func (r *Runner) dispatch(ctx context.Context, a *options) (int, error) {
	subject := a.subject
	if subject == "" {
		subject = a.topic
	}
	if !contains(Branches, a.branch) {
		return 0, &usageError{fmt.Sprintf("--branch must be one of (%s), got %s",
			pyReprList(Branches), pyRepr(a.branch))}
	}
	if a.tier != "goal" && a.branch == "fleet" {
		return 0, &usageError{"--tier selects the goal/topic tuple and means nothing with --branch fleet"}
	}
	if a.step != "" && !contains(stepsFor(a.branch, a.tier), a.step) {
		which := a.branch
		if which == "" {
			which = a.tier
		}
		return 0, &usageError{fmt.Sprintf("--step %s is not a %s step", pyRepr(a.step), which)}
	}
	if subject == "" {
		return 0, &usageError{"--topic or --subject is required with every mode"}
	}
	if len(a.only) > 0 && !a.debt {
		return 0, &usageError{"--only scopes the --debt gate and means nothing with any other mode"}
	}
	if (a.force || a.reason != "") && !a.finish {
		return 0, &usageError{"--force/--reason belong to --finish"}
	}
	return r.dispatchMode(ctx, a, subject)
}

// dispatchMode runs the selected verb after the shared validation.
func (r *Runner) dispatchMode(ctx context.Context, a *options, subject string) (int, error) {
	switch {
	case a.check:
		return r.check(ctx, subject, a.branch, a.tier, a.session)
	case a.budget:
		return r.budget(ctx, subject, a.branch)
	case a.renderCached:
		return r.renderCached(ctx, subject, a.branch, a.tier)
	case a.tokens:
		return r.spendTokens(ctx, subject, a.branch, a.session)
	case a.snapshot:
		return r.snapshot(ctx, subject, a.branch, a.tier)
	case a.count:
		return r.countMoved(ctx, subject, a.branch, a.tier)
	case a.debt:
		return r.dispatchDebt(ctx, a, subject)
	case a.abandon:
		return r.dispatchAbandon(ctx, a, subject)
	case a.gate:
		if a.step == "" {
			return 0, &usageError{"--gate needs --step"}
		}
		return r.gate(ctx, subject, a.branch, a.step)
	case a.gated:
		return r.gated(ctx, subject, a.branch)
	case a.sweepSeconds != nil:
		if a.branch != "fleet" {
			return 0, &usageError{"--sweep-seconds is fleet-only: the sweep leg is the fleet round's, " +
				"and a goal/topic receipt has no sweep to measure. Pass --branch fleet."}
		}
		return r.recordSweepSeconds(ctx, subject, a.branch, *a.sweepSeconds)
	case a.recordVerdict || a.recordOutcome:
		return r.dispatchVerdict(ctx, a, subject)
	case a.handback:
		if a.branch != "fleet" {
			return 0, &usageError{"--handback is fleet-only: only the fleet round reads the hand-back " +
				"file, so a goal/topic write here would be a dead artifact. Pass --branch fleet."}
		}
		var roundID *string
		if a.roundSet {
			roundID = &a.round
		}
		return r.handback(ctx, subject, a.branch, a.text, roundID)
	case a.start:
		return r.start(ctx, subject, a.branch)
	case a.finish:
		return r.dispatchFinish(ctx, a, subject)
	default:
		if a.step == "" || a.path == "" {
			return 0, &usageError{"--record needs --step and --path"}
		}
		return r.record(ctx, subject, a.branch, a.step, a.path)
	}
}

// dispatchDebt validates the fleet-only gate and runs --debt.
func (r *Runner) dispatchDebt(ctx context.Context, a *options, subject string) (int, error) {
	if a.branch != "fleet" {
		return 0, &usageError{"--debt is fleet-only: the goal/topic tier writes no debt, so an " +
			"empty read there would be a false clear. Pass --branch fleet."}
	}
	return r.debt(ctx, subject, a.branch, a.only, a.session)
}

// dispatchAbandon validates the fleet-only recovery and runs --abandon.
func (r *Runner) dispatchAbandon(ctx context.Context, a *options, subject string) (int, error) {
	if a.branch != "fleet" {
		return 0, &usageError{"--abandon is fleet-only: only the fleet tier opens a debt. " +
			"Pass --branch fleet."}
	}
	if a.step == "" {
		return 0, &usageError{"--abandon needs --step"}
	}
	return r.abandon(ctx, subject, a.branch, a.step)
}

// dispatchVerdict validates and runs --record-verdict / --record-outcome.
func (r *Runner) dispatchVerdict(ctx context.Context, a *options, subject string) (int, error) {
	if a.branch != "" {
		return 0, &usageError{"--record-verdict/--record-outcome are topic-tier: pass no --branch"}
	}
	if a.goal == "" {
		return 0, &usageError{"--record-verdict/--record-outcome need --goal"}
	}
	if a.recordVerdict {
		if a.vault == "" || a.verdict == "" {
			return 0, &usageError{"--record-verdict needs --vault and --verdict"}
		}
		return r.recordVerdict(ctx, subject, a.goal, a.vault, a.verdict, a.session)
	}
	if a.outcome == "" {
		return 0, &usageError{"--record-outcome needs --outcome"}
	}
	return r.recordOutcome(ctx, subject, a.goal, a.outcome, a.verdict)
}

// dispatchFinish validates the fleet-only force flags and runs --finish.
func (r *Runner) dispatchFinish(ctx context.Context, a *options, subject string) (int, error) {
	if (a.force || a.reason != "") && a.branch != "fleet" {
		return 0, &usageError{"--force/--reason are fleet-only: only the fleet round writes a " +
			"hand-back. Pass --branch fleet."}
	}
	if a.reason != "" && !a.force {
		return 0, &usageError{"--reason is the forced close's record; it needs --force"}
	}
	return r.finish(ctx, subject, a.branch, a.force, a.reason)
}
