// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package closeidletab

import (
	"fmt"
	"io"
	"strings"
)

// Args is one close-idle-tab invocation.
type Args struct {
	// SessionIDs are the positional targets.
	SessionIDs []string
	// DryRun runs every check and closes nothing.
	DryRun bool
	// SessionsDir overrides the registry directory.
	SessionsDir string
}

// UsageExitCode is the argparse usage failure: 2, distinct from 1 (refusal) and
// 0 (closed).
const UsageExitCode = 2

// usageLine is the one-line usage argparse prints above its error and for `-h`.
const usageLine = "usage: claude-wrapper close-idle-tab [--dry-run] [--sessions-dir DIR] <session-id> [<session-id> ...]"

// longOptions are the parser's long options, the set argparse matches an
// unambiguous prefix against.
var longOptions = []string{"--dry-run", "--sessions-dir", "--help"}

// ParseArgs is `parser.parse_args()`.
//
// Parsed by hand rather than with the `flag` package on purpose: Go's flag stops
// at the first non-flag argument, so `close-idle-tab <sid> --dry-run` would leave
// `--dry-run` unparsed and silently close for real. Python's argparse accepts the
// flags in any position, and the caller's own command file writes them after the
// id, so the difference is not academic.
//
// It follows argparse's contract, because a destructive verb must never read a
// mistyped flag as a session id:
//   - an unknown option (`--dryrun`, `-x`) is a USAGE failure (2), never a
//     positional;
//   - `--opt=value` is accepted for every option, and `--dry-run=x` (an option
//     that takes no value) is a usage failure;
//   - an unambiguous long-option prefix (`--dry`, `--sess=DIR`) resolves as
//     argparse's abbreviation does;
//   - `--` ends option parsing; everything after it is positional;
//   - `--sessions-dir` needs a value and refuses one that looks like an option;
//   - `-h` / `--help` prints the usage on stdout and exits 0;
//   - a missing positional is a usage failure (2), not a refusal (1);
//   - a positional is used verbatim (argparse does not trim it).
//
// ok=false means nothing may be closed: code is the exit code to return (0 for
// help, 2 for a usage failure) and the message has already been written.
func ParseArgs(argv []string, out, errOut io.Writer) (Args, int, bool) {
	var (
		args         Args
		positional   []string
		endOfOptions bool
	)
	for i := 0; i < len(argv); i++ {
		token := argv[i]
		if endOfOptions || !isOptionToken(token) {
			positional = append(positional, token)
			continue
		}
		if token == "--" {
			endOfOptions = true
			continue
		}
		name, value, hasValue := splitOptionValue(token)
		option, ok := resolveOption(name)
		if !ok {
			return usageFailure(errOut, "unrecognized arguments: "+token)
		}
		switch option {
		case "--help":
			if hasValue {
				return usageFailure(errOut,
					"argument "+name+": ignored explicit argument '"+value+"'")
			}
			fmt.Fprintln(out, usageLine)
			return Args{}, 0, false
		case "--dry-run":
			if hasValue {
				return usageFailure(errOut,
					"argument "+name+": ignored explicit argument '"+value+"'")
			}
			args.DryRun = true
		case "--sessions-dir":
			if !hasValue {
				if i+1 >= len(argv) || isOptionToken(argv[i+1]) {
					return usageFailure(errOut, "argument "+name+": expected one argument")
				}
				i++
				value = argv[i]
			}
			args.SessionsDir = value
		}
	}
	if len(positional) == 0 {
		return usageFailure(errOut, "the following arguments are required: session_ids")
	}
	args.SessionIDs = append(args.SessionIDs, positional...)
	return args, 0, true
}

// usageFailure is argparse's exit 2: usage and the error on stderr.
func usageFailure(errOut io.Writer, message string) (Args, int, bool) {
	fmt.Fprintln(errOut, usageLine)
	fmt.Fprintf(errOut, "claude-wrapper close-idle-tab: error: %s\n", message)
	return Args{}, UsageExitCode, false
}

// isOptionToken reports whether token is option-shaped: a leading `-` and more
// than one byte. A bare `-` is a positional, as argparse treats it.
func isOptionToken(token string) bool {
	return len(token) > 1 && token[0] == '-'
}

// splitOptionValue splits `--opt=value` at the first `=`. Only long options take
// the `=` form; a single-dash token is returned whole.
func splitOptionValue(token string) (name, value string, hasValue bool) {
	if !strings.HasPrefix(token, "--") {
		return token, "", false
	}
	if name, value, found := strings.Cut(token, "="); found {
		return name, value, true
	}
	return token, "", false
}

// resolveOption maps a written option to its canonical name: an exact match
// first, then argparse's unambiguous-prefix abbreviation of a long option.
func resolveOption(name string) (string, bool) {
	if name == "-h" {
		return "--help", true
	}
	for _, option := range longOptions {
		if option == name {
			return option, true
		}
	}
	if !strings.HasPrefix(name, "--") {
		return "", false
	}
	match := ""
	for _, option := range longOptions {
		if strings.HasPrefix(option, name) {
			if match != "" {
				return "", false // ambiguous prefix, as argparse refuses it
			}
			match = option
		}
	}
	if match == "" {
		return "", false
	}
	return match, true
}
