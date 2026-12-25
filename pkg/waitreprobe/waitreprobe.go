// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

// Package waitreprobe is the Go port of `scripts/wait-reprobe.py` — the round's
// re-probe of declared waits whose observable is a PR.
//
// It joins `claude-wrapper declared-wait --detail-json` (which sessions declare a
// `⏰ Ends:` wait and whether it is live or expired) to `pkg/observablereprobe`
// (whether a declaration's PR has cleared), and renders the `REPROBED` block.
//
// ⚠️ It renders; it never resumes. Only a `declared · resumed` row carries the
// `→ re-drive` marker — expired declarations are excluded because declared-wait
// has already ruled they are not waits.
//
// ⚠️ Only a declaration that NAMES ITS REPO is probed. There is deliberately no
// resolver: a bare `PR #N` renders `unprobeable`, and `unprobeable` is never a
// clearance.
//
// Exit codes: 0 ok · 2 refused (the wait reader could not be read, or the join
// failed).
package waitreprobe

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"
	"time"

	"github.com/bborbe/errors"

	"github.com/bborbe/claude-supervisor/pkg/observablereprobe"
)

// Refused is the exit code of a refused round.
const Refused = 2

// The three probe verdicts.
const (
	Resumed      = "resumed"
	StillBlocked = "still-blocked"
	Unprobeable  = "unprobeable"
)

// RedriveMarker is appended to the row the drive leg should act on.
const RedriveMarker = " → re-drive"

const (
	programName        = "wait-reprobe.py"
	defaultWrapperPath = "/opt/homebrew/bin/claude-wrapper"
	readTimeout        = 180 * time.Second
)

// Record is one declared-wait record from `declared-wait --detail-json`.
type Record struct {
	SessionID string `json:"session_id"`
	Ends      string `json:"ends"`
	Verdict   string `json:"verdict"`
	Mechanism string `json:"mechanism"`
}

// Row is one reprobe row: the declaration plus its probe verdict.
type Row struct {
	SessionID string
	Ends      string
	Verdict   string
	Reason    string
	Wait      string
	Mechanism string
}

// Deps are the injectable seams.
type Deps struct {
	// Runner executes `claude-wrapper declared-wait --detail-json` and returns its
	// stdout. nil runs the installed wrapper.
	Runner func(argv []string) ([]byte, error)
	// Probe reads one PR's state. nil uses observablereprobe.ProbePR.
	Probe observablereprobe.ProbeFunc
}

// ReadWaits reads every declaring session's record from
// `claude-wrapper declared-wait --detail-json`.
//
// Raises on a non-zero exit or a body that is not a list of objects: a reader
// that cannot be read is a refusal, never "no waits", and a single malformed
// element must not silently become a short list.
func ReadWaits(runner func(argv []string) ([]byte, error)) ([]Record, error) {
	if runner == nil {
		runner = defaultRunner
	}
	out, err := runner([]string{"declared-wait", "--detail-json"})
	if err != nil {
		return nil, err
	}
	var decoded any
	if err := json.Unmarshal(out, &decoded); err != nil {
		return nil, errors.Wrap(context.Background(), err, "declared-wait --detail-json is not valid JSON")
	}
	list, ok := decoded.([]any)
	if !ok {
		return nil, errors.Errorf(context.Background(), "declared-wait.py --detail-json did not return a list")
	}
	bad := 0
	for _, item := range list {
		if _, ok := item.(map[string]any); !ok {
			bad++
		}
	}
	if bad > 0 {
		return nil, errors.Errorf(context.Background(), "--detail-json returned %d non-object record(s)", bad)
	}
	records := make([]Record, 0, len(list))
	for _, item := range list {
		raw, err := json.Marshal(item)
		if err != nil {
			return nil, errors.Wrap(context.Background(), err, "encode detail-json record")
		}
		var record Record
		if err := json.Unmarshal(raw, &record); err != nil {
			return nil, errors.Wrap(context.Background(), err, "decode detail-json record")
		}
		records = append(records, record)
	}
	return records, nil
}

// defaultRunner runs the installed claude-wrapper with a 180 s timeout.
func defaultRunner(argv []string) ([]byte, error) {
	binary := os.Getenv("CLAUDE_WRAPPER_BIN")
	if binary == "" {
		binary = defaultWrapperPath
	}
	ctx, cancel := context.WithTimeout(context.Background(), readTimeout)
	defer cancel()
	//nolint:gosec // argv is the fixed declared-wait reader; binary is the configured wrapper path.
	command := exec.CommandContext(ctx, binary, argv...)
	var stdout, stderr strings.Builder
	command.Stdout = &stdout
	command.Stderr = &stderr
	if err := command.Run(); err != nil {
		message := strings.TrimSpace(stderr.String())
		if message == "" {
			message = err.Error()
		}
		return nil, errors.Errorf(context.Background(), "declared-wait failed: %s", message)
	}
	return []byte(stdout.String()), nil
}

// Reprobe turns every live declaration into one row carrying the probe's verdict
// and the wait's own state. No repo is passed: only a declaration naming its own
// repo can be probed.
//
// ⚠️ **An `expired` record is dropped before its observable is probed.** The
// declared-wait reader has already ruled it is not a wait, so re-probing its PR
// every round spent a probe per expired declaration (measured 2026-12-23:
// 259–262 of ~300 rows per round were expired) and rendered a row the leg never
// acts on. Live `declared` rows are untouched.
func Reprobe(records []Record, probe observablereprobe.ProbeFunc) []Row {
	rows, _ := ReprobeWithDropped(records, probe)
	return rows
}

// ReprobeWithDropped is Reprobe plus the number of expired records skipped
// before probing.
func ReprobeWithDropped(records []Record, probe observablereprobe.ProbeFunc) ([]Row, int) {
	if probe == nil {
		probe = observablereprobe.ProbePR
	}
	rows := make([]Row, 0, len(records))
	dropped := 0
	for _, record := range records {
		if record.Verdict == "expired" {
			dropped++
			continue
		}
		obs := observablereprobe.Observables(record.Ends, "")
		verdict, reason := observablereprobe.Verdict(obs, probe, "")
		wait := record.Verdict
		if wait == "" {
			wait = "unknown"
		}
		rows = append(rows, Row{
			SessionID: record.SessionID,
			Ends:      record.Ends,
			Verdict:   verdict,
			Reason:    reason,
			Wait:      wait,
			Mechanism: record.Mechanism,
		})
	}
	return rows, dropped
}

// IsRedrivable reports whether the drive leg should act on this row: a live
// declaration that has cleared.
func IsRedrivable(row Row) bool {
	return row.Wait == "declared" && row.Verdict == Resumed
}

// RenderBlock renders the `REPROBED` block: one line per declaration, however
// long the list.
//
// ⚠️ The verdict counts are taken over `declared` rows only; expired rows still
// render and are counted on their own when a caller passes them directly. The
// round's path filters expired records before probing (`ReprobeWithDropped`).
func RenderBlock(rows []Row) string {
	return RenderBlockWithDropped(rows, 0)
}

// RenderBlockWithDropped is RenderBlock plus the number of expired records that
// were dropped before probing, shown on the summary line so a reader can tell a
// quiet round from one whose expired rows were removed.
func RenderBlockWithDropped(rows []Row, droppedExpired int) string {
	lines := []string{"REPROBED — declared waits whose observable was probed"}
	if len(rows) == 0 {
		lines = append(lines, "  (none)")
		if droppedExpired == 0 {
			return strings.Join(lines, "\n")
		}
		return strings.Join(lines, "\n") + "\n" + droppedSummary(droppedExpired)
	}
	for _, row := range rows {
		ends := strings.TrimSpace(row.Ends)
		suffix := ""
		if ends != "" {
			suffix = " — " + firstRunes(ends, 70)
		}
		marker := ""
		if IsRedrivable(row) {
			marker = RedriveMarker
		}
		sessionID := firstRunes(row.SessionID, 12)
		if sessionID == "" {
			sessionID = "?"
		}
		lines = append(lines, fmt.Sprintf(
			"  [%s] %s · %s · %s%s%s",
			sessionID, row.Wait, row.Verdict, row.Reason, marker, suffix,
		))
	}
	live, resumed, still, unprobeable, expired, unknown := 0, 0, 0, 0, 0, 0
	for _, row := range rows {
		switch row.Wait {
		case "declared":
			live++
			switch row.Verdict {
			case Resumed:
				resumed++
			case StillBlocked:
				still++
			case Unprobeable:
				unprobeable++
			}
		case "expired":
			expired++
		default:
			unknown++
		}
	}
	summary := fmt.Sprintf(
		"  %d declared: %d resumed · %d still blocked · %d unprobeable · %d expired (not waits) · %d unknown · of %d rows",
		live, resumed, still, unprobeable, expired, unknown, len(rows),
	)
	if droppedExpired > 0 {
		summary += fmt.Sprintf(" · %d expired dropped", droppedExpired)
	}
	lines = append(lines, summary)
	return strings.Join(lines, "\n")
}

func droppedSummary(droppedExpired int) string {
	return fmt.Sprintf(
		"  0 declared: 0 resumed · 0 still blocked · 0 unprobeable · 0 expired (not waits) · 0 unknown · of 0 rows · %d expired dropped",
		droppedExpired,
	)
}

func firstRunes(text string, limit int) string {
	runes := []rune(text)
	if len(runes) > limit {
		return string(runes[:limit])
	}
	return text
}

// Run is the CLI entry point: `wait-reprobe render`.
func Run(argv []string, stdout, stderr io.Writer, deps Deps) int {
	args := argv
	if len(args) == 0 {
		fmt.Fprintf(stderr, "usage: %s [-h] {render} ...\n", programName)
		fmt.Fprintf(stderr, "%s: error: the following arguments are required: cmd\n", programName)
		return Refused
	}
	switch args[0] {
	case "-h", "--help":
		_, _ = io.WriteString(stdout, topHelp())
		return 0
	case "render":
		rest := args[1:]
		for _, arg := range rest {
			if arg == "-h" || arg == "--help" {
				_, _ = io.WriteString(stdout, renderHelp())
				return 0
			}
		}
		if len(rest) > 0 {
			fmt.Fprintf(stderr, "usage: %s [-h] {render} ...\n", programName)
			fmt.Fprintf(stderr, "%s: error: unrecognized arguments: %s\n", programName, strings.Join(rest, " "))
			return Refused
		}
		return cmdRender(stdout, stderr, deps)
	}
	if strings.HasPrefix(args[0], "-") {
		fmt.Fprintf(stderr, "usage: %s [-h] {render} ...\n", programName)
		fmt.Fprintf(stderr, "%s: error: unrecognized arguments: %s\n", programName, strings.Join(args, " "))
		return Refused
	}
	fmt.Fprintf(stderr, "usage: %s [-h] {render} ...\n", programName)
	fmt.Fprintf(stderr, "%s: error: argument cmd: invalid choice: '%s' (choose from 'render')\n", programName, args[0])
	return Refused
}

func topHelp() string {
	return "usage: " + programName + " [-h] {render} ...\n" +
		"\n" +
		"wait-reprobe — the round's re-probe of declared waits whose observable is a\n" +
		"PR.\n" +
		"\n" +
		"positional arguments:\n" +
		"  {render}\n" +
		"    render    print the REPROBED block\n" +
		"\n" +
		"options:\n" +
		"  -h, --help  show this help message and exit\n"
}

func renderHelp() string {
	return "usage: " + programName + " render [-h]\n" +
		"\n" +
		"options:\n" +
		"  -h, --help  show this help message and exit\n"
}

func cmdRender(stdout, stderr io.Writer, deps Deps) int {
	records, err := ReadWaits(deps.Runner)
	if err != nil {
		fmt.Fprintf(stderr, "wait-reprobe: refused (%s)\n", err.Error())
		return Refused
	}
	block := RenderBlockWithDropped(ReprobeWithDropped(records, deps.Probe))
	_, _ = io.WriteString(stdout, block+"\n")
	return 0
}
