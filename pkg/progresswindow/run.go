// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package progresswindow

import (
	"errors"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/bborbe/claude-supervisor/pkg"
)

// vaultAPIURLFromEnv resolves the vault-api root the way cmd/close-worker does:
// VAULT_API_URL overrides the local index's default.
func vaultAPIURLFromEnv() string {
	if value := strings.TrimSpace(os.Getenv("VAULT_API_URL")); value != "" {
		return value
	}
	return pkg.DefaultVaultAPIURL
}

const usageLine = "usage: claude-wrapper progress-window [-h] --session SESSION --anchor ANCHOR [--since SINCE] [--until UNTIL] [--coverage COVERAGE] [--claim CLAIM] [--json]"

func usageError(errOut io.Writer, message string) int {
	fmt.Fprintln(errOut, usageLine)
	fmt.Fprintln(errOut, "claude-wrapper progress-window: error: "+message)
	return 2
}

func optionTarget(opts *Options, name string) *string {
	switch name {
	case "--session":
		return &opts.Session
	case "--anchor":
		return &opts.Anchor
	case "--since":
		return &opts.Since
	case "--until":
		return &opts.Until
	case "--coverage":
		return &opts.Coverage
	case "--claim":
		return &opts.Claim
	case "--now":
		return &opts.Now
	}
	return nil
}

func parseArgs(argv []string, out, errOut io.Writer) (Options, int, bool) {
	var opts Options
	seen := map[string]bool{}
	for i := 0; i < len(argv); i++ {
		token := argv[i]
		if token == "-h" || token == "--help" {
			fmt.Fprintln(out, usageLine)
			return opts, 0, false
		}
		if token == "--json" {
			opts.JSON = true
			continue
		}
		name, inline, inlineSet := strings.Cut(token, "=")
		target := optionTarget(&opts, name)
		if target == nil {
			return opts, usageError(errOut, "unrecognized arguments: "+strings.Join(argv[i:], " ")), false
		}
		if inlineSet {
			*target = inline
		} else if i+1 >= len(argv) || strings.HasPrefix(argv[i+1], "-") {
			return opts, usageError(errOut, "argument "+name+": expected one argument"), false
		} else {
			i++
			*target = argv[i]
		}
		seen[name] = true
	}
	if !seen["--session"] || !seen["--anchor"] {
		return opts, usageError(errOut, "the following arguments are required: "+missingRequired(seen)), false
	}
	return opts, OK, true
}

func missingRequired(seen map[string]bool) string {
	if !seen["--session"] && !seen["--anchor"] {
		return "--session, --anchor"
	}
	if !seen["--session"] {
		return "--session"
	}
	return "--anchor"
}

// Run executes the progress-window command.
func Run(argv []string, out, errOut io.Writer) int {
	opts, exit, ok := parseArgs(argv, out, errOut)
	if !ok {
		return exit
	}
	opts.VaultAPI = pkg.VaultAPIClientFromEnv(vaultAPIURLFromEnv())
	report, err := Measure(opts)
	if err != nil {
		return reportUnknown(opts, err, out, errOut)
	}
	if opts.JSON {
		body, marshalErr := MarshalIndent(report)
		if marshalErr != nil {
			fmt.Fprintln(errOut, "UNKNOWN: "+marshalErr.Error())
			return UnknownExit
		}
		fmt.Fprintln(out, body)
		return OK
	}
	fmt.Fprintln(out, report.Block)
	return OK
}

func reportUnknown(opts Options, err error, out, errOut io.Writer) int {
	var unknown *UnknownError
	if !errors.As(err, &unknown) {
		unknown = &UnknownError{Message: err.Error()}
	}
	unknownReport := UnknownReport{
		Session: opts.Session, Anchor: opts.Anchor,
		Since: optionalString(opts.Since), Until: optionalString(opts.Until),
		Verdict: "UNKNOWN", Reason: unknown.Message, ShortPath: false,
	}
	fmt.Fprintln(errOut, "UNKNOWN: "+unknown.Message)
	if opts.JSON {
		body, marshalErr := MarshalIndent(unknownReport)
		if marshalErr != nil {
			return UnknownExit
		}
		fmt.Fprintln(out, body)
		return UnknownExit
	}
	fmt.Fprintln(out, "⏱ Window: UNKNOWN — "+unknown.Message)
	return UnknownExit
}

func optionalString(value string) *string {
	if value == "" {
		return nil
	}
	return &value
}
