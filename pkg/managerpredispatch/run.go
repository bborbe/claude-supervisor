// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

// Package managerpredispatch is the Go home of the manager pre-dispatch gate.
//
// It covers every CLI mode of the retired Python helper — the transport and
// inspection modes (--content-keys, --write-tracked, --write-buckets,
// --write-verdicts, --write-payload, --compare-tracked with --heal,
// --blocked-verdicts, --staged-divergence) and the stateful gate modes
// (--check, --print, --save, --predicate) — plus the shared usage and
// vault-root boundary checks. The Go-only `--api` mode exposes the module API
// for the Python client added in the deletion slice.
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
	"compare-tracked", "blocked-verdicts", "staged-divergence", "bucket-delta",
	"api", "content-key-constants", "retry-inputs",
}

type cliOptions struct {
	subject  string
	vault    string
	runbook  string
	payload  string
	buckets  string
	snapshot string
	heal     bool
	mode     string
	help     bool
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
		case "subject", "vault", "runbook", "payload", "buckets", "snapshot":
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
			case "payload":
				options.payload = value
			case "buckets":
				options.buckets = value
			case "snapshot":
				options.snapshot = value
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
	if options.mode == "api" || options.mode == "content-key-constants" || options.mode == "retry-inputs" {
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

// Run executes `claude-wrapper manager-predispatch` with the retired Python
// helper's arguments, stdout, stderr and exit codes.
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
	if options.mode == "api" {
		return runAPI(ctx, stdin, stdout, stderr)
	}
	if options.mode == "content-key-constants" {
		fmt.Fprintf(stdout,
			"{\"excluded\":[\"mode\",\"last_auto_resume\",\"claude_session_id\",\"metrics_sessions\"],\"hex\":16}\n")
		return 0
	}
	if options.mode == "retry-inputs" {
		// The capability marker the topic act leg's gate reads before honouring a
		// FROZEN verdict: a wrapper without these inputs cannot answer FROZEN for a
		// due crash-loop auto-resume or reap notice, so the leg must dispatch anyway.
		fmt.Fprintln(stdout, "retry-inputs: crash-loop-auto-resume,reap-notice-open")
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
	case "check":
		return runCheck(ctx, options.vault, options.subject, stdout, stderr)
	case "print":
		return runPrint(ctx, options.vault, options.subject, stdout, stderr)
	case "save":
		return runSave(ctx, options, stdin, stdout, stderr)
	case "predicate":
		return runPredicate(ctx, options.vault, options.subject, stdout, stderr)
	case "content-keys":
		return runContentKeys(ctx, stdin, stdout, stderr)
	case "write-tracked":
		return runWriteTracked(ctx, options.subject, stdin, stdout, stderr)
	case "write-buckets":
		return runWriteBuckets(ctx, options.vault, options.subject, options.runbook, stdout, stderr)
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
	case "bucket-delta":
		return runBucketDelta(ctx, options.snapshot, options.subject, stdout, stderr)
	default:
		fmt.Fprintf(stderr, "manager-predispatch: unknown mode %q\n", options.mode)
		return exitUsage
	}
}
