// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package check

import (
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
)

const (
	// driveLedgerDrive is the one file allowed to name the script.
	driveLedgerDrive = "agents/fleet-drive.md"

	// driveLedgerCommand is the call the agent must make: the Go subcommand that
	// replaced `scripts/drive-ledger.py` on 2026-12-11, arguments and stdout
	// identical. The script is gone, so the check keys on the command now.
	driveLedgerCommand = "claude-wrapper drive-ledger"

	// driveLedgerGoHome is the subcommand's Go home. Its presence is the analogue of
	// the old `scripts/drive-ledger.py` existence limb: a body naming a command with
	// no implementation behind it is the failure that limb existed to catch.
	driveLedgerGoHome = "pkg/driveledger/driveledger.go"

	// driveLedgerMinMentions is a read and a write.
	driveLedgerMinMentions = 2

	// driveLedgerPathLiteral is allowed exactly once -- in the rendered `LEDGER ...` line.
	driveLedgerPathLiteral = "ledger.json"

	// driveLedgerPathMentionsAllowed is how many times that literal may appear.
	driveLedgerPathMentionsAllowed = 1
)

// driveLedgerInlineInterpreter is an inline interpreter, in the `grep -E` spelling the
// Python docstring quotes.
var driveLedgerInlineInterpreter = regexp.MustCompile(
	`(^|[^A-Za-z0-9_])(jq|tee)([^A-Za-z0-9_]|$)|python3? -c|python3? <<`,
)

// driveLedgerLedger matches a line that is about this ledger.
var driveLedgerLedger = regexp.MustCompile(`(?i)ledger`)

// driveLedgerWhole renders token as a whole word in the POSIX-safe spelling the Python
// uses everywhere. Deliberately not `\b`: a `\b` pattern lifted into a `git grep -E` sweep
// matches nothing and reports a clean tree.
func driveLedgerWhole(token string) string {
	return `(^|[^A-Za-z0-9_])` + token + `([^A-Za-z0-9_]|$)`
}

// driveLedgerWriteSignal is evidence of WRITING the ledger. Without it the rule flags the
// prohibition that names the forbidden tools, which is the one line most obviously not
// committing the offence. The redirect is `\s>` and not a bare `>`: this file is full of
// `<n>`, `<ts>` and `<SECTION>` placeholders whose closing bracket a bare `>` matches.
var driveLedgerWriteSignal = regexp.MustCompile(
	`\s>` +
		`|\|\s*tee([^A-Za-z0-9_]|$)` +
		`|` + driveLedgerWhole("sponge") +
		`|` + driveLedgerWhole(`json\.dump`) +
		`|` + driveLedgerWhole(`os\.replace`) +
		// No trailing boundary here, deliberately: `shutil.copyfile` and `shutil.movefile`
		// are writes too, and a trailing boundary would reject them because `copy` is
		// followed by `f`.
		`|(^|[^A-Za-z0-9_])shutil\.(copy|move)` +
		`|\.write\(`,
)

// driveLedgerMarkdownFiles returns every agent and command body, `commands/steps/*.md`
// included, sorted by path.
func driveLedgerMarkdownFiles(root string) ([]string, error) {
	var paths []string

	agents, err := filepath.Glob(filepath.Join(root, "agents", "*.md"))
	if err != nil {
		return nil, err
	}
	paths = append(paths, agents...)

	commands := filepath.Join(root, "commands")
	walkErr := filepath.WalkDir(commands, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if !d.IsDir() && strings.HasSuffix(p, ".md") {
			paths = append(paths, p)
		}
		return nil
	})
	if walkErr != nil && !os.IsNotExist(walkErr) {
		return nil, walkErr
	}

	sort.Strings(paths)
	return paths, nil
}

// runDriveLedgerWrites keeps the fleet-drive ledger's single writer one command. It reads
// what the files say: a `claude-wrapper drive-ledger` with no implementation behind it, or an
// agent that shells out to jq anyway, passes here and fails at runtime.
func runDriveLedgerWrites(root string, _ []string, stdout, stderr io.Writer) int {
	var failures []string

	files, err := driveLedgerMarkdownFiles(root)
	if err != nil {
		fmt.Fprintln(stderr, "check-drive-ledger-writes: FAIL")
		fmt.Fprintf(stderr, "  - cannot list markdown under %s/agents or %s/commands: %v\n", root, root, err)
		return 1
	}

	// A scan that found no files must not read as a clean sweep. An empty glob means the
	// root is wrong, which is a different failure from "nothing matched".
	if len(files) == 0 {
		fmt.Fprintln(stderr, "check-drive-ledger-writes: FAIL")
		fmt.Fprintf(stderr,
			"  - no markdown under %s/agents or %s/commands -- the scan root is wrong, "+
				"not the tree clean\n", root, root)
		return 1
	}

	drivePath := filepath.Join(root, driveLedgerDrive)
	driveData, readErr := os.ReadFile(drivePath)
	if readErr != nil {
		fmt.Fprintln(stderr, "check-drive-ledger-writes: FAIL")
		fmt.Fprintf(stderr, "  - %s does not exist -- the drive leg has no body to check\n", driveLedgerDrive)
		return 1
	}
	driveBody := string(driveData)

	// (d) the callee exists. Checked BEFORE the mention count, because a name is exactly
	// what the mention count cannot tell from a working call.
	if _, statErr := os.Stat(filepath.Join(root, driveLedgerGoHome)); statErr != nil {
		failures = append(failures, fmt.Sprintf(
			"%s names `%s` but %s does not exist -- the drive leg would run a "+
				"command that is not there, and the mention count below would still be green",
			driveLedgerDrive, driveLedgerCommand, driveLedgerGoHome))
	}

	// (a) the command is actually wired in.
	mentions := strings.Count(driveBody, driveLedgerCommand)
	if mentions < driveLedgerMinMentions {
		failures = append(failures, fmt.Sprintf(
			"%s names `%s` %d time(s), fewer than the %d a read and a write need -- the "+
				"ledger is being written some other way",
			driveLedgerDrive, driveLedgerCommand, mentions, driveLedgerMinMentions))
	}

	// (b) exactly one path literal, and it is the report line.
	type hit struct {
		name  string
		count int
	}
	var hits []hit
	for _, path := range files {
		data, fileErr := os.ReadFile(path)
		if fileErr != nil {
			failures = append(failures, fmt.Sprintf("%s: %v", driveLedgerRel(root, path), fileErr))
			continue
		}
		if count := strings.Count(string(data), driveLedgerPathLiteral); count > 0 {
			hits = append(hits, hit{name: driveLedgerRel(root, path), count: count})
		}
	}
	total := 0
	for _, h := range hits {
		total += h.count
	}
	if total != driveLedgerPathMentionsAllowed {
		var parts []string
		for _, h := range hits {
			parts = append(parts, fmt.Sprintf("%s (%d)", h.name, h.count))
		}
		where := strings.Join(parts, ", ")
		if where == "" {
			where = "nowhere"
		}
		failures = append(failures, fmt.Sprintf(
			"`%s` appears %d time(s) across agents/ and commands/ (%s), not the %d allowed -- "+
				"the script owns the path, so prose naming it again is a hand-rolled write",
			driveLedgerPathLiteral, total, where, driveLedgerPathMentionsAllowed))
	} else if hits[0].name != driveLedgerDrive {
		failures = append(failures, fmt.Sprintf(
			"the one `%s` mention is in %s, not %s -- the rendered report line belongs to "+
				"the drive leg", driveLedgerPathLiteral, hits[0].name, driveLedgerDrive))
	}

	// (c) nothing writes the ledger through an inline interpreter.
	for _, path := range files {
		data, fileErr := os.ReadFile(path)
		if fileErr != nil {
			continue
		}
		for number, line := range strings.Split(string(data), "\n") {
			if driveLedgerLedger.MatchString(line) &&
				driveLedgerInlineInterpreter.MatchString(line) &&
				driveLedgerWriteSignal.MatchString(line) {
				failures = append(failures, fmt.Sprintf(
					"%s:%d writes the ledger through an inline interpreter: %s",
					driveLedgerRel(root, path), number+1, strings.TrimSpace(line)))
			}
		}
	}

	if len(failures) > 0 {
		fmt.Fprintln(stderr, "check-drive-ledger-writes: FAIL")
		for _, failure := range failures {
			fmt.Fprintf(stderr, "  - %s\n", failure)
		}
		return 1
	}

	fmt.Fprintf(stdout,
		"drive-ledger-writes ok: %s exists, %s names `%s` %d time(s), `%s` appears "+
			"once (the report line), and no ledger line reaches an inline interpreter across "+
			"%d file(s)\n",
		driveLedgerGoHome, driveLedgerDrive, driveLedgerCommand, mentions,
		driveLedgerPathLiteral, len(files))
	return 0
}

// driveLedgerRel renders path relative to root, falling back to the path itself.
func driveLedgerRel(root, path string) string {
	rel, err := filepath.Rel(root, path)
	if err != nil {
		return path
	}
	return filepath.ToSlash(rel)
}
