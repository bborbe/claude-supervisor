// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package fleetlegs

import (
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"
)

// Run is `fleet-legs --digest PATH [--check | --status | --leg K --count N [--floor|--exact] | --leg L --not-run REASON]`.
func Run(argv []string, out, errOut io.Writer) int {
	var digest string
	var check, status bool
	var leg string
	var notRun string
	var notRunSet bool
	var count *int
	var floor, exact bool

	usage := func(message string) int {
		fmt.Fprintf(errOut, "usage: fleet-legs --digest DIGEST [--check | --status | --leg LEG --count N | --leg LEG --not-run REASON]\n")
		fmt.Fprintf(errOut, "fleet-legs: error: %s\n", message)
		return 2
	}

	for index := 0; index < len(argv); index++ {
		// `--flag=value` is the same argument as `--flag value`; argparse accepts both and
		// callers write both, so a parser that only understood the second spelling would
		// reject a correct invocation with "unrecognized arguments".
		name, inline, inlineSet := strings.Cut(argv[index], "=")
		// argparse refuses a token that looks like another option rather than swallowing it,
		// so `--digest --check` is a missing argument, not a path named "--check". A negative
		// number is the one token argparse still accepts as a value.
		value := func() (string, bool) {
			if inlineSet {
				return inline, true
			}
			if index+1 >= len(argv) {
				return "", false
			}
			candidate := argv[index+1]
			if candidate != "-" && strings.HasPrefix(candidate, "-") {
				if _, err := strconv.Atoi(candidate); err != nil {
					return "", false
				}
			}
			index++
			return candidate, true
		}

		switch name {
		case "--digest":
			read, ok := value()
			if !ok {
				return usage("argument --digest: expected one argument")
			}
			digest = read
		case "--check":
			check = true
		case "--status":
			status = true
		case "--leg":
			read, ok := value()
			if !ok {
				return usage("argument --leg: expected one argument")
			}
			leg = read
		case "--not-run":
			read, ok := value()
			if !ok {
				return usage("argument --not-run: expected one argument")
			}
			notRun, notRunSet = read, true
		case "--count":
			read, ok := value()
			if !ok {
				return usage("argument --count: expected one argument")
			}
			parsed, err := strconv.Atoi(read)
			if err != nil {
				return usage(fmt.Sprintf("argument --count: invalid int value: '%s'", read))
			}
			count = &parsed
		case "--floor":
			floor = true
		case "--exact":
			exact = true
		default:
			return usage("unrecognized arguments: " + argv[index])
		}
	}

	if digest == "" {
		return usage("the following arguments are required: --digest")
	}
	if !check && !status && count == nil && !notRunSet {
		return usage("one of --check, --status, --count or --not-run is required")
	}
	if status && (check || leg != "" || count != nil || notRunSet) {
		return usage("--status takes no --check, --leg, --count or --not-run")
	}
	if count != nil && notRunSet {
		return usage("--count and --not-run are mutually exclusive")
	}
	if floor && exact {
		return usage("--floor and --exact are mutually exclusive")
	}
	if check && (leg != "" || count != nil || notRunSet) {
		return usage("--check takes no --leg, --count or --not-run")
	}
	if count != nil && *count < 0 {
		return usage("--count cannot be negative — a negative reading is not a count")
	}
	reason := ""
	if notRunSet {
		reason = strings.TrimSpace(notRun)
		if reason == "" {
			return usage("--not-run needs a reason — an empty one reads as no line at all")
		}
		if strings.Contains(reason, " · ") {
			return usage("--not-run cannot contain ' · ' — that separator introduces the key " +
				"list, so the reason would be read as keys")
		}
	}

	if status {
		// BEFORE the shared read, not after it: `status` owns its own read precisely so an
		// unreadable digest renders `legs: UNKNOWN — <reason>` instead of dying on the common
		// read with no verdict at all.
		line, code := StatusLine(digest)
		fmt.Fprintln(out, line)
		return code
	}

	body, readErr := os.ReadFile(digest)
	if readErr != nil {
		fmt.Fprintf(errOut, "fleet-legs: cannot read %s: %s\n", digest, osErrorMessage(readErr))
		return ExitFailed
	}
	before, section, after := SplitSection(SplitLines(string(body)))

	if check {
		if section == nil {
			fmt.Fprintf(errOut, "fleet-legs: %s carries no %s section — the round rendered "+
				"without the acting leg's counts\n", digest, Section)
			return ExitIncomplete
		}
		entries, errors := Parse(section)
		if problems := Check(entries, errors); len(problems) > 0 {
			for _, problem := range problems {
				fmt.Fprintf(errOut, "fleet-legs: %s\n", problem)
			}
			return ExitIncomplete
		}
		fmt.Fprintf(out, "legs ok: %s carries a recorded reading for all %d keys\n", digest, len(Keys))
		return 0
	}

	legName, keys, resolved := Resolve(leg)
	if !resolved {
		fmt.Fprintf(errOut, "fleet-legs: --leg must be one of %s\n",
			strings.Join(append(append([]string{}, Keys...), "keep-alive"), ", "))
		return ExitFailed
	}

	entries, errors := Parse(section)
	if len(errors) > 0 {
		for _, line := range errors {
			fmt.Fprintf(errOut, "fleet-legs: unparseable LEGS line: '%s'\n", line)
		}
		return ExitFailed
	}

	var newBody []string
	if count != nil {
		if len(keys) != 1 {
			fmt.Fprintf(errOut, "fleet-legs: --count needs one key, not a leg — '%s' covers %s\n",
				leg, strings.Join(keys, ", "))
			return ExitFailed
		}
		key := keys[0]
		if key == FloorKey {
			// A bare dead-worker number reads as a measurement, and the scan cannot finish
			// inside its own timeout. The author must say which one it is.
			if !floor && !exact {
				fmt.Fprintf(errOut, "fleet-legs: a '%s' count needs --floor (the scan did not "+
					"finish) or --exact (it did) — a bare number reads as a measurement\n", key)
				return ExitFailed
			}
		} else if floor || exact {
			fmt.Fprintf(errOut, "fleet-legs: --floor / --exact describe the '%s' scan only, "+
				"not '%s'\n", FloorKey, key)
			return ExitFailed
		}
		newBody = Render(SetCount(entries, key, *count, floor))
	} else {
		newBody = Render(SetNotRun(entries, legName, keys, reason))
	}

	return WriteDigest(digest, before, section, after, newBody, errOut)
}
