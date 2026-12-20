// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package goalstall

import (
	"context"
	"fmt"
	"io"
	"os"
	"strings"
	"time"
)

// runCardMode parses `goal-stall card` and posts (or reports) the one card.
func runCardMode(
	ctx context.Context,
	argv []string,
	out, errOut io.Writer,
	now func() time.Time,
) int {
	opts, code, ok := parseCardArgs(argv, out, errOut)
	if !ok {
		return code
	}
	if strings.TrimSpace(opts.producerID) == "" {
		opts.producerID = strings.TrimSpace(os.Getenv("CLAUDE_CODE_SESSION_ID"))
	}
	if opts.producerID == "" {
		return usageError(errOut, "the following arguments are required: --producer-id (or CLAUDE_CODE_SESSION_ID)")
	}
	opts.storeURL = StoreURL(opts.storeURL, os.LookupEnv)
	return runCard(ctx, opts, now().UTC(), out, errOut)
}

// parseCardArgs parses the card-mode flags. ok=false carries the exit code.
func parseCardArgs(argv []string, out, errOut io.Writer) (cardOptions, int, bool) {
	var opts cardOptions
	for i := 0; i < len(argv); i++ {
		token := argv[i]
		if isHelp(token) {
			fmt.Fprintln(out, usageLine)
			return opts, ExitOK, false
		}
		name, inline, inlineSet := strings.Cut(token, "=")
		if name == "--json" {
			if inlineSet {
				return opts, usageError(errOut, "unrecognized arguments: "+token), false
			}
			opts.asJSON = true
			continue
		}
		if !isCardFlag(name) {
			return opts, usageError(errOut, "unrecognized arguments: "+token), false
		}
		value, ok := flagValue(argv, &i, inline, inlineSet)
		if !ok {
			return opts, usageError(errOut, "argument "+name+": expected one argument"), false
		}
		applyCardFlag(&opts, name, value)
	}
	if code, ok := validateCardArgs(opts, errOut); !ok {
		return opts, code, false
	}
	return opts, ExitOK, true
}

func isCardFlag(name string) bool {
	switch name {
	case "--subject", "--criterion", "--payload", "--context", "--option",
		"--recommend", "--producer-id", "--store-url":
		return true
	}
	return false
}

func applyCardFlag(opts *cardOptions, name, value string) {
	switch name {
	case "--subject":
		opts.subject = value
	case "--criterion":
		opts.criterion = value
	case "--payload":
		opts.payload = value
	case "--context":
		opts.context = value
	case "--option":
		opts.options = append(opts.options, value)
	case "--recommend":
		opts.recommend = value
	case "--producer-id":
		opts.producerID = value
	case "--store-url":
		opts.storeURL = value
	}
}

func validateCardArgs(opts cardOptions, errOut io.Writer) (int, bool) {
	missing := make([]string, 0, 3)
	if strings.TrimSpace(opts.subject) == "" {
		missing = append(missing, "--subject")
	}
	if strings.TrimSpace(opts.criterion) == "" {
		missing = append(missing, "--criterion")
	}
	if strings.TrimSpace(opts.payload) == "" {
		missing = append(missing, "--payload")
	}
	if len(missing) > 0 {
		return usageError(errOut,
			"the following arguments are required: "+strings.Join(missing, ", ")), false
	}
	if len(opts.options) == 0 {
		return usageError(errOut,
			"at least one --option is required — a pick card needs selectable labels"), false
	}
	if opts.recommend != "" && !containsLabel(opts.options, opts.recommend) {
		return usageError(errOut,
			"--recommend "+fmt.Sprintf("%q", opts.recommend)+" is not one of the --option labels"), false
	}
	return ExitOK, true
}

func containsLabel(labels []string, want string) bool {
	for _, label := range labels {
		if label == want {
			return true
		}
	}
	return false
}
