// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package parknudge

import (
	"fmt"
	"strings"
)

// defaultWaits is the placeholder used when the reading names no waiting event.
const defaultWaits = "the machine event your panel names"

// NudgeText renders the message the round sends to one selected session.
//
// ⚠️ **SHELL quoting, not JSON quoting.** The task name is vault-derived and is
// interpolated into commands the RECIPIENT runs. `json.dumps` produces
// `"Cost $5 cleanup"`, and inside double quotes bash still expands `$`, `$(…)` and
// backticks — so a real title either silently corrupts the command (`$5` becomes an
// empty positional) or executes as command substitution in their shell.
// `ShellQuote` is the repo's convention for exactly this.
func NudgeText(row Row, minutes, limitMin int, exitScript, parkEventPath, taskName string) string {
	waits := row.WaitsOn
	if waits == "" {
		waits = defaultWaits
	}
	task := ShellQuote(taskName)
	var b strings.Builder
	fmt.Fprintf(&b, "PARK NOW: you have sat `watching` %d min (limit %d min) on: %s. ", minutes, limitMin, waits)
	fmt.Fprintf(&b, "A machine wait over %d min parks and exits; it never holds a slot. ", limitMin)
	fmt.Fprintf(&b, "(a) Register the wait: `python3 %s register --task %s ", parkEventPath, task)
	b.WriteString(`--event "<the event you wait on>" --recheck "<re-check TIME, ISO-8601 with offset, `)
	b.WriteString(`e.g. 2026-11-04T23:45:00+01:00>"` + "`" + ". ")
	b.WriteString("(b) Set `defer_date` to that re-check TIME with its offset: register writes it; confirm with ")
	fmt.Fprintf(&b, "`vault-cli task get %s defer_date`, and if it is not that instant run ", task)
	fmt.Fprintf(&b, "`vault-cli task set %s defer_date \"<same ISO-8601 instant>\"`. Never a bare date. ", task)
	fmt.Fprintf(&b, "(c) Stop your watcher, then free the slot with `python3 %s` as your last call.", exitScript)
	return b.String()
}

// shellSafeChars are the characters a POSIX shell reads literally.
const shellSafeChars = "@%+=:,./-_"

// ShellQuote returns s quoted so a POSIX shell reads it as one literal word.
//
// It mirrors Python's `shlex.quote`: a string made only of safe characters is
// returned unchanged; anything else is wrapped in single quotes with each embedded
// single quote closed, escaped and reopened. This is the difference between a
// vault-authored title reaching the recipient intact and reaching it with `$5`
// expanded away.
func ShellQuote(s string) string {
	if s == "" {
		return "''"
	}
	safe := true
	for _, r := range s {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') {
			continue
		}
		if strings.ContainsRune(shellSafeChars, r) {
			continue
		}
		safe = false
		break
	}
	if safe {
		return s
	}
	return "'" + strings.ReplaceAll(s, "'", `'"'"'`) + "'"
}
