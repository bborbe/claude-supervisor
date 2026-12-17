// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package fleetreset

import (
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
)

// ClearJSONDir empties a directory of `*.json` files and returns `(before, after)`.
//
// ⚠️ **The dry run's `after` is the count it WOULD leave — 0 — not the count still on
// disk.** Printing `168 → 168` under `--dry-run` would describe a no-op, which is the
// opposite of the plan the operator is approving.
func ClearJSONDir(directory string, dryRun bool) (before, after int) {
	before = CountJSONs(directory)
	if !dryRun {
		if info, err := os.Stat(directory); err == nil && info.IsDir() {
			paths := globVisible(filepath.Join(directory, "*.json"))
			for _, path := range paths {
				_ = os.Remove(path)
			}
		}
	}
	if dryRun {
		return before, 0
	}
	return before, CountJSONs(directory)
}

// ClearFile removes one store file and returns `(before, after)` — 0 in a dry run, as above.
func ClearFile(path string, before int, dryRun bool) (int, int) {
	if dryRun {
		return before, 0
	}
	_ = os.Remove(path)
	return before, FileCount(path)
}

// TaskDirs is the `--task-dir` values, else every configured vault's task directory.
//
// ⚠️ **Every failure arm returns an empty list, never a partial one.** A `vault-cli` that
// failed halfway cannot prove which vaults exist, and a reset that strips only the vaults
// it managed to read would leave the rest silently untouched.
func TaskDirs(explicit []string, deps TaskDirDeps) []string {
	if len(explicit) > 0 {
		out := make([]string, 0, len(explicit))
		for _, path := range explicit {
			if trimSpace(path) == "" {
				continue
			}
			out = append(out, expandHome(path))
		}
		return out
	}
	var raw []byte
	if deps.Override != "" {
		content, err := os.ReadFile(expandHome(deps.Override))
		if err != nil {
			return nil
		}
		raw = content
	} else {
		if deps.Run == nil {
			return nil
		}
		stdout, code, err := deps.Run([]string{"config", "list", "--output", "json"})
		if err != nil || code != 0 {
			return nil
		}
		raw = []byte(stdout)
	}
	var vaults []any
	if json.Unmarshal(raw, &vaults) != nil {
		return nil
	}
	dirs := make([]string, 0, len(vaults))
	for _, entry := range vaults {
		vault, ok := entry.(map[string]any)
		if !ok {
			continue
		}
		root := strValue(vault["path"])
		tasks := strValue(vault["tasks_dir"])
		if root != "" && tasks != "" {
			dirs = append(dirs, expandHome(filepath.Join(root, tasks)))
		}
	}
	return dirs
}

// TaskDirDeps are `task_dirs`' seams.
type TaskDirDeps struct {
	// Override is SUPERVISOR_VAULT_CONFIG, or "".
	Override string
	// Run executes `vault-cli`.
	Run func(args []string) (stdout string, code int, err error)
}

// strValue reads a trimmed string field.
func strValue(value any) string {
	text, _ := value.(string)
	return trimSpace(text)
}

// trimSpace trims ASCII whitespace.
func trimSpace(value string) string {
	start, end := 0, len(value)
	for start < end && (value[start] == ' ' || value[start] == '\t' || value[start] == '\n' || value[start] == '\r') {
		start++
	}
	for end > start && (value[end-1] == ' ' || value[end-1] == '\t' || value[end-1] == '\n' || value[end-1] == '\r') {
		end--
	}
	return value[start:end]
}

// WriteAtomic writes a file via a temp sibling and a rename, so a crash mid-write leaves
// the previous file intact rather than a truncated one.
func WriteAtomic(path, text string) error {
	tmp := path + ".fleet-reset.tmp"
	if err := os.WriteFile(tmp, []byte(text), 0o600); err != nil {
		return err
	}
	if err := os.Rename(tmp, path); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return nil
}

// TaskRow is one task file the strip can touch.
type TaskRow struct {
	Path        string
	Status      string
	Frontmatter string
	Rest        string
}

// ScanTasks returns every task file under the dirs, in a stable order.
//
// ⚠️ **A page with no frontmatter is skipped, not returned with an empty block.** The strip
// rewrites what it is given, and a page it cannot parse is one it must not touch.
func ScanTasks(dirs []string) []TaskRow {
	rows := make([]TaskRow, 0, len(dirs))
	for _, dir := range dirs {
		paths := globVisible(filepath.Join(dir, "*.md"))
		sort.Strings(paths)
		for _, path := range paths {
			raw, readErr := os.ReadFile(path)
			if readErr != nil {
				continue
			}
			frontmatter, rest := SplitFrontmatter(string(raw))
			if frontmatter == nil {
				continue
			}
			rows = append(rows, TaskRow{
				Path:        path,
				Status:      FrontmatterStatus(*frontmatter),
				Frontmatter: *frontmatter,
				Rest:        rest,
			})
		}
	}
	return rows
}

// SessionIDOf is the task's `claude_session_id`, or "" when it carries none.
func SessionIDOf(frontmatter string) string {
	match := sessionIDPattern.FindStringSubmatch(frontmatter)
	if match == nil {
		return ""
	}
	return trimSpace(strings.Trim(match[1], `'"`))
}

// sessionIDPattern matches a top-level `claude_session_id:` value.
// ⚠️ Horizontal whitespace only: `\s*` can cross a newline and capture the next line's token.
var sessionIDPattern = regexp.MustCompile(`(?m)^claude_session_id:[ \t]*(\S+)`)
