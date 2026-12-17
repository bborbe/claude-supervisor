// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

// Package managerpredispatch ports the staging and inspection modes of
// scripts/manager-predispatch.py to Go.
//
// Slice 1 covers the transport and inspection modes — --content-keys,
// --write-tracked, --write-buckets, --write-verdicts, --write-payload,
// --compare-tracked (with --heal), --blocked-verdicts and
// --staged-divergence — plus the shared usage and vault-root boundary checks.
// The stateful gate modes (--check, --print, --save, --predicate) remain in
// the Python script until the gate slice lands; they exit 2 here with a clear
// refusal naming the script.
package managerpredispatch

import (
	"context"
	"fmt"
	"io"
	"strings"
)

var modeFlags = []string{
	"check", "print", "save", "write-tracked", "write-buckets",
	"write-verdicts", "content-keys", "predicate", "write-payload",
	"compare-tracked", "blocked-verdicts", "staged-divergence",
}

type cliOptions struct {
	subject string
	vault   string
	runbook string
	heal    bool
	mode    string
	help    bool
}

func parseCLI(ctx context.Context, argv []string) (cliOptions, error) {
	options := cliOptions{}
	modeCount := 0
	for index := 0; index < len(argv); index++ {
		arg := argv[index]
		if arg == "-h" || arg == "--help" {
			options.help = true
			continue
		}
		if !strings.HasPrefix(arg, "-") {
			return options, errorsErrorf(ctx, "unrecognized arguments: %s", arg)
		}
		name := strings.TrimLeft(arg, "-")
		value := ""
		hasValue := false
		if equals := strings.Index(name, "="); equals >= 0 {
			value = name[equals+1:]
			name = name[:equals]
			hasValue = true
		}
		switch name {
		case "subject", "vault", "runbook", "payload", "buckets":
			if !hasValue {
				index++
				if index >= len(argv) {
					return options, errorsErrorf(ctx, "argument --%s: expected one argument", name)
				}
				value = argv[index]
			}
			switch name {
			case "subject":
				options.subject = value
			case "vault":
				options.vault = value
			case "runbook":
				options.runbook = value
			}
		case "heal":
			if hasValue {
				return options, errorsErrorf(ctx, "argument --heal: ignored explicit argument %q", value)
			}
			options.heal = true
		default:
			if !isModeFlag(name) {
				return options, errorsErrorf(ctx, "unrecognized arguments: --%s", name)
			}
			if hasValue {
				return options, errorsErrorf(ctx, "argument --%s: ignored explicit argument %q", name, value)
			}
			options.mode = name
			modeCount++
		}
	}
	if options.help {
		return options, nil
	}
	if options.subject == "" {
		return options, errorsErrorf(ctx, "the following arguments are required: --subject")
	}
	if options.vault == "" {
		return options, errorsErrorf(ctx, "the following arguments are required: --vault")
	}
	if modeCount == 0 {
		return options, errorsErrorf(ctx, "one of the mode arguments is required")
	}
	if modeCount > 1 {
		return options, errorsErrorf(ctx, "mode arguments are mutually exclusive")
	}
	return options, nil
}

func isModeFlag(name string) bool {
	for _, flag := range modeFlags {
		if flag == name {
			return true
		}
	}
	return false
}

// Run executes `claude-wrapper manager-predispatch` with the Python script's
// arguments, stdout, stderr and exit codes for the modes this slice covers.
func Run(ctx context.Context, argv []string, stdin io.Reader, stdout, stderr io.Writer) int {
	options, err := parseCLI(ctx, argv)
	if err != nil {
		fmt.Fprintln(stderr, "usage: manager-predispatch --subject SUBJECT --vault VAULT MODE [options]")
		fmt.Fprintf(stderr, "manager-predispatch: error: %s\n", err.Error())
		return exitUsage
	}
	if options.help {
		fmt.Fprintln(stdout, "usage: manager-predispatch --subject SUBJECT --vault VAULT MODE [options]")
		return 0
	}
	if vaultError := vaultRootError(options.vault); vaultError != "" {
		fmt.Fprintln(stderr, vaultError)
		return exitUsage
	}
	if options.heal && options.mode != "compare-tracked" {
		fmt.Fprintln(stderr, "--heal requires --compare-tracked")
		return exitUsage
	}
	switch options.mode {
	case "content-keys":
		return runContentKeys(ctx, stdin, stdout, stderr)
	case "write-tracked":
		return runWriteTracked(ctx, options.subject, stdin, stdout, stderr)
	case "write-buckets":
		return runWriteBuckets(ctx, options.vault, options.subject, options.runbook, stdin, stdout, stderr)
	case "write-verdicts":
		return runWriteVerdicts(ctx, options.vault, options.subject, stdin, stdout, stderr)
	case "write-payload":
		return runWritePayload(ctx, options.subject, stdin, stdout, stderr)
	case "compare-tracked":
		return runCompareTracked(ctx, options.vault, options.subject, options.heal, stdout, stderr)
	case "blocked-verdicts":
		return runBlockedVerdicts(ctx, options.vault, options.subject, stdout, stderr)
	case "staged-divergence":
		return runStagedDivergence(ctx, options.subject, stdout)
	case "check", "print", "save", "predicate":
		fmt.Fprintf(stderr,
			"manager-predispatch: --%s is not ported in this Go slice; use scripts/manager-predispatch.py\n",
			options.mode)
		return exitUsage
	default:
		fmt.Fprintf(stderr, "manager-predispatch: unknown mode %q\n", options.mode)
		return exitUsage
	}
}
