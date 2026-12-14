// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package main

import (
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/bborbe/claude-supervisor/pkg/closerverdict"
)

// init registers the `claude-wrapper closer-verdict` subcommand — the drive leg's
// class→verdict seam ported from `scripts/closer-verdict.py`. It prints one line,
// `<verdict>  <reason>`, and always exits 0 for a recognised class; an unknown
// class exits 2 with the accepted vocabulary, because a typo there would otherwise
// read as a confident verdict.
func init() {
	registerSubcommand("closer-verdict", func(argv []string) int {
		return runCloserVerdict(argv, os.Stdout, os.Stderr, func(session string) string {
			return closerverdict.WaitVerdictFor("", session)
		})
	})
}

// runCloserVerdict reproduces `closer-verdict.py`'s argparse contract: `--class` is
// required, `--closer` and `--session` are optional, and both the `--flag value`
// and `--flag=value` forms are accepted.
//
// waitFor resolves a session's declared-wait verdict; it is injected so the parity
// test can replay the Python's stubbed store without touching the operator's.
func runCloserVerdict(
	argv []string,
	out, errOut io.Writer,
	waitFor func(session string) string,
) int {
	class, closer, session, err := parseCloserVerdictArgs(argv)
	if err != nil {
		fmt.Fprintln(errOut, err)
		return 2
	}
	if !closerverdict.Known(class) {
		fmt.Fprintf(errOut, "unknown class '%s' — expected one of: %s\n",
			class, strings.Join(closerverdict.Classes(), ", "))
		return 2
	}
	waitVerdict := ""
	if class == closerverdict.ClassParkedWait && session != "" {
		waitVerdict = waitFor(session)
	}
	word, reason := closerverdict.Verdict(class, waitVerdict)
	if closer != "" {
		reason = reason + " · closer: " + flattenCloser(closer)
	}
	fmt.Fprintf(out, "%s  %s\n", word, reason)
	return 0
}

// parseCloserVerdictArgs reads the three flags, mirroring argparse: an unknown flag
// or a missing value is an error, and `--class` is required.
func parseCloserVerdictArgs(argv []string) (class, closer, session string, err error) {
	seen := map[string]bool{}
	for index := 0; index < len(argv); index++ {
		arg := argv[index]
		name, value, hasValue := arg, "", false
		if eq := strings.IndexByte(arg, '='); eq >= 0 && strings.HasPrefix(arg, "--") {
			name, value, hasValue = arg[:eq], arg[eq+1:], true
		}
		switch name {
		case "--class", "--closer", "--session":
			if !hasValue {
				if index+1 >= len(argv) {
					return "", "", "", fmt.Errorf("argument %s: expected one argument", name)
				}
				index++
				value = argv[index]
			}
			switch name {
			case "--class":
				class = value
			case "--closer":
				closer = value
			case "--session":
				session = value
			}
			seen[name] = true
		default:
			return "", "", "", fmt.Errorf("unrecognized arguments: %s", arg)
		}
	}
	if !seen["--class"] {
		return "", "", "", fmt.Errorf("the following arguments are required: --class")
	}
	return class, closer, session, nil
}

// flattenCloser collapses whitespace, strips control characters, then truncates to
// 120 runes — the Python's one-line echo, which must not be able to forge a second
// output line or leave a dangling ANSI escape.
func flattenCloser(closer string) string {
	flat := strings.Join(strings.Fields(closer), " ")
	clean := make([]rune, 0, len(flat))
	for _, r := range flat {
		if r >= ' ' && r != 0x7f {
			clean = append(clean, r)
		}
	}
	if len(clean) > 120 {
		clean = clean[:120]
	}
	return string(clean)
}
