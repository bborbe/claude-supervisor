// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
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
	// The three rules read `status`, `defer_date`, `created_by` and `recurring`
	// off the typed row vault-api serves, so there is no frontmatter regex here.
	// The lint (`pkg/ops/lint.go`) decides the same two exemptions by YAML parse,
	// and vault-api's decode is what this port now agrees with.
)

// ExpiredDeferRow is one expired park.
type ExpiredDeferRow struct {
	Path      string `json:"path"`
	DeferDate string `json:"defer_date"`
}

// ExpiredDeferConfig is one scan's inputs.
type ExpiredDeferConfig struct {
	// Roots is the repeatable `-expired-defer-root`. The caller supplies the default; this package
	// deliberately carries no home-directory path. Each root is resolved to its configured vault.
	Roots []string
	// Lister reads the task rows. The scan no longer opens a page: `status`,
	// `defer_date`, `created_by` and `recurring` all arrive on the row.
	Lister VaultScopedTaskLister
	// VaultLister resolves each root to the configured vault that owns it.
	VaultLister VaultLister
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
	rows, problems := ExpiredDeferScan(ctx, cfg, today)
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
// Each root resolves to its configured vault and is read through vault-api's list
// projection, so no page is opened. A root that resolves to no vault, an outage and
// a cancelled scan all land in `problems`, never in a silent skip: the caller prints
// `UNKNOWN (read failed)` rather than a number it cannot stand behind.
//
// ⚠️ **The scan is cancellable.** A full three-root scan measured over 300 s on a
// loaded host, so a caller whose turn ends must be able to stop it.
func ExpiredDeferScan(
	ctx context.Context,
	cfg ExpiredDeferConfig,
	today time.Time,
) ([]ExpiredDeferRow, []string) {
	rows := make([]ExpiredDeferRow, 0)
	problems := make([]string, 0)
	// Two roots can name the same vault (`25 Tasks` and `24 Goals` are both under one
	// root); listing it once is what keeps a task from being counted twice.
	seenVaults := make(map[string]bool, len(cfg.Roots))
	for _, root := range cfg.Roots {
		if err := ctx.Err(); err != nil {
			problems = append(problems, "scan cancelled: "+err.Error())
			return rows, problems
		}
		vault, err := VaultForPath(ctx, cfg.VaultLister, root)
		if err != nil {
			problems = append(problems, fmt.Sprintf("cannot resolve %s: %v", root, err))
			continue
		}
		if seenVaults[vault.Name] {
			continue
		}
		seenVaults[vault.Name] = true
		vaultRows, listErr := cfg.Lister.ListVault(ctx, "task", vault.Name)
		if listErr != nil {
			problems = append(problems, fmt.Sprintf("cannot read %s: %v", root, listErr))
			continue
		}
		for _, row := range vaultRows {
			if deferDate := ExpiredDeferExpired(row, today); deferDate != "" {
				rows = append(rows, ExpiredDeferRow{Path: row.Path, DeferDate: deferDate})
			}
		}
	}
	return rows, problems
}

// ExpiredDeferExpired returns the `defer_date` when this row is an expired, non-exempt
// park, else the empty string.
//
// The three rules read the typed row: `status` is exactly `in_progress`; the first ten
// characters of `defer_date` are earlier than today (date-only, so a defer later today
// is not expired); and the two `HOLD_WITH_DEFER_DATE` exemptions — `created_by:
// recurring-task-creator` and a non-empty `recurring:` — are schedule dates, not snoozes.
// An unparseable `defer_date` is not counted; the vault's `STATUS_DATE_MISMATCH` lint
// owns that class.
func ExpiredDeferExpired(row VaultAPIRow, today time.Time) string {
	if row.Status != "in_progress" {
		return ""
	}
	if row.CreatedBy == ExpiredDeferRecurringCreator {
		return ""
	}
	if strings.TrimSpace(row.Recurring) != "" {
		return ""
	}
	value := strings.TrimSpace(row.DeferDate)
	if len(value) < 10 {
		return ""
	}
	value = value[:10]
	when, err := time.Parse("2006-01-02", value)
	if err != nil {
		return ""
	}
	if when.Before(today) {
		return value
	}
	return ""
}
