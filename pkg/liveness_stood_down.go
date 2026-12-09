// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	libtime "github.com/bborbe/time"
)

// This file ports `manager-liveness.py --stood-down-past`.
//
// The Python is the reference and stays authoritative for its model-facing verbs;
// this covers only the invocation the daemon itself made
// (`main_keepalive.go` / `main_reaper.go`: `("--stood-down-past", "60")`).
//
// ⚠️ **The verdict must stay byte-identical**, because `ParseStoodDownCandidates`
// already reads this output in production and `testdata/liveness/` pins it against
// goldens the Python produced. Two divergences are deliberate and named at the
// point they occur; nothing else may drift.
const (
	// DefaultLivenessStateDir is `manager-liveness.py`'s STATE_DIR default.
	DefaultLivenessStateDir = "~/.claude/state/sweep-gate"
	// LivenessStateDirEnv overrides it, exactly as the script's own lookup does.
	LivenessStateDirEnv = "MANAGER_LIVENESS_STATE_DIR"
	// DefaultLivenessGateLoopStateDir is the detached sweep gate's heartbeat root.
	DefaultLivenessGateLoopStateDir = "~/.claude/state/sweep-gate-loop"
	// LivenessGateLoopStateDirEnv overrides it.
	LivenessGateLoopStateDirEnv = "MANAGER_GATE_LOOP_STATE_DIR"
	// DefaultLivenessProjectsDir holds the Claude Code transcripts.
	DefaultLivenessProjectsDir = "~/.claude/projects"
	// LivenessProjectsDirEnv overrides it, so a test can isolate the read from the
	// host's real project tree.
	LivenessProjectsDirEnv = "MANAGER_TRANSCRIPT_PROJECTS_DIR"
	// DefaultStoodDownWindow is the bound both close legs pass: a stand-down older
	// than an hour is a close candidate. It was the literal `"60"` at both exec
	// sites, so it lives in one place now that the text is no longer a subprocess.
	DefaultStoodDownWindow = 60 * time.Minute
	// stoodDownMarkerSuffix selects the stand-down markers and nothing else.
	//
	// ⚠️ A sleep writes `.sleeping`, never `.stopped`, so a date-gated subject is
	// excluded STRUCTURALLY rather than by a filter a caller must remember. Keep
	// the suffix test as the only selector.
	stoodDownMarkerSuffix = ".stopped"
	// markerTimeLayout is the script's strptime format `%Y-%m-%dT%H:%M:%S%z`.
	markerTimeLayout = "2006-01-02T15:04:05-0700"
	// StoodDownUnreadableExit is what the script returns when the state dir cannot
	// be read — never 0 on a failed scan.
	StoodDownUnreadableExit = 2
)

// StoodDownRow is one candidate: a slug and how long it has read STOPPED.
type StoodDownRow struct {
	// Slug is the marker's name without its `.stopped` suffix.
	Slug string
	// Age is `now - <marker time>`.
	Age time.Duration
}

// StoodDownPastResult is one run's answer, in the shape the reference emits.
type StoodDownPastResult struct {
	// Rows are the candidates, oldest first.
	Rows []StoodDownRow
	// Warnings are the reference's stderr lines, sorted for reproducibility.
	Warnings []string
	// ExitCode is 0 whenever the scan completed — an empty list is a real answer
	// — and StoodDownUnreadableExit when the state directory could not be read.
	ExitCode int
}

// StoodDownPast lists every `<slug>.stopped` marker older than `bound`.
//
// The reference's own docstring carries the warning this port must not lose: the
// marker's EXISTENCE is not the population. Measured 2026-11-09 — 83 `.stopped`
// markers, 41 on pages still holding a `claude_session_id`, only 2 whose session
// read LIVE. The caller must still join to session liveness and to the page; this
// function answers only "how long has this subject read STOPPED".
func StoodDownPast(
	ctx context.Context,
	stateDir string,
	bound time.Duration,
	now time.Time,
) StoodDownPastResult {
	result := StoodDownPastResult{Rows: []StoodDownRow{}, Warnings: []string{}}
	entries, err := os.ReadDir(stateDir)
	if err != nil {
		// ⚠️ DELIBERATE DIVERGENCE, exit code only. The reference prints
		// `f"state dir unreadable: {e}"` with Python's OSError text; Go's error
		// string is a different wording, so this one line is not byte-comparable.
		// The exit code — the part a caller acts on — is identical. No golden
		// covers this case; the parity test skips the message and asserts the code.
		result.ExitCode = StoodDownUnreadableExit
		result.Warnings = append(result.Warnings, fmt.Sprintf("state dir unreadable: %s", err))
		return result
	}
	for _, entry := range entries {
		name := entry.Name()
		if !strings.HasSuffix(name, stoodDownMarkerSuffix) {
			continue
		}
		slug := strings.TrimSuffix(name, stoodDownMarkerSuffix)
		when, readErr := readStoodDownMarker(filepath.Join(stateDir, name))
		if readErr != nil {
			// An unreadable marker is not a close candidate: report it, never guess
			// an age. The scan still completes, so the exit stays 0.
			result.Warnings = append(result.Warnings, "unreadable stopped marker: "+name)
			continue
		}
		age := now.Sub(when)
		if age > bound {
			result.Rows = append(result.Rows, StoodDownRow{Slug: slug, Age: age})
		}
	}
	// `rows.sort(reverse=True)` — age descending, ties by slug descending. A slice
	// sort rather than a map keeps this deterministic across runs.
	sort.Slice(result.Rows, func(i, j int) bool {
		if result.Rows[i].Age != result.Rows[j].Age {
			return result.Rows[i].Age > result.Rows[j].Age
		}
		return result.Rows[i].Slug > result.Rows[j].Slug
	})
	// ⚠️ Sorted where the reference emits in `os.listdir` order. That order is not
	// reproducible anyway, so sorting makes the output stable without changing any
	// observable: with at most one unreadable marker the two orders are identical.
	sort.Strings(result.Warnings)
	return result
}

// readStoodDownMarker returns the instant a marker records.
func readStoodDownMarker(path string) (time.Time, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return time.Time{}, err
	}
	return time.Parse(markerTimeLayout, strings.TrimSpace(string(raw)))
}

// Stdout renders the rows exactly as `print(f"{int(age)}\t{s}")` does.
//
// `int()` truncates toward zero, which `int(age.Seconds())` reproduces for the
// positive ages this verb can produce.
func (r StoodDownPastResult) Stdout() string {
	var out strings.Builder
	for _, row := range r.Rows {
		fmt.Fprintf(&out, "%d\t%s\n", int(row.Age.Seconds()), row.Slug)
	}
	return out.String()
}

// Stderr renders the warnings, one per line, as `print(..., file=sys.stderr)` does.
func (r StoodDownPastResult) Stderr() string {
	var out strings.Builder
	for _, warning := range r.Warnings {
		out.WriteString(warning)
		out.WriteString("\n")
	}
	return out.String()
}

// LivenessStateDir resolves the state directory the way the reference does: the
// environment override first, then the default with `~` expanded.
func LivenessStateDir(getenv func(string) string, home string) string {
	return resolveLivenessDir(getenv, LivenessStateDirEnv, DefaultLivenessStateDir, home)
}

// LivenessGateLoopStateDir is the detached sweep gate's heartbeat root.
func LivenessGateLoopStateDir(getenv func(string) string, home string) string {
	return resolveLivenessDir(getenv, LivenessGateLoopStateDirEnv,
		DefaultLivenessGateLoopStateDir, home)
}

// LivenessProjectsDir holds the Claude Code transcripts the work signal reads.
func LivenessProjectsDir(getenv func(string) string, home string) string {
	return resolveLivenessDir(getenv, LivenessProjectsDirEnv, DefaultLivenessProjectsDir, home)
}

// StoodDownCandidateReader lists the stand-down markers older than `within` and
// parses them into candidates. It replaces the `--stood-down-past 60` exec both
// close legs used to run.
//
// ⚠️ The rows are `<age-seconds>\t<slug>`; `ParseStoodDownCandidates` is the one
// reader of that shape, so the port produces the text it already understands
// rather than a second parser that could drift from it.
func StoodDownCandidateReader(
	stateDir string,
	now libtime.CurrentDateTimeGetter,
	within time.Duration,
) func(context.Context) ([]StoodDownCandidate, error) {
	return func(ctx context.Context) ([]StoodDownCandidate, error) {
		result := StoodDownPast(ctx, stateDir, within, time.Time(now.Now()))
		return ParseStoodDownCandidates(ctx, result.Stdout())
	}
}

// resolveLivenessDir applies an env override, then expands a `~/` default.
func resolveLivenessDir(getenv func(string) string, env, fallback, home string) string {
	if dir := getenv(env); dir != "" {
		return dir
	}
	return filepath.Join(home, strings.TrimPrefix(fallback, "~/"))
}
