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

// wroteNothingDrive is the one file the rule lives in.
const wroteNothingDrive = "agents/fleet-drive.md"

// wroteNothingMarker is one required marker and why it matters.
type wroteNothingMarker struct {
	marker string
	why    string
}

// wroteNothingRequired are the properties the drive leg must carry, each failing silently alone.
var wroteNothingRequired = []wroteNothingMarker{
	{"wrote nothing since spawn", "Without the class name a worker that never wrote keeps its ordinary disposition, and the failure reads exactly like an idle worker."},
	{"the spawn time is `spawned_at`", "A headless spawn never binds `metrics_sessions`, so that source silently skips every worker this check exists to catch. The spawn ledger records headless spawns."},
	{"never `claude_session_started`", "`claude_session_started` is a vault-ui Start-button flag, nonempty on zero tasks — a reader who reaches for it gets a check that can never fire."},
	{"a headless worker has no `classification` row", "Step 1's candidates are `CLASSIFICATION` rows and a headless worker has none (`agents/fleet-sweep-reader.md:122`), so a correct spawn time on that population still never runs."},
	{"os.path.getmtime", "`date -r <file> +%s` is GNU-only and errors on the fleet's macOS host; the portable idiom is `os.path.getmtime`, as `agents/goal-sweep-reader.md:95` already uses."},
	{"claude-wrapper spawn-ledger --json", "`spawn-ledger` is a library module behind the CLI: run bare the Python printed nothing and exited 0, so a caller reads empty stdout as 'no rows'. The `--json` CLI is what makes it executable, and it is the Go subcommand that the step now runs."},
	{"compare the first 8 characters of `session_id`", "The ledger keys on the full uuid while `CLASSIFICATION` carries an 8-char handle; an unnamed join matches nothing or, worse, duplicates rows."},
	{"`ended_at` is set", "A still-running worker satisfies `mtime <= spawned_at` exactly — long analysis, a tool call in flight, progress written only at the end — so without the exit gate every live headless worker reads as a dead one. Gate on `ended_at`, not `status`: the ledger records 824 of 1,075 rows reading `running` against 26 live sessions."},
	{"claude-wrapper session-ids --task", "The wire row carries no task reference, so without a named ledger-to-task-page join the headless branch has no stated way to run — and the marker carries `--task` because the command requires it and exits on a bare invocation, so naming the command alone is not a join that can run."},
	{"read the ledger once per round", "The ledger is an HTTP fetch with a timeout; a per-candidate call costs N round-trips."},
	{"replace(\"z\", \"+00:00\")", "A bare `fromisoformat` raises on Python < 3.11 and a naive parse compares a local offset against a UTC instant."},
	{"15-minute park window", "Without a grace window `mtime <= spawned_at` holds from the first second for any task a manager wrote before spawning, so a worker spawned moments ago is flagged at once."},
	{"| **wrote-nothing** |", "Step 5's verdict table is a closed set; a class missing from it has no ledger value and no count key, so `candidates=N` cannot reconcile."},
	{"wrote-nothing=<W>", "The hand-back's counts line must carry the new verdict, or the caller cannot read it."},
	{"the worker wrote", "A check with no opposite direction flags every row it cannot explain, which is worse than not having it."},
	{"evidence, not proof", "A task page's mtime moves when anyone writes it, so the class must not claim what the worker did — it asserts the page was not modified, and says so."},
}

// runWroteNothing ports check-wrote-nothing.py: a worker that exits having written nothing is
// reported as a failure, not as finished. Every required marker is matched case-folded.
func runWroteNothing(root string, _ []string, stdout, stderr io.Writer) int {
	data, err := os.ReadFile(filepath.Join(root, wroteNothingDrive))
	if err != nil {
		fmt.Fprintf(stderr, "wrote-nothing FAILED: %s is missing\n", wroteNothingDrive)
		return 1
	}
	text := strings.ToLower(string(data))

	var failures []string
	for _, m := range wroteNothingRequired {
		if !strings.Contains(text, strings.ToLower(m.marker)) {
			failures = append(failures, fmt.Sprintf("%s: does not carry %s.\n      %s",
				wroteNothingDrive, pyRepr(m.marker), m.why))
		}
	}
	if len(failures) > 0 {
		fmt.Fprintf(stderr, "wrote-nothing FAILED: %d problem(s)\n", len(failures))
		for _, f := range failures {
			fmt.Fprintf(stderr, "  - %s\n", f)
		}
		return 1
	}
	fmt.Fprintln(stdout,
		"wrote-nothing ok: the drive leg names the class, takes the spawn time from the spawn "+
			"ledger's `spawned_at`, refuses claude_session_started, admits the headless population, "+
			"reads mtime and the ledger with executable commands, names the join key, honours a grace "+
			"window, wires the verdict into the round's counts, and states both its positive control "+
			"and its evidential limit")
	return 0
}
