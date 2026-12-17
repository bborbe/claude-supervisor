// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package whoneedsmyhelp

import (
	"context"
	"fmt"
	"io"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

const progName = "who-needs-my-help"

const usageLine = "usage: who-needs-my-help [-h] [--stuck-min STUCK_MIN]\n"

const helpText = usageLine + "\noptions:\n" +
	"  -h, --help            show this help message and exit\n" +
	"  --stuck-min STUCK_MIN\n" +
	"                        accepted for parity with the sibling; unused by the\n" +
	"                        sweep\n"

// refusalMarker is the machine-readable refusal token written to stdout.
const refusalMarker = "WHO-NEEDS-MY-HELP-REFUSED"

// parseResult is what the argparse-like parser answers.
type parseResult struct {
	stuckMin int
	help     bool
	errMsg   string
}

// Run executes `claude-wrapper who-needs-my-help`.
func Run(ctx context.Context, argv []string, stdout, stderr io.Writer) int {
	parsed := parseArgs(argv)
	if parsed.help {
		fmt.Fprint(stdout, helpText)
		return 0
	}
	if parsed.errMsg != "" {
		fmt.Fprint(stderr, usageLine)
		fmt.Fprintf(stderr, "%s: error: %s\n", progName, parsed.errMsg)
		return 2
	}
	cfg := ConfigFromEnv()
	engine := newEngine(cfg)
	sweep, failure := engine.sweepLive(ctx)
	if failure != "" {
		return refuse(stdout, stderr, paneReadRefusal(failure))
	}
	fmt.Fprint(stdout, renderSweep(sweep))
	return 0
}

// refuse prints the refusal on both streams and returns exit 1.
func refuse(stdout, stderr io.Writer, reason string) int {
	fmt.Fprintf(stdout, "%s: %s\n", refusalMarker, reason)
	fmt.Fprintf(stderr, "who-needs-my-help: %s\n", reason)
	return 1
}

// parseArgs mirrors argparse for the one optional flag and -h/--help.
func parseArgs(argv []string) parseResult {
	result := parseResult{stuckMin: 20}
	unrecognized := make([]string, 0)
	afterDash := false
	for index := 0; index < len(argv); index++ {
		arg := argv[index]
		if afterDash {
			unrecognized = append(unrecognized, arg)
			continue
		}
		if arg == "--" {
			unrecognized = append(unrecognized, arg)
			afterDash = true
			continue
		}
		if strings.HasPrefix(arg, "--") {
			next, consumed, done := parseLongArg(argv, index, &result)
			if done {
				return result
			}
			if consumed {
				index = next
				continue
			}
			unrecognized = append(unrecognized, arg)
			continue
		}
		if strings.HasPrefix(arg, "-") && arg != "-" {
			if arg == "-h" {
				result.help = true
				return result
			}
			unrecognized = append(unrecognized, arg)
			continue
		}
		unrecognized = append(unrecognized, arg)
	}
	if len(unrecognized) > 0 {
		result.errMsg = "unrecognized arguments: " + strings.Join(unrecognized, " ")
	}
	return result
}

// parseLongArg handles one --long option; it returns the new argv index when it
// consumed a following value, and done=true when parsing must stop.
func parseLongArg(argv []string, index int, result *parseResult) (int, bool, bool) {
	arg := argv[index]
	name, value, hasValue := cutLong(arg)
	matched, ok := matchLongOption(name)
	if !ok {
		return index, false, false
	}
	switch matched {
	case "help":
		if hasValue {
			result.errMsg = fmt.Sprintf("argument --help: ignored explicit argument '%s'", value)
			return index, false, true
		}
		result.help = true
		return index, false, true
	case "stuck-min":
		if !hasValue {
			if index+1 >= len(argv) || optionLike(argv[index+1]) {
				result.errMsg = "argument --stuck-min: expected one argument"
				return index, false, true
			}
			index++
			value = argv[index]
		}
		parsed, ok := parsePyInt(value)
		if !ok {
			result.errMsg = fmt.Sprintf("argument --stuck-min: invalid int value: '%s'", value)
			return index, false, true
		}
		result.stuckMin = parsed
		return index, true, false
	}
	return index, false, false
}

// cutLong splits `--name=value` into its name and value.
func cutLong(arg string) (string, string, bool) {
	body := strings.TrimPrefix(arg, "--")
	if equals := strings.Index(body, "="); equals >= 0 {
		return body[:equals], body[equals+1:], true
	}
	return body, "", false
}

// matchLongOption resolves a long option by exact name or unique prefix.
func matchLongOption(name string) (string, bool) {
	if name == "" {
		return "", false
	}
	candidates := make([]string, 0)
	for _, option := range []string{"help", "stuck-min"} {
		if option == name {
			return option, true
		}
		if strings.HasPrefix(option, name) {
			candidates = append(candidates, option)
		}
	}
	if len(candidates) == 1 {
		return candidates[0], true
	}
	return "", false
}

// optionLike mirrors argparse's test for whether a token is an option rather
// than a negative-number value.
func optionLike(token string) bool {
	if token == "--" || token == "-" {
		return true
	}
	if strings.HasPrefix(token, "--") {
		return true
	}
	if len(token) > 1 && token[0] == '-' {
		r, _ := utf8.DecodeRuneInString(token[1:])
		return !(unicode.IsDigit(r) || r == '.')
	}
	return false
}

// parsePyInt parses the int() spellings argparse accepts.
func parsePyInt(value string) (int, bool) {
	trimmed := strings.TrimSpace(value)
	if trimmed == "" {
		return 0, false
	}
	trimmed = strings.ReplaceAll(trimmed, "_", "")
	parsed, err := strconv.ParseInt(trimmed, 10, 64)
	if err != nil {
		return 0, false
	}
	return int(parsed), true
}
