// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package causeresolve

import (
	"encoding/json"
	"fmt"
	"io"
	"strconv"
	"strings"
)

// Run is `cause-resolve --session SID [--sessions-root DIR] [--ledger FILE] [--json]`.
func Run(argv []string, out, errOut io.Writer) int {
	session := ""
	sessionsRoot := DefaultSessionsRoot()
	ledger := ""
	ledgerSet := false
	jsonOut := false

	usage := func(message string) int {
		fmt.Fprintf(errOut, "usage: cause-resolve [-h] --session SESSION [--sessions-root SESSIONS_ROOT] [--ledger LEDGER] [--json]\n")
		fmt.Fprintf(errOut, "cause-resolve: error: %s\n", message)
		return 2
	}

	for index := 0; index < len(argv); index++ {
		name, inline, inlineSet := strings.Cut(argv[index], "=")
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
		case "--session":
			read, ok := value()
			if !ok {
				return usage("argument --session: expected one argument")
			}
			session = read
		case "--sessions-root":
			read, ok := value()
			if !ok {
				return usage("argument --sessions-root: expected one argument")
			}
			sessionsRoot = read
		case "--ledger":
			read, ok := value()
			if !ok {
				return usage("argument --ledger: expected one argument")
			}
			ledger, ledgerSet = read, true
		case "--json":
			jsonOut = true
		default:
			return usage("unrecognized arguments: " + argv[index])
		}
	}

	if session == "" {
		return usage("the following arguments are required: --session")
	}
	if !ledgerSet {
		ledger = DefaultLedger()
	}

	result := Resolve(session, sessionsRoot, ledger)

	if jsonOut {
		// A map, not the struct: Python dumps with `sort_keys=True`, and a struct would
		// emit field order instead.
		payload := map[string]any{
			"sid":         result.Sid,
			"verdict":     result.Verdict,
			"cause":       result.Cause,
			"line":        result.Line,
			"reason":      result.Reason,
			"ledger":      result.Ledger,
			"events_path": result.EventsPath,
		}
		body, err := json.MarshalIndent(payload, "", "  ")
		if err != nil {
			fmt.Fprintf(errOut, "cause-resolve: cannot encode the verdict: %v\n", err)
			return 1
		}
		fmt.Fprintln(out, string(body))
		return 0
	}

	fmt.Fprintln(out, Render(result))
	return 0
}
