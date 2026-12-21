// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

// Package restartworker is the Go home of `scripts/restart-worker.py`'s guard half —
// the session GUARD library the fleet's scripts share.
//
// The kill+resume this file once performed lives in `claude-wrapper --restart-session`
// (`pkg/restart.go`). What remains is the guard half, and every guard it serves reuses
// the Go package that already owns it:
//
//   - `restart-worker <session-id> --dry-run` — the dry-run refusal probe
//     (`pkg/stalledtabs.DryRunRefusal`), the script's one surviving entry point, with
//     the same stdout and exit codes.
//   - `restart-worker --entries [--sessions-dir DIR]` — the registry entries
//     (`pkg/sessionidentity`), JSON.
//   - `restart-worker --resolve-owned <session-id> [--sessions-dir DIR]` — the
//     owning-pid rule (`pkg/closeidletab.ResolveOwnedTarget`), JSON.
//   - `restart-worker --find-target <session-id> [--sessions-dir DIR]` — the
//     first-match lookup `restart-precheck.py` needs, JSON.
//   - `restart-worker --held-reason <session-id>` — the operator hold's reason
//     (`pkg/managerfleet.HeldReason`), JSON.
//
// The Python consumers (`close-worker.py`, `reap-idle-headless.py`,
// `restart-precheck.py`) call this verb instead of loading the script by path.
package restartworker

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/bborbe/claude-supervisor/pkg/closeidletab"
	"github.com/bborbe/claude-supervisor/pkg/managerfleet"
	"github.com/bborbe/claude-supervisor/pkg/sessionidentity"
	"github.com/bborbe/claude-supervisor/pkg/stalledtabs"
)

// Refusal tokens the entry point prints, spelled exactly as the Python script's are.
const (
	// TokenRestartNotHere is the script's answer to any invocation without `--dry-run`.
	TokenRestartNotHere = "restart-not-here"
	// TokenMissingSession is the answer to a `--dry-run` invocation with no session id.
	TokenMissingSession = "missing-session-id"
)

// Run is the `claude-wrapper restart-worker` entry point.
func Run(ctx context.Context, argv []string, out, errOut io.Writer) int {
	query := parseQuery(argv)
	if query.active {
		return runQuery(ctx, query, out, errOut)
	}
	return runParity(ctx, argv, out)
}

// query is the additive consumer surface: the JSON reads the Python consumers need
// from the Go guards.
type query struct {
	entries      bool
	resolveOwned string
	findTarget   string
	heldReason   string
	sessionsDir  string
	active       bool
}

// parseQuery reads the additive query flags. An invocation carrying none of them is the
// parity path (`runParity`).
func parseQuery(argv []string) query {
	var parsed query
	for i := 0; i < len(argv); i++ {
		arg := argv[i]
		switch {
		case arg == "--entries":
			parsed.entries, parsed.active = true, true
		case arg == "--resolve-owned" && i+1 < len(argv):
			parsed.resolveOwned, parsed.active = argv[i+1], true
			i++
		case arg == "--find-target" && i+1 < len(argv):
			parsed.findTarget, parsed.active = argv[i+1], true
			i++
		case arg == "--held-reason" && i+1 < len(argv):
			parsed.heldReason, parsed.active = argv[i+1], true
			i++
		case arg == "--sessions-dir" && i+1 < len(argv):
			parsed.sessionsDir = argv[i+1]
			i++
		case strings.HasPrefix(arg, "--sessions-dir="):
			parsed.sessionsDir = strings.TrimPrefix(arg, "--sessions-dir=")
		}
	}
	return parsed
}

// runParity is `scripts/restart-worker.py`'s `__main__` contract at the pin: the first
// non-`--` token is the session id, `--dry-run` anywhere in argv selects the probe, and
// any other invocation is refused `restart-not-here`.
func runParity(ctx context.Context, argv []string, out io.Writer) int {
	dryRun := false
	positional := make([]string, 0, len(argv))
	for _, arg := range argv {
		if arg == "--dry-run" {
			dryRun = true
			continue
		}
		if strings.HasPrefix(arg, "--") {
			continue
		}
		positional = append(positional, arg)
	}
	if !dryRun {
		fmt.Fprintln(out, TokenRestartNotHere)
		fmt.Fprintf(out,
			"❌ %s: this script is the guard library — a restart goes through "+
				"`claude-wrapper --restart-session`. Only `--dry-run` is served here.\n",
			TokenRestartNotHere)
		return 1
	}
	if len(positional) == 0 {
		fmt.Fprintln(out, TokenMissingSession)
		fmt.Fprintf(out, "❌ %s: a session id is required\n", TokenMissingSession)
		return 1
	}
	stdout, code := stalledtabs.DryRunRefusal(ctx, positional[0])
	fmt.Fprint(out, stdout)
	return code
}

// entryJSON is one registry record in the query payloads.
type entryJSON struct {
	Path   string         `json:"path"`
	Record map[string]any `json:"record"`
}

// entriesPayload is the `--entries` answer.
type entriesPayload struct {
	OK      bool        `json:"ok"`
	Entries []entryJSON `json:"entries"`
}

// targetPayload is the `--resolve-owned` and `--find-target` answer.
//
// `kind` is `owned` / `found` / `ambiguous` / `none`, matching the Python functions'
// three outcomes: one record, several claimants, or no entry claims the id.
type targetPayload struct {
	OK      bool           `json:"ok"`
	Kind    string         `json:"kind,omitempty"`
	Path    string         `json:"path,omitempty"`
	Record  map[string]any `json:"record,omitempty"`
	Note    string         `json:"note,omitempty"`
	Matches []entryJSON    `json:"matches,omitempty"`
}

// heldReasonPayload is the `--held-reason` answer.
type heldReasonPayload struct {
	Held   bool   `json:"held"`
	Reason string `json:"reason,omitempty"`
}

// runQuery answers one of the additive consumer queries.
func runQuery(ctx context.Context, parsed query, out, errOut io.Writer) int {
	records, ok := sessionidentity.NewRegistry(parsed.sessionsDir).ReadEntries()
	switch {
	case parsed.resolveOwned != "":
		return writeJSON(out, errOut, resolveOwnedPayload(ctx, records, ok, parsed.resolveOwned))
	case parsed.findTarget != "":
		return writeJSON(out, errOut, findTargetPayload(records, ok, parsed.findTarget))
	case parsed.heldReason != "":
		reason, held := managerfleet.HeldReason(holdStorePath(), parsed.heldReason)
		return writeJSON(out, errOut, heldReasonPayload{Held: held, Reason: reason})
	default:
		payload := entriesPayload{OK: ok, Entries: []entryJSON{}}
		if ok {
			payload.Entries = entryJSONs(records)
		}
		return writeJSON(out, errOut, payload)
	}
}

// resolveOwnedPayload is `resolve_owned_target` through the close path's owning-pid
// guard (`pkg/closeidletab.ResolveOwnedTarget`).
func resolveOwnedPayload(
	ctx context.Context, records []sessionidentity.Record, ok bool, sid string,
) targetPayload {
	if !ok {
		return targetPayload{OK: false}
	}
	record, ambiguous, note := closeidletab.ResolveOwnedTarget(ctx, records, sid)
	switch {
	case record != nil:
		return targetPayload{OK: true, Kind: "owned", Path: record.Path, Record: record.Data, Note: note}
	case len(ambiguous) > 0:
		return targetPayload{OK: true, Kind: "ambiguous", Matches: entryJSONs(ambiguous)}
	default:
		return targetPayload{OK: true, Kind: "none"}
	}
}

// findTargetPayload is `find_target`: the single record carrying sid, `ambiguous` when
// more than one does, `none` when none does — first-match by claimant count, never by
// liveness.
func findTargetPayload(
	records []sessionidentity.Record, ok bool, sid string,
) targetPayload {
	if !ok {
		return targetPayload{OK: false}
	}
	matches := make([]sessionidentity.Record, 0, 1)
	for _, record := range records {
		if value, _ := record.Data["sessionId"].(string); value == sid {
			matches = append(matches, record)
		}
	}
	switch len(matches) {
	case 0:
		return targetPayload{OK: true, Kind: "none"}
	case 1:
		return targetPayload{OK: true, Kind: "found", Path: matches[0].Path, Record: matches[0].Data}
	default:
		return targetPayload{OK: true, Kind: "ambiguous", Matches: entryJSONs(matches)}
	}
}

// entryJSONs renders registry records as the query payload rows.
func entryJSONs(records []sessionidentity.Record) []entryJSON {
	out := make([]entryJSON, 0, len(records))
	for _, record := range records {
		out = append(out, entryJSON{Path: record.Path, Record: record.Data})
	}
	return out
}

// writeJSON emits the payload on stdout. An unreadable registry is `ok: false` with exit
// 0 — the caller reads `ok`, exactly as the Python checked for `None`.
func writeJSON(out, errOut io.Writer, payload any) int {
	if err := json.NewEncoder(out).Encode(payload); err != nil {
		fmt.Fprintf(errOut, "restart-worker: %v\n", err)
		return 1
	}
	return 0
}

// holdStorePath is the operator's session-holds JSON: `SUPERVISOR_SESSION_HOLDS`, else
// `~/.claude/state/session-holds.json`.
func holdStorePath() string {
	if value := os.Getenv("SUPERVISOR_SESSION_HOLDS"); value != "" {
		return expandHome(value)
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	return filepath.Join(home, ".claude", "state", "session-holds.json")
}

// expandHome expands a leading `~` in path.
func expandHome(path string) string {
	if path != "~" && !strings.HasPrefix(path, "~/") {
		return path
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return path
	}
	if path == "~" {
		return home
	}
	return filepath.Join(home, path[2:])
}
