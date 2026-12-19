// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

// Package approvednotstarted reports approved-but-unstarted tasks — the count,
// the oldest age, and the rows over one tick. It is the Go home of
// `scripts/approved-not-started.py`.
//
// A row is approved when `pkg.ApprovalInstant` says so, and not started when no
// live session owns its `claude_session_id`. Liveness is read from the session
// registry, the session-heartbeat store and the headless heartbeat store; an
// unreadable registry is `unknown` (exit 2), never a count of 0.
package approvednotstarted

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
	"unicode/utf16"

	libtime "github.com/bborbe/time"

	"github.com/bborbe/claude-supervisor/pkg"
	"github.com/bborbe/claude-supervisor/pkg/fleetboard"
)

// pythonFloat marshals a float the way Python's json.dumps does (123.0, not 123).
type pythonFloat float64

// MarshalJSON renders the float as Python's repr does.
func (f pythonFloat) MarshalJSON() ([]byte, error) {
	v := float64(f)
	if math.IsNaN(v) || math.IsInf(v, 0) {
		return []byte("null"), nil
	}
	abs := math.Abs(v)
	if abs >= 1e16 || (abs != 0 && abs < 1e-4) {
		return []byte(strconv.FormatFloat(v, 'g', -1, 64)), nil
	}
	text := strconv.FormatFloat(v, 'f', -1, 64)
	if !strings.Contains(text, ".") {
		text += ".0"
	}
	return []byte(text), nil
}

// Deps are the entry point's seams.
type Deps struct {
	Stdout  io.Writer
	Stderr  io.Writer
	Context context.Context
	// LiveRegistry returns the live session records in the shape
	// fleetboard.BuildGrouping reads, or ok=false when the liveness read failed.
	LiveRegistry func(ctx context.Context, registryDir, heartbeatDir string, now time.Time) (fleetboard.Registry, bool)
	// LoadClaims returns the claim ledger for tasksDir, or ok=false when unreadable.
	LoadClaims func(tasksDir string) (map[string]any, bool)
	// VaultName resolves the REGISTERED vault name for the tasks directory.
	//
	// The name is not the directory basename: a vault's on-disk directory name
	// routinely differs from its registered name (`Personal` on disk,
	// `private-personal` in config), and vault-api filters rows by the registered
	// name — a basename lookup silently returns zero rows or errors.
	VaultName func(ctx context.Context, tasksDir string) (string, error)
	// ListTasks returns the vault's task rows from vault-api. An outage is an
	// error, never an empty slice.
	ListTasks func(ctx context.Context, vault string) ([]pkg.VaultAPIRow, error)
	// VaultIndex scopes the index to the given vault roots.
	VaultIndex func(ctx context.Context, roots []string) *fleetboard.VaultIndex
	// Colours returns the colour census.
	Colours func(ctx context.Context) map[string]string
	// LoopSlugs returns the subjects whose manager loop left a record.
	LoopSlugs func() map[string]bool
	// Now returns the clock when --now is absent.
	Now func() time.Time
}

// DefaultDeps wires the entry point to the real machine.
func DefaultDeps() Deps {
	return Deps{
		Stdout:       os.Stdout,
		Stderr:       os.Stderr,
		LiveRegistry: ReadLiveRegistry,
		LoadClaims:   loadClaims,
		VaultName: func(ctx context.Context, tasksDir string) (string, error) {
			return pkg.StampCheckVaultForTasksDir(
				ctx,
				pkg.NewVaultAPILister(pkg.VaultAPIClientFromEnv(pkg.DefaultVaultAPIURL)),
				tasksDir,
			)
		},
		ListTasks: func(ctx context.Context, vault string) ([]pkg.VaultAPIRow, error) {
			return pkg.VaultAPIClientFromEnv(pkg.DefaultVaultAPIURL).ListVault(ctx, "task", vault)
		},
		VaultIndex: func(ctx context.Context, roots []string) *fleetboard.VaultIndex {
			return fleetboard.VaultIndexFromLiveVaultAPI(ctx, roots)
		},
		Colours: fleetboard.ColourCensus,
		LoopSlugs: func() map[string]bool {
			return fleetboard.LoopSlugs(fleetboard.SweepGateDir())
		},
		Now: func() time.Time { return libtime.NewCurrentDateTime().Now().Time().UTC() },
	}
}

// options are the parsed flags.
type options struct {
	tasksDir     string
	haveTasksDir bool
	registryDir  string
	heartbeatDir string
	tickMinutes  int
	now          *string
	asJSON       bool
	cohort       string
}

// Main is the Python's `main(argv)`.
func Main(argv []string, deps Deps) int {
	stdout := deps.Stdout
	if stdout == nil {
		stdout = io.Discard
	}
	stderr := deps.Stderr
	if stderr == nil {
		stderr = io.Discard
	}
	opts, code, done := parseArgs(argv, stdout, stderr)
	if done {
		return code
	}
	if !isDir(opts.tasksDir) {
		fmt.Fprintf(stderr, "❌ tasks dir not found: %s\n", opts.tasksDir)
		return 1
	}
	ctx := deps.Context
	if ctx == nil {
		fmt.Fprintln(stderr, "❌ approved-not-started requires a context")
		return 1
	}
	var now time.Time
	if opts.now != nil && *opts.now != "" {
		parsed := parseISO(opts.now)
		if parsed == nil {
			fmt.Fprintf(stderr, "❌ --now is not an ISO-8601 timestamp: %s\n", *opts.now)
			return 1
		}
		now = *parsed
	} else {
		now = deps.Now().UTC()
	}
	registry, ok := deps.LiveRegistry(ctx, opts.registryDir, opts.heartbeatDir, now)
	if !ok {
		fmt.Fprintln(stdout, "approved, not started: unknown")
		fmt.Fprintln(stdout, splitLine("unknown", "unknown"))
		fmt.Fprintln(stderr,
			"⚠️ session registry unreadable — cannot tell started from unstarted; this is not a count of 0")
		return 2
	}
	claims, claimsOK := deps.LoadClaims(opts.tasksDir)
	absTasks, err := filepath.Abs(opts.tasksDir)
	if err != nil {
		absTasks = opts.tasksDir
	}
	index := deps.VaultIndex(ctx, []string{filepath.Dir(absTasks)})
	if index == nil {
		fmt.Fprintln(stderr, "❌ vault index could not be built")
		return 1
	}
	vault, vaultErr := deps.VaultName(ctx, opts.tasksDir)
	if vaultErr != nil {
		fmt.Fprintf(stderr, "❌ cannot resolve vault for tasks dir %s: %v\n", opts.tasksDir, vaultErr)
		return 1
	}
	apiRows, listErr := deps.ListTasks(ctx, vault)
	if listErr != nil {
		fmt.Fprintf(stderr, "❌ cannot read tasks: %v\n", listErr)
		return 1
	}
	liveIDs := map[string]bool{}
	for sid := range registry {
		liveIDs[strings.ToLower(sid)] = true
	}
	rows, collectErr := collect(collectOptions{
		rows:     apiRows,
		tasksDir: opts.tasksDir,
		liveIDs:  liveIDs,
		now:      now,
		claims:   claims,
		claimsOK: claimsOK,
		index:    index,
		registry: registry,
		colours:  deps.Colours(ctx),
		slugs:    deps.LoopSlugs(),
		cache:    map[string]string{},
	})
	if collectErr != nil {
		fmt.Fprintf(stderr, "❌ cannot read tasks: %v\n", collectErr)
		return 1
	}
	if opts.cohort != "" {
		result, errText := cohortRead(rows, opts.cohort, claims, claimsOK, apiRows)
		if errText != "" {
			fmt.Fprintf(stderr, "❌ %s\n", errText)
			return 1
		}
		if err := writePythonJSON(stdout, result); err != nil {
			fmt.Fprintf(stderr, "approved-not-started: %v\n", err)
			return 1
		}
		return 0
	}
	if opts.asJSON {
		never, orphaned := split(rows)
		var claimed any = "unknown"
		if claimsOK {
			count := 0
			for _, row := range rows {
				if truthyClaim(row.Claim) {
					count++
				}
			}
			claimed = count
		}
		payload := jsonEnvelope{
			Rows:         rows,
			TickMinutes:  opts.tickMinutes,
			Count:        len(rows),
			NeverStarted: never,
			Orphaned:     orphaned,
			Claimed:      claimed,
		}
		if err := writePythonJSON(stdout, payload); err != nil {
			fmt.Fprintf(stderr, "approved-not-started: %v\n", err)
			return 1
		}
		return 0
	}
	fmt.Fprintln(stdout, render(rows, opts.tickMinutes))
	return 0
}

// jsonEnvelope is the `--json` payload, in Python key order.
type jsonEnvelope struct {
	Rows         []Row `json:"rows"`
	TickMinutes  int   `json:"tick_minutes"`
	Count        int   `json:"count"`
	NeverStarted int   `json:"never_started"`
	Orphaned     int   `json:"orphaned"`
	Claimed      any   `json:"claimed"`
}

// truthyClaim reports whether a claim value counts as present.
func truthyClaim(claim any) bool {
	switch v := claim.(type) {
	case nil:
		return false
	case string:
		return v != ""
	case map[string]any:
		return len(v) > 0
	default:
		return true
	}
}

// writePythonJSON writes v with Python's json.dump(indent=2, ensure_ascii=True).
func writePythonJSON(w io.Writer, v any) error {
	var buffer bytes.Buffer
	encoder := json.NewEncoder(&buffer)
	encoder.SetEscapeHTML(false)
	encoder.SetIndent("", "  ")
	if err := encoder.Encode(v); err != nil {
		return err
	}
	_, err := w.Write(escapeNonASCII(buffer.Bytes()))
	return err
}

// escapeNonASCII rewrites every rune outside printable ASCII as Python's
// ensure_ascii=True does.
func escapeNonASCII(in []byte) []byte {
	var out strings.Builder
	out.Grow(len(in))
	for _, r := range string(in) {
		if r < 0x7F {
			out.WriteRune(r)
			continue
		}
		if r > 0xFFFF {
			hi, lo := utf16.EncodeRune(r)
			fmt.Fprintf(&out, `\u%04x\u%04x`, hi, lo)
			continue
		}
		fmt.Fprintf(&out, `\u%04x`, r)
	}
	return []byte(out.String())
}

// isDir reports whether path is a directory.
func isDir(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.IsDir()
}

// parseArgs parses the argparse-shaped flags, matching its exit-2 refusals.
func parseArgs(argv []string, stdout, stderr io.Writer) (options, int, bool) {
	opts := options{tickMinutes: TickMinutes}
	for index := 0; index < len(argv); index++ {
		arg := argv[index]
		switch {
		case arg == "-h" || arg == "--help":
			printHelp(stdout)
			return opts, 0, true
		case arg == "--json":
			opts.asJSON = true
		case strings.HasPrefix(arg, "--json="):
			fmt.Fprintf(stderr, "approved-not-started.py: error: argument --json: ignored explicit argument %q\n",
				strings.TrimPrefix(arg, "--json="))
			return opts, 2, true
		default:
			next, handled, code := parseValueFlag(argv, index, arg, &opts, stderr)
			if handled {
				if code >= 0 {
					return opts, code, true
				}
				index = next
				continue
			}
			fmt.Fprintf(stderr, "approved-not-started.py: error: unrecognized arguments: %s\n", arg)
			return opts, 2, true
		}
	}
	if !opts.haveTasksDir {
		fmt.Fprintln(stderr,
			"approved-not-started.py: error: the following arguments are required: --tasks-dir")
		return opts, 2, true
	}
	return opts, 0, false
}

// parseValueFlag handles the flags that take one value.
func parseValueFlag(
	argv []string, index int, arg string, opts *options, stderr io.Writer,
) (int, bool, int) {
	for _, name := range []string{
		"--tasks-dir", "--registry-dir", "--heartbeat-dir", "--tick-minutes", "--now", "--cohort",
	} {
		if arg != name && !strings.HasPrefix(arg, name+"=") {
			continue
		}
		value, next, ok := flagValue(argv, index, name)
		if !ok {
			fmt.Fprintf(stderr, "approved-not-started.py: error: argument %s: expected one argument\n", name)
			return index, true, 2
		}
		switch name {
		case "--tasks-dir":
			opts.tasksDir, opts.haveTasksDir = value, true
		case "--registry-dir":
			opts.registryDir = value
		case "--heartbeat-dir":
			opts.heartbeatDir = value
		case "--tick-minutes":
			parsed, err := strconv.Atoi(value)
			if err != nil {
				fmt.Fprintf(stderr,
					"approved-not-started.py: error: argument --tick-minutes: invalid int value: %q\n",
					value)
				return index, true, 2
			}
			opts.tickMinutes = parsed
		case "--now":
			opts.now = &value
		case "--cohort":
			opts.cohort = value
		}
		return next, true, -1
	}
	return index, false, -1
}

// flagValue returns the value for one flag and the index of that value.
func flagValue(argv []string, index int, name string) (string, int, bool) {
	arg := argv[index]
	if strings.HasPrefix(arg, name+"=") {
		return strings.TrimPrefix(arg, name+"="), index, true
	}
	if index+1 >= len(argv) {
		return "", index, false
	}
	return argv[index+1], index + 1, true
}

// printHelp writes the argparse-style usage line and options.
func printHelp(stdout io.Writer) {
	fmt.Fprintln(stdout, "usage: approved-not-started.py [-h] --tasks-dir TASKS_DIR")
	fmt.Fprintln(stdout, "                                 [--registry-dir REGISTRY_DIR]")
	fmt.Fprintln(stdout, "                                 [--heartbeat-dir HEARTBEAT_DIR]")
	fmt.Fprintln(stdout, "                                 [--tick-minutes TICK_MINUTES] [--now NOW] [--json]")
	fmt.Fprintln(stdout, "                                 [--cohort COHORT]")
	fmt.Fprintln(stdout)
	fmt.Fprintln(stdout, "Approved-but-unstarted tasks (fleet/manager loop)")
	fmt.Fprintln(stdout)
	fmt.Fprintln(stdout, "options:")
	fmt.Fprintln(stdout, "  -h, --help            show this help message and exit")
	fmt.Fprintln(stdout, "  --tasks-dir TASKS_DIR")
	fmt.Fprintln(stdout, "                        the vault's task directory")
	fmt.Fprintln(stdout, "  --registry-dir REGISTRY_DIR")
	fmt.Fprintln(stdout, "                        override the session registry path")
	fmt.Fprintln(stdout, "  --heartbeat-dir HEARTBEAT_DIR")
	fmt.Fprintln(stdout, "                        override the heartbeat store")
	fmt.Fprintln(stdout, "  --tick-minutes TICK_MINUTES")
	fmt.Fprintln(stdout, "                        rows older than this are listed (default 30)")
	fmt.Fprintln(stdout, "  --now NOW             ISO-8601 'now' for tests")
	fmt.Fprintln(stdout, "  --json                emit the rows as JSON")
	fmt.Fprintln(stdout, "  --cohort COHORT       read the pinned cohort file by task_identifier (SC3) and emit")
	fmt.Fprintln(stdout, "                        remaining / moved / claimed_not_started")
}

// cohortResult is the --cohort payload in Python key order.
type cohortResult struct {
	Cohort            int `json:"cohort"`
	Malformed         int `json:"malformed"`
	Remaining         int `json:"remaining"`
	Moved             int `json:"moved"`
	ClaimedNotStarted int `json:"claimed_not_started"`
	UnclaimedMoved    int `json:"unclaimed_moved"`
}

// cohortRead is SC3's cohort read over the pinned task_identifier set.
func cohortRead(
	rows []Row, cohortPath string, claims map[string]any, claimsOK bool, apiRows []pkg.VaultAPIRow,
) (cohortResult, string) {
	raw, err := os.ReadFile(cohortPath)
	if err != nil {
		return cohortResult{}, fmt.Sprintf("cannot read cohort file %s: %v", cohortPath, err)
	}
	var decoded any
	if err := json.Unmarshal(raw, &decoded); err != nil {
		return cohortResult{}, fmt.Sprintf("cannot read cohort file %s: %v", cohortPath, err)
	}
	var members []map[string]any
	switch v := decoded.(type) {
	case []any:
		for _, item := range v {
			if m, ok := item.(map[string]any); ok {
				members = append(members, m)
			}
		}
	case map[string]any:
		items, ok := v["rows"].([]any)
		if !ok {
			return cohortResult{}, fmt.Sprintf("cohort file %s carries no rows list", cohortPath)
		}
		for _, item := range items {
			if m, ok := item.(map[string]any); ok {
				members = append(members, m)
			}
		}
	default:
		return cohortResult{}, fmt.Sprintf("cohort file %s carries no rows list", cohortPath)
	}
	malformed := 0
	ids := []string{}
	seen := map[string]bool{}
	byID := map[string]map[string]any{}
	for _, item := range members {
		ident := stringValue(item["task_identifier"])
		if ident == "" {
			malformed++
			continue
		}
		if !seen[ident] {
			seen[ident] = true
			ids = append(ids, ident)
		}
		byID[ident] = item
	}
	names := identifiersByName(apiRows)
	live := map[string]Row{}
	for _, row := range rows {
		if row.TaskIdentifier != nil && *row.TaskIdentifier != "" {
			live[*row.TaskIdentifier] = row
		}
	}
	result := cohortResult{Cohort: len(ids), Malformed: malformed}
	for _, ident := range ids {
		row, inLive := live[ident]
		var claim any
		claimUnknown := false
		if !inLive {
			name := ""
			if item, ok := byID[ident]; ok {
				name = stringValue(item["name"])
			}
			if name == "" {
				name = names[ident]
			}
			name = strings.Join(strings.Fields(name), " ")
			if !claimsOK {
				claimUnknown = true
			} else if c, ok := claims[name]; ok {
				claim = c
			}
		} else {
			claim = row.Claim
			if s, ok := claim.(string); ok && s == "unknown" {
				claimUnknown = true
			}
		}
		if claimUnknown {
			result.UnclaimedMoved++
			continue
		}
		if claim != nil {
			if claimMap, ok := claim.(map[string]any); ok {
				if strings.TrimSpace(stringValue(claimMap["worker_session_id"])) != "" {
					result.Moved++
				} else {
					result.ClaimedNotStarted++
				}
			} else {
				result.ClaimedNotStarted++
			}
			continue
		}
		if inLive && row.Assignee != nil && strings.TrimSpace(*row.Assignee) == "bborbe" {
			result.Remaining++
		} else {
			result.UnclaimedMoved++
		}
	}
	return result, ""
}

// stringValue renders a JSON value as a string, or "" for absent/null.
func stringValue(value any) string {
	switch v := value.(type) {
	case string:
		return v
	case float64:
		return strconv.FormatFloat(v, 'f', -1, 64)
	case bool:
		return strconv.FormatBool(v)
	default:
		return ""
	}
}
