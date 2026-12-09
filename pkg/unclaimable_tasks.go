// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/bborbe/errors"
)

// This is a port of claude-supervisor's `scripts/unclaimable-tasks.py`: the fleet
// digest's `unclaimable:` section.
//
// A task whose `target_vault` is empty or absent is claimed by no controller: the
// non-owning controller drops it as cross-vault traffic and the legacy-default one
// cannot recreate a file already at the title path. Since agent-task-controller
// v0.26.12 the create path refuses such a command outright, but a file written before
// that guard — or by a producer that predates it — is still unclaimable, and nothing
// reports it. This is that report.
//
// The digest's existing rows are session-keyed, and the defect case has no pod and no
// session to key on, which is why this section is deliberately independent of the
// roster: it reads the vault, not the fleet.
//
// ⚠️ The window is `created_date`, else `job_started_at` — NEVER file mtime. Measured
// 2026-11-11: mtime is the clone date on most of these files, so an mtime window
// reported 9,624 "recent" emissions when the true number was zero. A file with neither
// field is UNDATED and counted separately; it cannot be placed in the window at all.
//
// ⚠️ Only agent-minted records are in scope — a file carrying `task_type`. A planning
// vault's hand-written rows legitimately have no `target_vault`, and counting them added
// 368 false "recent" hits in the same measurement.

const (
	// UnclaimableDefaultSince is the window's default start.
	UnclaimableDefaultSince = "2026-11-01"
	// UnclaimableExitOK is a completed render.
	UnclaimableExitOK = 0
	// UnclaimableExitUsage is an unreadable `--limit`.
	UnclaimableExitUsage = 2
	// UnclaimableExitNoRoots is a pass that resolved no agent runtime vault. It is a
	// failed read, never an empty result: a hardcoded home-directory guess is wrong on
	// any other machine and, worse, silently scans a directory that is not the fleet's.
	UnclaimableExitNoRoots = 1
)

// unclaimableRuntimeVaults are the vaults an agent mints records into. A planning
// vault's `25 Tasks/` holds hand-written rows that legitimately carry no `target_vault`.
var unclaimableRuntimeVaults = map[string]bool{
	"private-agent": true,
	"seibert-agent": true,
}

// unclaimableFieldRe reads one `key: value` frontmatter line.
var unclaimableFieldRe = regexp.MustCompile(`^([A-Za-z0-9_]+):\s*(.*)$`)

// UnclaimableRow is one unclaimable record.
type UnclaimableRow struct {
	File           string `json:"file"`
	Path           string `json:"path"`
	TaskIdentifier string `json:"task_identifier"`
	TaskType       string `json:"task_type"`
	Status         string `json:"status"`
	Touched        string `json:"touched"`
}

// UnclaimableConfig is one render's inputs.
type UnclaimableConfig struct {
	// Since is the earliest window date counted as recent.
	Since string
	// Limit caps the recent rows printed; zero uses the Python's default of 10.
	Limit int
	// Roots overrides the configured vaults (fixtures).
	Roots []string
	// JSON selects the envelope instead of the section.
	JSON bool
}

// unclaimableJSONEnvelope is the `--json` payload.
//
// `unreadable` is carried here too: a JSON consumer that lost it would read a partial
// scan as a complete one.
type unclaimableJSONEnvelope struct {
	Since      string           `json:"since"`
	AllTime    int              `json:"all_time"`
	Recent     int              `json:"recent"`
	Undated    int              `json:"undated"`
	Unreadable int              `json:"unreadable"`
	Rows       []UnclaimableRow `json:"rows"`
}

// RunUnclaimableTasks renders the digest's `unclaimable:` section and returns the
// process exit code.
func RunUnclaimableTasks(
	ctx context.Context,
	cfg UnclaimableConfig,
	stdout io.Writer,
	stderr io.Writer,
) int {
	since := cfg.Since
	if since == "" {
		since = UnclaimableDefaultSince
	}
	limit := cfg.Limit
	// ⚠️ `limit < 0` is "unset" and falls back to the flag's own default; `limit == 0`
	// is a caller who asked for NO rows, which the Python honoured as `recent[:0]`.
	// Clamping 0 up to 10 would print ten rows to a caller who asked for none.
	if limit < 0 {
		limit = 10
	}

	roots := cfg.Roots
	unreadable := 0
	if len(roots) == 0 {
		resolved, err := UnclaimableVaultRoots(ctx)
		if err != nil {
			fmt.Fprintf(stderr, "unclaimable-tasks: %v\n", err)
			return UnclaimableExitNoRoots
		}
		roots = resolved
	}

	found, unreadableCount, cancelled := UnclaimableScan(ctx, roots)
	if cancelled {
		// ⚠️ A cancelled walk is a FAILED read, never a short one. Rendering the rows it
		// reached would print a complete-looking count for a partial scan — the exact
		// false-quiet this section exists to prevent. `expired-defer` fails the same way.
		fmt.Fprintln(stdout, "unclaimable:")
		fmt.Fprintln(stdout, "  UNKNOWN (read failed — scan cancelled)")
		return UnclaimableExitNoRoots
	}
	unreadable = unreadableCount
	recent := make([]UnclaimableRow, 0)
	undated := make([]UnclaimableRow, 0)
	for _, row := range found {
		if row.Touched == "" {
			undated = append(undated, row)
			continue
		}
		if row.Touched >= since {
			recent = append(recent, row)
		}
	}

	if cfg.JSON {
		encoded, err := json.MarshalIndent(unclaimableJSONEnvelope{
			Since:      since,
			AllTime:    len(found),
			Recent:     len(recent),
			Undated:    len(undated),
			Unreadable: unreadable,
			Rows:       recent,
		}, "", "  ")
		if err != nil {
			fmt.Fprintf(stderr, "unclaimable-tasks: encode failed: %v\n", err)
			return UnclaimableExitNoRoots
		}
		fmt.Fprintln(stdout, string(encoded))
		return UnclaimableExitOK
	}

	fmt.Fprintln(stdout, "unclaimable:")
	if len(found) == 0 {
		// A clean result is only clean if the scan could read what it swept. With an
		// unreadable file in the tree, "none" would read exactly like a healthy fleet.
		if unreadable > 0 {
			fmt.Fprintf(stdout,
				"  UNKNOWN (partial scan) — %d file(s) unreadable, "+
					"so an empty result cannot be asserted\n", unreadable)
			return UnclaimableExitOK
		}
		fmt.Fprintln(stdout, "  none — no agent-minted task carries an empty target_vault")
		return UnclaimableExitOK
	}
	for _, row := range recent[:unclaimableMin(limit, len(recent))] {
		blocked := "—"
		if row.TaskType == "pr-review" {
			blocked = row.File
		}
		fmt.Fprintf(stdout, "  %-40s %-18s %-12s %s  (blocks: %s)\n",
			unclaimableOrDash(row.TaskIdentifier),
			row.TaskType,
			unclaimableOrDash(row.Status),
			row.File,
			blocked,
		)
	}
	if len(recent) > limit {
		fmt.Fprintf(stdout, "  … and %d more\n", len(recent)-limit)
	}
	// Undated rows are subtracted from `historical`, not counted in both. They are a
	// row set with no window date, so leaving them inside `historical` made the three
	// numbers exceed the total.
	counts := fmt.Sprintf("  recent: %d (since %s) · historical: %d · undated: %d",
		len(recent), since, len(found)-len(recent)-len(undated), len(undated))
	if unreadable > 0 {
		counts += fmt.Sprintf(" · unreadable: %d", unreadable)
	}
	fmt.Fprintln(stdout, counts)
	if len(recent) > 0 {
		fmt.Fprintln(stdout, "  ⚠️ recently minted — the mint is still producing the empty field")
	} else {
		fmt.Fprintln(stdout, "  no recent emissions")
	}
	return UnclaimableExitOK
}

// UnclaimableVaultRoots resolves the agent runtime vaults' task and goal directories
// from vault-cli's config.
//
// ⚠️ **No fallback path list.** An empty resolution is a failed read, never an empty
// result.
func UnclaimableVaultRoots(ctx context.Context) ([]string, error) {
	runCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	command := exec.CommandContext(runCtx, "vault-cli", "--output", "json", "config", "list")
	out, err := command.Output()
	if err != nil {
		return nil, errors.Wrapf(ctx, err,
			"no agent runtime vault resolved from vault-cli config; "+
				"refusing to report 'none' for a pass that scanned nothing")
	}
	var vaults []struct {
		Path     string `json:"path"`
		TasksDir string `json:"tasks_dir"`
		GoalsDir string `json:"goals_dir"`
	}
	if err := json.Unmarshal(out, &vaults); err != nil {
		return nil, errors.Wrapf(ctx, err,
			"no agent runtime vault resolved from vault-cli config; "+
				"refusing to report 'none' for a pass that scanned nothing")
	}
	roots := make([]string, 0)
	seen := make(map[string]bool)
	for _, vault := range vaults {
		path := expandedDir(vault.Path)
		if path == "" {
			continue
		}
		// ⚠️ Resolve to the real path before anything else, exactly as the Python's
		// `os.path.realpath` did. Two configured vaults that resolve to the same
		// directory (a symlink and its target, or the `~/Documents/Obsidian/Personal`
		// alias) must count once: keyed on the configured path they would be scanned
		// twice, double-counting every unclaimable row in the digest.
		if resolved, err := filepath.EvalSymlinks(path); err == nil {
			path = resolved
		}
		if !unclaimableRuntimeVaults[filepath.Base(path)] {
			continue
		}
		for _, sub := range []string{vault.TasksDir, vault.GoalsDir} {
			if sub == "" {
				continue
			}
			candidate := filepath.Join(path, sub)
			if seen[candidate] {
				continue
			}
			if info, err := os.Stat(candidate); err == nil && info.IsDir() {
				seen[candidate] = true
				roots = append(roots, candidate)
			}
		}
	}
	if len(roots) == 0 {
		return nil, errors.Errorf(ctx,
			"no agent runtime vault resolved from vault-cli config; "+
				"refusing to report 'none' for a pass that scanned nothing")
	}
	return roots, nil
}

// UnclaimableScan returns the unclaimable rows under the roots, sorted newest first, and
// the number of files it could not read.
//
// ⚠️ **The walk is cancellable**, so a caller whose turn ends stops rather than reading
// a few thousand task files nobody will render — and `cancelled` is returned so the
// caller can refuse to render a partial scan as a complete one. A silent break here is
// the "partial scan reads clean" failure this section exists to prevent.
func UnclaimableScan(ctx context.Context, roots []string) ([]UnclaimableRow, int, bool) {
	found := make([]UnclaimableRow, 0)
	unreadable := 0
	cancelled := false
	for _, root := range roots {
		if ctx.Err() != nil {
			cancelled = true
			break
		}
		entries, err := os.ReadDir(root)
		if err != nil {
			unreadable++
			continue
		}
		for _, entry := range entries {
			if ctx.Err() != nil {
				cancelled = true
				break
			}
			if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".md") {
				continue
			}
			path := filepath.Join(root, entry.Name())
			fields, ok := UnclaimableFrontmatter(path)
			if !ok {
				// Recorded, not swallowed: an unreadable task file is skipped by every
				// sweep, so a silent skip here reads exactly like a clean scan.
				unreadable++
				continue
			}
			if fields["task_type"] == "" {
				continue
			}
			if fields["target_vault"] != "" {
				continue
			}
			found = append(found, UnclaimableRow{
				File:           entry.Name(),
				Path:           path,
				TaskIdentifier: fields["task_identifier"],
				TaskType:       fields["task_type"],
				Status:         fields["status"],
				Touched:        UnclaimableWindowDate(fields),
			})
		}
	}
	sort.SliceStable(found, func(i, j int) bool {
		if found[i].Touched != found[j].Touched {
			return found[i].Touched > found[j].Touched
		}
		return found[i].File > found[j].File
	})
	return found, unreadable, cancelled
}

// UnclaimableFrontmatter returns a task file's frontmatter fields, and ok=false when the
// file could not be read.
func UnclaimableFrontmatter(path string) (map[string]string, bool) {
	fields := map[string]string{}
	body, err := os.ReadFile(path)
	if err != nil {
		return fields, false
	}
	lines := strings.Split(string(body), "\n")
	if len(lines) == 0 || strings.TrimSpace(lines[0]) != "---" {
		return fields, true
	}
	for _, line := range lines[1:] {
		if strings.TrimSpace(line) == "---" {
			break
		}
		match := unclaimableFieldRe.FindStringSubmatch(line)
		if match == nil {
			continue
		}
		value := strings.TrimSpace(match[2])
		value = strings.Trim(value, `"`)
		value = strings.Trim(value, `'`)
		fields[match[1]] = value
	}
	return fields, true
}

// UnclaimableWindowDate returns the row's window date: `created_date`, else
// `job_started_at`, truncated to its first ten characters.
func UnclaimableWindowDate(fields map[string]string) string {
	for _, key := range []string{"created_date", "job_started_at"} {
		value := fields[key]
		if value == "" {
			continue
		}
		if len(value) > 10 {
			return value[:10]
		}
		return value
	}
	return ""
}

// unclaimableOrDash renders an absent field as the em dash the section uses.
func unclaimableOrDash(value string) string {
	if value == "" {
		return "—"
	}
	return value
}

func unclaimableMin(a, b int) int {
	if a < b {
		return a
	}
	return b
}
