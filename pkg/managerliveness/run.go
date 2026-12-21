// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package managerliveness

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"sync"
)

const usageLine = "usage: manager-liveness (--arm | --stop | --clear-standdown | --check | " +
	"--stood-down-past MINUTES | --sleep | --state | --delivered SLUG | --failed SLUG | " +
	"--json) [--error TEXT] [--pid PID] [--row-ts TS] [--subject T] [--topic T] " +
	"[--branch {goal,topic,fleet,task}] [--vault PATH] [--resume] [--beat {head,tail}] " +
	"[--interval S] [--until ISO] [--slug SLUG] [--sessions] [--now EPOCH]"

// modeFlags are the mutually exclusive verbs, in the reference's group order.
var modeFlags = []string{
	"--arm", "--stop", "--clear-standdown", "--check", "--stood-down-past",
	"--sleep", "--state", "--delivered", "--failed", "--json",
}

type options struct {
	modes []string

	stoodDownPast    float64
	hasStoodDownPast bool
	delivered        string
	failed           string
	errorText        string
	pid              string
	rowTS            string
	subject          string
	topicAlias       string
	branch           string
	vault            string
	resume           bool
	beat             string
	interval         int
	hasInterval      bool
	until            string
	slug             string
	sessions         bool
	now              float64
	hasNow           bool
}

// usageError is argparse's `parser.error`: usage plus the message on stderr,
// exit 2.
type usageError struct{ message string }

func (e *usageError) Error() string { return e.message }

func (r *Runner) usageFail(message string) int {
	fmt.Fprintln(r.Err, usageLine)
	fmt.Fprintf(r.Err, "manager-liveness: error: %s\n", message)
	return 2
}

// parseArgs mirrors the reference's argparse surface: exact long flags, either
// `--flag value` or `--flag=value`, one mutually exclusive required verb.
func parseArgs(args []string) (*options, error) {
	opts := &options{vault: ".", beat: "head"}
	var unrecognized []string
	for index := 0; index < len(args); index++ {
		name, value, hasValue := strings.Cut(args[index], "=")
		if !strings.HasPrefix(name, "--") || len(name) <= 2 {
			unrecognized = append(unrecognized, args[index])
			continue
		}
		takesValue := true
		switch name {
		case "--arm", "--stop", "--clear-standdown", "--check", "--sleep", "--state",
			"--resume", "--json", "--sessions":
			takesValue = false
		case "--stood-down-past", "--delivered", "--failed", "--error", "--pid", "--row-ts",
			"--subject", "--topic", "--branch", "--vault", "--beat", "--interval", "--until",
			"--slug", "--now":
		default:
			unrecognized = append(unrecognized, args[index])
			continue
		}
		if !takesValue {
			if hasValue {
				return nil, &usageError{fmt.Sprintf("argument %s: ignored explicit argument %s",
					name, pyRepr(value))}
			}
			if name == "--resume" {
				opts.resume = true
				continue
			}
			if name == "--sessions" {
				opts.sessions = true
				continue
			}
			for _, mode := range opts.modes {
				return nil, &usageError{fmt.Sprintf("argument %s: not allowed with argument %s", name, mode)}
			}
			opts.modes = append(opts.modes, name)
			continue
		}
		if !hasValue {
			if index+1 >= len(args) || (strings.HasPrefix(args[index+1], "-") && !looksNumeric(args[index+1])) {
				return nil, &usageError{fmt.Sprintf("argument %s: expected one argument", name)}
			}
			index++
			value = args[index]
		}
		if name == "--stood-down-past" || name == "--delivered" || name == "--failed" {
			for _, existing := range opts.modes {
				return nil, &usageError{fmt.Sprintf("argument %s: not allowed with argument %s", name, existing)}
			}
		}
		switch name {
		case "--stood-down-past":
			minutes, err := strconv.ParseFloat(strings.TrimSpace(value), 64)
			if err != nil {
				return nil, &usageError{fmt.Sprintf("argument --stood-down-past: invalid float value: %s", pyRepr(value))}
			}
			opts.stoodDownPast, opts.hasStoodDownPast = minutes, true
			opts.modes = append(opts.modes, name)
		case "--delivered":
			opts.delivered = value
			opts.modes = append(opts.modes, name)
		case "--failed":
			opts.failed = value
			opts.modes = append(opts.modes, name)
		case "--error":
			opts.errorText = value
		case "--pid":
			opts.pid = value
		case "--row-ts":
			opts.rowTS = value
		case "--slug":
			opts.slug = value
		case "--now":
			parsed, err := strconv.ParseFloat(strings.TrimSpace(value), 64)
			if err != nil {
				return nil, &usageError{fmt.Sprintf("argument --now: invalid float value: %s", pyRepr(value))}
			}
			opts.now, opts.hasNow = parsed, true
		case "--subject":
			opts.subject = value
		case "--topic":
			opts.topicAlias = value
		case "--branch":
			if !contains(Branches, value) {
				return nil, &usageError{fmt.Sprintf(
					"argument --branch: invalid choice: %s (choose from 'goal', 'topic', 'fleet', 'task')",
					pyRepr(value))}
			}
			opts.branch = value
		case "--vault":
			opts.vault = value
		case "--beat":
			if value != "head" && value != "tail" {
				return nil, &usageError{fmt.Sprintf(
					"argument --beat: invalid choice: %s (choose from 'head', 'tail')", pyRepr(value))}
			}
			opts.beat = value
		case "--interval":
			parsed, ok := parseInt(value)
			if !ok {
				return nil, &usageError{fmt.Sprintf("argument --interval: invalid int value: %s", pyRepr(value))}
			}
			opts.interval, opts.hasInterval = parsed, true
		case "--until":
			opts.until = value
		}
	}
	if len(unrecognized) > 0 {
		return nil, &usageError{"unrecognized arguments: " + strings.Join(unrecognized, " ")}
	}
	if len(opts.modes) == 0 {
		return nil, &usageError{"one of the arguments " + strings.Join(modeFlags, " ") + " is required"}
	}
	return opts, nil
}

func looksNumeric(text string) bool {
	_, err := strconv.ParseFloat(text, 64)
	return err == nil
}

func (o *options) has(mode string) bool { return contains(o.modes, mode) }

// Run executes one invocation and returns its exit code. argv excludes the
// program name.
func (r *Runner) Run(ctx context.Context, argv []string) int {
	r.runCtx = ctx
	// One invocation per Runner is the contract, but a caller that reuses a
	// Runner for a second Run must see a fresh state listing: a write the first
	// Run made (or another process made) would otherwise be answered from the
	// first Run's snapshot.
	r.stateOnce = sync.Once{}
	r.stateView = nil
	r.transcriptsOnce = sync.Once{}
	r.transcripts = nil
	r.gatesOnce = sync.Once{}
	r.gates = nil
	r.memoMu.Lock()
	r.sessionMarkers = nil
	r.cadenceFiles = nil
	r.memoMu.Unlock()
	opts, err := parseArgs(argv)
	if err != nil {
		return r.usageFail(err.Error())
	}
	code, err := r.dispatch(ctx, opts)
	if err != nil {
		fmt.Fprintf(r.Err, "manager-liveness: %s\n", err.Error())
		return 1
	}
	return code
}

func (r *Runner) dispatch(ctx context.Context, opts *options) (int, error) {
	subject := opts.subject
	switch {
	case opts.topicAlias != "" && subject == "":
		subject = opts.topicAlias
		fmt.Fprintln(r.Err, "--topic is deprecated; use --subject")
	case opts.topicAlias != "" && subject != "" && opts.topicAlias != subject:
		return r.usageFail("--topic and --subject disagree"), nil
	}
	if opts.hasStoodDownPast {
		if opts.stoodDownPast <= 0 {
			return r.usageFail("--stood-down-past needs MINUTES > 0"), nil
		}
		return r.standDownPast(opts.stoodDownPast, r.epoch()), nil
	}
	if opts.has("--check") {
		return r.check(ctx, r.epoch())
	}
	if opts.delivered != "" {
		return 0, r.delivered(ctx, opts.delivered)
	}
	if opts.failed != "" {
		if opts.errorText == "" {
			return r.usageFail("--failed needs --error (the transport error it records)"), nil
		}
		return 0, r.failed(ctx, opts.failed, opts.errorText, opts.pid, opts.rowTS)
	}
	if opts.has("--state") {
		if subject == "" {
			return r.usageFail("--state requires --subject (or the deprecated --topic)"), nil
		}
		return r.state(ctx, subject, opts.branch, opts.vault, r.epoch()), nil
	}
	if opts.has("--json") {
		now := r.epoch()
		if opts.hasNow {
			now = opts.now
		}
		return r.jsonState(ctx, opts, now), nil
	}
	if subject == "" {
		return r.usageFail("--subject (or the deprecated --topic) is required with " +
			"--arm/--stop/--sleep/--clear-standdown"), nil
	}
	branch := opts.branch
	if branch == "" {
		branch = r.detectBranch(subject, opts.vault)
	}
	if opts.has("--arm") {
		if !opts.hasInterval || opts.interval <= 0 {
			return r.usageFail("--arm needs --interval > 0"), nil
		}
		return r.arm(ctx, subject, branch, opts.interval, opts.resume, opts.beat, opts.vault)
	}
	if opts.has("--clear-standdown") {
		return r.clearStanddown(ctx, subject, branch, opts.vault)
	}
	if opts.resume {
		// Resuming is an ARM, never a stop: silently ignoring it on `--stop` would
		// leave the operator believing they had resumed.
		return r.usageFail("--resume only applies with --arm"), nil
	}
	if opts.has("--sleep") {
		if opts.until == "" {
			return r.usageFail("--sleep needs --until <ISO 8601 instant>"), nil
		}
		return r.sleep(ctx, subject, branch, opts.until)
	}
	return r.stop(ctx, subject, branch)
}
