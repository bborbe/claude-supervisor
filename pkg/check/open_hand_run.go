// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package check

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
)

// openHandRunCommand is the one file checked.
const openHandRunCommand = "commands/open.md"

// openHandRunForbidden are every way the file used to spawn; any reappearance is the regression.
var openHandRunForbidden = []struct {
	needle string
	why    string
}{
	{"wezterm cli spawn", "a hand-run tab spawn — the endpoint picks the window"},
	{"spawn_agent", "a hand-run headless spawn — the endpoint owns the probe and the caps"},
	{"--hand-run", "the manager/topic spawn recipe — the endpoint owns the ceiling"},
	{"topic-spawn.py", "a hand-run topic manager open"},
	{"manager-launcher.py", "a hand-run goal manager open"},
	{"\"Agents\"", "a window that does not exist — removed from ~/.config/wezterm 2026-11-12"},
}

// openHandRunRequired is the endpoint call that replaced them; at least one must be present.
var openHandRunRequired = []string{"api/1.0/open", "open_rows"}

// runOpenHandRun ports check-open-hand-run.py: `/supervisor:open` must be a thin caller of
// the open endpoint, never hand-running a spawn itself. Failures print to stdout (as the Python).
func runOpenHandRun(root string, _ []string, stdout, _ io.Writer) int {
	data, err := os.ReadFile(filepath.Join(root, openHandRunCommand))
	if err != nil {
		fmt.Fprintf(stdout, "open-hand-run FAILED: %s is missing\n", openHandRunCommand)
		return 1
	}
	text := string(data)
	var problems []string
	for _, f := range openHandRunForbidden {
		if strings.Contains(text, f.needle) {
			problems = append(problems, fmt.Sprintf("carries `%s` — %s", f.needle, f.why))
		}
	}
	hasEndpoint := false
	for _, needle := range openHandRunRequired {
		if strings.Contains(text, needle) {
			hasEndpoint = true
			break
		}
	}
	if !hasEndpoint {
		problems = append(problems,
			"names neither `api/1.0/open` nor `open_rows` — the command has no route to the "+
				"endpoint, so whatever it does instead is a hand-run")
	}
	if len(problems) > 0 {
		fmt.Fprintf(stdout, "open-hand-run FAILED: %d problem(s)\n", len(problems))
		for _, p := range problems {
			fmt.Fprintf(stdout, "  - commands/open.md: %s\n", p)
		}
		return 1
	}
	fmt.Fprintln(stdout, "open-hand-run OK: commands/open.md is a thin caller of the open endpoint")
	return 0
}
