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
	var leg, notRun string
	var count *int
	var floor, exact bool

	usage := func(message string) int {
		fmt.Fprintf(errOut, "usage: fleet-legs --digest DIGEST [--check | --status | --leg LEG --count N | --leg LEG --not-run REASON]\n")
		fmt.Fprintf(errOut, "fleet-legs: error: %s\n", message)
		return 2
	}

	for index := 0; index < len(argv); index++ {
		switch argv[index] {
		case "--digest":
			if index+1 < len(argv) {
				digest = argv[index+1]
				index++
			}
		case "--check":
			check = true
		case "--status":
			status = true
		case "--leg":
			if index+1 < len(argv) {
				leg = argv[index+1]
				index++
			}
		case "--not-run":
			if index+1 < len(argv) {
				notRun = argv[index+1]
				index++
			}
		case "--count":
			if index+1 < len(argv) {
				value, err := strconv.Atoi(argv[index+1])
				if err != nil {
					return usage("argument --count: invalid int value")
				}
				count = &value
				index++
			}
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
	if !check && !status && count == nil && notRun == "" {
		return usage("one of --check, --status, --count or --not-run is required")
	}
	if status && (check || leg != "" || count != nil || notRun != "") {
		return usage("--status takes no --check, --leg, --count or --not-run")
	}
	if count != nil && notRun != "" {
		return usage("--count and --not-run are mutually exclusive")
	}
	if floor && exact {
		return usage("--floor and --exact are mutually exclusive")
	}
	if check && (leg != "" || count != nil || notRun != "") {
		return usage("--check takes no --leg, --count or --not-run")
	}
	if count != nil && *count < 0 {
		return usage("--count cannot be negative — a negative reading is not a count")
	}
	reason := ""
	if notRun != "" {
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
