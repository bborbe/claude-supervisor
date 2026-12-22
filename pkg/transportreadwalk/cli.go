// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package transportreadwalk

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/bborbe/claude-supervisor/pkg"
)

// progName is argparse's `prog` when the script was run as
// `python3 scripts/transport-read-walk.py`; the usage and error lines carry it.
const progName = "transport-read-walk.py"

// usageLine is argparse's usage line for the script's two options.
const usageLine = "usage: transport-read-walk.py [-h] [--json]"

// helpText is argparse's `-h` output, captured from the Python script; the
// usage sentence names the Go subcommand, since the script is deleted.
const helpText = "usage: transport-read-walk.py [-h] [--json]\n" +
	"\n" +
	"Call-graph walk from every transport call site to its in-repo callers, to\n" +
	"closure. The second of the two independent enumeration mechanisms in the\n" +
	"transport-read audit (the first is a grep for the transport call shapes). Any\n" +
	"read one mechanism reaches and the other misses is a disagreement the audit\n" +
	"must name rather than average away. Why a walk at all: a transport call site\n" +
	"is not a read site. `who-needs-me.py`'s `panes()` wraps `wezterm_panes()`, and\n" +
	"`fleet-board.py` consumes `panes()` — so the caller that renders a false empty\n" +
	"is *two* hops from the subprocess. A one-hop walk reaches the wrapper and\n" +
	"stops; this one iterates to closure. Usage: claude-wrapper transport-read-\n" +
	"walk # human-readable edge list claude-wrapper transport-read-walk\n" +
	"--json # machine-readable\n" +
	"\n" +
	"options:\n" +
	"  -h, --help  show this help message and exit\n" +
	"  --json      emit JSON\n"

// scriptsDirEnv overrides the directory the walk reads; tests and the live-tree
// check point it at a checkout instead of the deployed marketplace clone.
const scriptsDirEnv = "TRANSPORT_READ_WALK_SCRIPTS_DIR"

// Run is `claude-wrapper transport-read-walk [--json]`.
//
// The arguments, stdout, stderr and exit codes reproduce the Python script:
// `--json` emits the machine-readable report, the default emits the
// human-readable edge list, `-h`/`--help` prints argparse's help, and an
// unknown argument is a usage error on stderr with exit 2.
func Run(ctx context.Context, argv []string, out, errOut io.Writer) int {
	jsonOut, done, code := parseArgs(argv, out, errOut)
	if done {
		return code
	}
	report, err := Build(ctx, scriptsDir())
	if err != nil {
		fmt.Fprintf(errOut, "transport-read-walk: %s\n", err)
		return 1
	}
	if jsonOut {
		if writeErr := writeJSON(out, report); writeErr != nil {
			fmt.Fprintf(errOut, "transport-read-walk: %s\n", writeErr)
			return 1
		}
		return 0
	}
	if writeErr := writeText(out, report); writeErr != nil {
		fmt.Fprintf(errOut, "transport-read-walk: %s\n", writeErr)
		return 1
	}
	return 0
}

// parseArgs parses argv the way argparse does for `--json` and `-h/--help`.
// done=true means Run returns code immediately (help or usage error).
func parseArgs(argv []string, out, errOut io.Writer) (jsonOut, done bool, code int) {
	var unknown []string
	for _, arg := range argv {
		handled, stop, stopCode := handleArg(arg, &jsonOut, out, errOut)
		if stop {
			return false, true, stopCode
		}
		if !handled {
			unknown = append(unknown, arg)
		}
	}
	if len(unknown) > 0 {
		usageError(errOut, "unrecognized arguments: "+strings.Join(unknown, " "))
		return false, true, 2
	}
	return jsonOut, false, 0
}

// handleArg handles one argument: an option returns handled=true, and help or a
// usage error also returns stop=true with the exit code.
func handleArg(arg string, jsonOut *bool, out, errOut io.Writer) (bool, bool, int) {
	if arg == "-h" || arg == "--help" {
		fmt.Fprint(out, helpText)
		return true, true, 0
	}
	if !strings.HasPrefix(arg, "--") {
		return false, false, 0
	}
	name, value, hasValue := strings.Cut(arg, "=")
	switch resolveLong(name) {
	case "--help":
		fmt.Fprint(out, helpText)
		return true, true, 0
	case "--json":
		if hasValue {
			usageError(errOut,
				fmt.Sprintf("argument --json: ignored explicit argument '%s'", value))
			return true, true, 2
		}
		*jsonOut = true
		return true, false, 0
	}
	return false, false, 0
}

// resolveLong resolves a long option name, including argparse's unambiguous
// prefix abbreviations; "" means unrecognized or ambiguous.
func resolveLong(name string) string {
	options := []string{"--help", "--json"}
	for _, option := range options {
		if option == name {
			return option
		}
	}
	matched := ""
	for _, option := range options {
		if strings.HasPrefix(option, name) {
			if matched != "" {
				return ""
			}
			matched = option
		}
	}
	return matched
}

// usageError prints argparse's usage line and error line to errOut.
func usageError(errOut io.Writer, message string) {
	fmt.Fprintln(errOut, usageLine)
	fmt.Fprintf(errOut, "%s: error: %s\n", progName, message)
}

// scriptsDir resolves the directory the walk reads: the env override when set,
// else the deployed marketplace scripts directory (where the Python script
// lived when invoked from `scripts/`).
func scriptsDir() string {
	if dir := os.Getenv(scriptsDirEnv); dir != "" {
		return dir
	}
	return expandHome(pkg.SupervisorScriptsDir)
}

// expandHome expands a leading `~/` against the user's home directory.
func expandHome(path string) string {
	if path == "~" || strings.HasPrefix(path, "~/") {
		home, err := os.UserHomeDir()
		if err == nil {
			return filepath.Join(home, strings.TrimPrefix(path, "~"))
		}
	}
	return path
}
