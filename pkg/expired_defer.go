// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/bborbe/errors"
)

// This is a port of claude-supervisor's `scripts/expired-defer.py`. It keeps that
// module's three outputs — the `expired-defer=<n>` line, the `--json` envelope and the
// `--check` gate's exit 10 — because `agents/fleet-sweep-reader.md` pastes the line
// into the digest.
//
// A task reading `status: in_progress` with a `defer_date` earlier than today is a dead
// park: the date has passed, nothing moves the task, and `close-worker.py` refuses to
// close it (`task-not-terminal`). It reads as live work to every reader and is
// invisible to every rotation. This is a **recurrence guard**, not a backlog repair.
//
// ⚠️ **This is the single parse.** `vault-cli`'s `EXPIRED_DEFER_DATE` lint rule
// (`pkg/ops/lint.go`) and this counter must agree, so both apply the same three rules:
//
//   - `status` is exactly `in_progress`;
//   - the first ten characters of `defer_date` parse as `YYYY-MM-DD`, and that day is
//     **earlier than today** — date-only, local time, so a defer later TODAY is not
//     expired and an RFC3339 instant does not expire mid-day;
//   - the two exemptions `HOLD_WITH_DEFER_DATE` already carries: `created_by:
//     recurring-task-creator` and a non-empty `recurring:` key. For those the
//     `defer_date` is a *schedule* date, not a snooze, so a past one is not a lapsed
//     park.
//
// An unparseable `defer_date` is not counted: this port cannot vouch for it, and the
// vault's `STATUS_DATE_MISMATCH` lint already owns the malformed-date class.
//
// ⚠️ **No byte cap on the frontmatter read.** A `defer_date` past an arbitrary offset
// was invisible to the retired regression probe while visible to the lint, which is
// exactly the two-instruments-disagree defect this count exists to remove. The
// frontmatter block is read to its closing `---` delimiter.

const (
	// ExpiredDeferExitOK is a completed scan, including a non-zero count — a digest
	// producer that exits non-zero reads as a failed round.
	ExpiredDeferExitOK = 0
	// ExpiredDeferExitUsage is an unreadable `-expired-defer-today`.
	ExpiredDeferExitUsage = 2
	// ExpiredDeferExitUnknown is a scan that could not be vouched for: a missing root,
	// an unwalkable directory or an unreadable file. Never a zero.
	ExpiredDeferExitUnknown = 3
	// ExpiredDeferExitCheck is `-expired-defer-mode check` with a non-zero count.
	ExpiredDeferExitCheck = 10

	// ExpiredDeferRecurringCreator is the exemption set, kept identical to
	// `deferDateExempt` in vault-cli's `pkg/ops/lint.go`.
	ExpiredDeferRecurringCreator = "recurring-task-creator"
)

var (
	// `[ \t]*`, never `\s*`: `\s` matches a newline, so `\s*(.+)$` on a bare
	// `recurring:` would capture the next line's text and exempt the task on the
	// wrong value. The lint decides these two fields by YAML parse, so this must not
	// drift.
	expiredDeferStatusRe    = regexp.MustCompile(`(?m)^status:[ \t]*['"]?([A-Za-z_]+)`)
	expiredDeferDateRe      = regexp.MustCompile(`(?m)^defer_date:[ \t]*['"]?(\d{4}-\d{2}-\d{2})`)
	expiredDeferCreatedByRe = regexp.MustCompile(`(?m)^created_by:[ \t]*(.+)$`)
	expiredDeferRecurringRe = regexp.MustCompile(`(?m)^recurring:[ \t]*(.*)$`)
	// A `recurring:` with nothing after it opens a nested YAML block. The lint
	// unmarshals the field into a `string` and fails on a map, so it reports nothing
	// for such a file; this must skip it too.
	expiredDeferRecurringBareRe = regexp.MustCompile(`(?m)^recurring:[ \t]*$`)
)

// ExpiredDeferRow is one expired park.
type ExpiredDeferRow struct {
	Path      string `json:"path"`
	DeferDate string `json:"defer_date"`
}

// ExpiredDeferConfig is one scan's inputs.
type ExpiredDeferConfig struct {
	// Roots is the repeatable `-expired-defer-root`. The caller supplies the default; this package
	// deliberately carries no home-directory path.
	Roots []string
	// Today is `-expired-defer-today` (`YYYY-MM-DD`); empty uses Now.
	Today string
	// Now is the clock an empty Today reads. Nil uses the wall clock, which is the one
	// place this package touches it — injected so a test never depends on the day it
	// runs.
	Now func() time.Time
	// JSON selects the detail envelope instead of the count line.
	JSON bool
	// Check exits 10 when the count is non-zero.
	Check bool
}

// expiredDeferJSONDetail is the clean `--json` envelope.
type expiredDeferJSONDetail struct {
	Count int               `json:"count"`
	Roots []string          `json:"roots"`
	Rows  []ExpiredDeferRow `json:"rows"`
}

// expiredDeferJSONFailure is the read-failed `--json` envelope. `count` is null and
// the token is `read failed`, never `0`.
type expiredDeferJSONFailure struct {
	Count    *int              `json:"count"`
	Error    string            `json:"error"`
	Problems []string          `json:"problems"`
	Roots    []string          `json:"roots"`
	Rows     []ExpiredDeferRow `json:"rows"`
}

// RunExpiredDefer scans every root and returns the process exit code.
//
// A root that does not exist is skipped **and named on stderr**, never silently
// dropped: an unreadable root is not an empty one.
func RunExpiredDefer(
	ctx context.Context,
	cfg ExpiredDeferConfig,
	stdout io.Writer,
	stderr io.Writer,
) int {
	now := cfg.Now
	if now == nil {
		now = time.Now
	}
	today, err := expiredDeferToday(ctx, cfg.Today, now())
	if err != nil {
		fmt.Fprintf(stderr, "expired-defer: %s\n", err)
		return ExpiredDeferExitUsage
	}
	roots := cfg.Roots
	rows, problems := ExpiredDeferScan(ctx, roots, today)
	for _, problem := range problems {
		fmt.Fprintf(stderr, "expired-defer: %s\n", problem)
	}

	if len(problems) > 0 {
		// An unreadable root or file is not an empty one. Print the token the render
		// names — never `0` — and exit non-zero, so nothing downstream can paste a
		// false zero into a digest and read it as a clean fleet.
		if cfg.JSON {
			expiredDeferWriteJSON(stdout, stderr, expiredDeferJSONFailure{
				Count:    nil,
				Error:    "read failed",
				Problems: problems,
				Roots:    roots,
				Rows:     expiredDeferNonNilRows(rows),
			})
		} else {
			fmt.Fprintln(stdout, "expired-defer=UNKNOWN (read failed)")
		}
		return ExpiredDeferExitUnknown
	}

	if cfg.JSON {
		expiredDeferWriteJSON(stdout, stderr, expiredDeferJSONDetail{
			Count: len(rows),
			Roots: roots,
			Rows:  expiredDeferNonNilRows(rows),
		})
	} else {
		fmt.Fprintf(stdout, "expired-defer=%d\n", len(rows))
	}

	if cfg.Check && len(rows) > 0 {
		return ExpiredDeferExitCheck
	}
	return ExpiredDeferExitOK
}

func expiredDeferWriteJSON(stdout io.Writer, stderr io.Writer, payload interface{}) {
	encoded, err := json.MarshalIndent(payload, "", "  ")
	if err != nil {
		fmt.Fprintf(stderr, "expired-defer: encode failed: %v\n", err)
		return
	}
	fmt.Fprintln(stdout, string(encoded))
}

func expiredDeferNonNilRows(rows []ExpiredDeferRow) []ExpiredDeferRow {
	if rows == nil {
		return []ExpiredDeferRow{}
	}
	return rows
}

// expiredDeferToday resolves `-expired-defer-today`, or the date `now` falls on.
func expiredDeferToday(ctx context.Context, value string, now time.Time) (time.Time, error) {
	if strings.TrimSpace(value) == "" {
		return time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.UTC), nil
	}
	parsed, err := time.Parse("2006-01-02", strings.TrimSpace(value))
	if err != nil {
		return time.Time{}, errors.Errorf(ctx, "--today is not a YYYY-MM-DD date: %q", value)
	}
	return parsed, nil
}

// ExpiredDeferScan returns the expired rows and the problems that make the count
// unverifiable.
//
// A missing root, an unwalkable directory and an unreadable file all land in
// `problems`, never in a silent skip: the caller prints `UNKNOWN (read failed)` rather
// than a number it cannot stand behind.
//
// ⚠️ **The walk is cancellable.** A full three-root scan measured over 300 s on a loaded
// host, so a caller whose turn ends must be able to stop it rather than wait out a scan
// nobody will read.
func ExpiredDeferScan(
	ctx context.Context,
	roots []string,
	today time.Time,
) ([]ExpiredDeferRow, []string) {
	rows := make([]ExpiredDeferRow, 0)
	problems := make([]string, 0)
	for _, root := range roots {
		if err := ctx.Err(); err != nil {
			problems = append(problems, "scan cancelled: "+err.Error())
			return rows, problems
		}
		info, err := os.Stat(root)
		if err != nil || !info.IsDir() {
			problems = append(problems, "root does not exist: "+root)
			continue
		}
		// ⚠️ Resolve the root before walking. `os.Stat` follows a symlink, so a root
		// that IS a symlink to a directory passes the guard above — but `filepath.WalkDir`
		// does not descend into a symlinked root, so the walk yields nothing and the
		// scan reports zero rows with zero problems: a silent `expired-defer=0`, exit 0.
		// The Python's `os.walk` follows the root, so this is a regression unless it is
		// resolved here. A resolution failure is a problem, never an empty root.
		walkRoot := root
		if resolved, resolveErr := filepath.EvalSymlinks(root); resolveErr == nil {
			walkRoot = resolved
		} else {
			problems = append(problems, fmt.Sprintf("cannot resolve %s: %v", root, resolveErr))
			continue
		}
		walkErr := filepath.WalkDir(walkRoot, func(path string, entry fs.DirEntry, err error) error {
			if ctxErr := ctx.Err(); ctxErr != nil {
				return ctxErr
			}
			if err != nil {
				problems = append(problems, fmt.Sprintf("cannot walk %s: %v", path, err))
				return nil
			}
			if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".md") {
				return nil
			}
			// Report the path under the ROOT THE CALLER PASSED, not the resolved one,
			// so a symlinked root prints exactly what the Python's `os.walk` printed.
			displayPath := root + strings.TrimPrefix(path, walkRoot)
			block, readErr := expiredDeferFrontmatter(path)
			if readErr != nil {
				problems = append(problems, fmt.Sprintf("cannot read %s: %v", displayPath, readErr))
				return nil
			}
			if block == nil {
				return nil
			}
			if deferDate := ExpiredDeferExpired(*block, today); deferDate != "" {
				rows = append(rows, ExpiredDeferRow{Path: displayPath, DeferDate: deferDate})
			}
			return nil
		})
		// ⚠️ A cancellation is a PROBLEM, never a silent stop. Suppressing it (the
		// obvious `if !errors.Is(walkErr, context.Canceled)` guard) makes an
		// interrupted scan report whatever it reached so far as a complete count —
		// `expired-defer=0`, exit 0 — which is the false clean this counter exists to
		// prevent. The caller renders `UNKNOWN (read failed)` and exits 3 instead.
		if walkErr != nil {
			problems = append(problems, fmt.Sprintf("cannot walk %s: %v", root, walkErr))
		}
	}
	return rows, problems
}

// expiredDeferFrontmatter returns the frontmatter block, or nil when the file does not
// open with `---`.
//
// It streams line by line and stops at the closing delimiter, so a task body is never
// read. ⚠️ The block itself is read in full — there is no byte cap.
func expiredDeferFrontmatter(path string) (*string, error) {
	handle, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer func() { _ = handle.Close() }()

	reader := bufio.NewReader(handle)
	first, err := reader.ReadString('\n')
	if err != nil && first == "" {
		if err == io.EOF {
			return nil, nil
		}
		return nil, err
	}
	if strings.TrimSpace(first) != "---" {
		return nil, nil
	}
	lines := make([]string, 0)
	for {
		line, readErr := reader.ReadString('\n')
		if line == "" && readErr != nil {
			if readErr == io.EOF {
				return nil, nil
			}
			return nil, readErr
		}
		trimmed := strings.TrimSuffix(line, "\n")
		trimmed = strings.TrimSuffix(trimmed, "\r")
		if strings.TrimSpace(trimmed) == "---" {
			block := strings.Join(lines, "\n")
			return &block, nil
		}
		lines = append(lines, trimmed)
		if readErr != nil {
			if readErr == io.EOF {
				return nil, nil
			}
			return nil, readErr
		}
	}
}

// ExpiredDeferExpired returns the `defer_date` when this frontmatter is an expired,
// non-exempt park, else the empty string.
func ExpiredDeferExpired(block string, today time.Time) string {
	status := expiredDeferStatusRe.FindStringSubmatch(block)
	if status == nil || status[1] != "in_progress" {
		return ""
	}
	deferMatch := expiredDeferDateRe.FindStringSubmatch(block)
	if deferMatch == nil {
		return ""
	}
	if createdBy := expiredDeferCreatedByRe.FindStringSubmatch(block); createdBy != nil {
		if expiredDeferUnquote(createdBy[1]) == ExpiredDeferRecurringCreator {
			return ""
		}
	}
	if expiredDeferRecurringBareRe.MatchString(block) {
		return ""
	}
	if recurring := expiredDeferRecurringRe.FindStringSubmatch(block); recurring != nil {
		if expiredDeferUnquote(recurring[1]) != "" {
			return ""
		}
	}
	when, err := time.Parse("2006-01-02", deferMatch[1])
	if err != nil {
		return ""
	}
	if when.Before(today) {
		return deferMatch[1]
	}
	return ""
}

// expiredDeferUnquote mirrors Python's `value.strip().strip("'\"")`.
func expiredDeferUnquote(value string) string {
	return strings.Trim(strings.TrimSpace(value), `'"`)
}
