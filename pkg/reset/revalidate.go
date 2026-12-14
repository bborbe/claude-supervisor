// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package reset

import (
	"context"
	"fmt"
	"path/filepath"
	"sort"

	"github.com/bborbe/errors"

	"github.com/bborbe/claude-supervisor/pkg/openitems"
)

// RevalidateDeps are the seams re-validation needs.
type RevalidateDeps struct {
	// Load reads the session's ledger.
	Load func(sid string) (map[string]any, error)
	// Save persists it.
	Save func(data map[string]any) error
	// TaskDirs is every searchable vault task directory.
	TaskDirs func() []string
	// Exists is the file probe.
	Exists func(path string) bool
	// Now is the ledger's timestamp.
	Now func() string
}

// Revalidate re-checks every open entry against the task files it claims, and returns the
// report lines.
//
// ⚠️ **The id set is asserted unchanged, and a change aborts the whole run.** Closing and
// flagging must never create or drop an entry; a run that did would be reporting on a ledger
// it had already corrupted.
//
// ⚠️ **`unknown` is reported as "task dirs not searchable", never as "task file not found".**
// The two send the operator to different places — one to a missing file, the other to a
// missing vault-cli — and the Python's own comment calls collapsing them the defect this
// check exists to remove.
func Revalidate(sid string, dry bool, deps RevalidateDeps) ([]string, error) {
	data, err := deps.Load(sid)
	if err != nil {
		return nil, err
	}
	rawItems, ok := data["items"]
	if !ok {
		return nil, errors.Errorf(context.Background(), "ledger items missing")
	}
	items, ok := rawItems.([]any)
	if !ok {
		return nil, errors.Errorf(context.Background(), "ledger items is not a list")
	}
	before := idsOf(items)
	openBefore := countOpen(items)
	dirs := deps.TaskDirs()

	var lines []string
	changed := false
	for _, raw := range items {
		item, ok := raw.(map[string]any)
		if !ok || item["state"] != "open" {
			continue
		}
		head := fmt.Sprintf("  %v %v", item["id"], item["kind"])
		if item["kind"] == "asked-of-you" {
			lines = append(lines, head+": open — resolves only on the operator's answer")
			continue
		}
		state, path := openitems.TargetState(item, dirs, deps.Exists)
		if state == openitems.StateNone {
			lines = append(lines, head+": open — names no task, no disk evidence to test")
			continue
		}
		if state != openitems.StateOK {
			reason := "task dirs not searchable"
			if state == openitems.StateUnresolvable {
				reason = "task file not found"
			}
			item["reset_flag"] = fmt.Sprintf("%s: %v", reason, item["task"])
			item["reset_flagged_at"] = deps.Now()
			changed = true
			lines = append(lines, head+": FLAGGED — "+item["reset_flag"].(string))
			continue
		}
		status := TaskStatus(path)
		switch status {
		case "completed":
			item["state"] = "closed"
			item["closed_at"] = deps.Now()
			item["closed_evidence"] = "reset: " + path + " reads status: completed"
			changed = true
			lines = append(lines, head+": CLOSED — "+path+" reads status: completed")
		case "aborted":
			item["reset_flag"] = "task aborted: " + path
			item["reset_flagged_at"] = deps.Now()
			changed = true
			lines = append(lines, head+": FLAGGED — "+path+" reads status: aborted")
		default:
			shown := status
			if shown == "" {
				shown = "?"
			}
			lines = append(lines, head+": open — "+filepath.Base(path)+" reads status: "+shown)
		}
	}
	after := idsOf(items)
	if !equalSlices(before, after) {
		return nil, errors.Errorf(context.Background(),
			"ledger id set changed during re-validation — nothing written")
	}
	openAfter := countOpen(items)
	if changed && !dry {
		if err := deps.Save(data); err != nil {
			return nil, err
		}
	}
	suffix := ""
	if dry && changed {
		suffix = " (dry-run, not written)"
	}
	summary := fmt.Sprintf(
		"  ledger   %s: %d entries before, %d after (id set identical) · open %d → %d%s",
		openitems.PathFor(sid), len(before), len(after), openBefore, openAfter, suffix)
	return append([]string{summary}, lines...), nil
}

// idsOf is the sorted entry ids.
func idsOf(items []any) []string {
	out := make([]string, 0, len(items))
	for _, raw := range items {
		if item, ok := raw.(map[string]any); ok {
			if id, ok := item["id"].(string); ok {
				out = append(out, id)
			}
		}
	}
	sort.Strings(out)
	return out
}

// countOpen counts the open entries.
func countOpen(items []any) int {
	count := 0
	for _, raw := range items {
		if item, ok := raw.(map[string]any); ok && item["state"] == "open" {
			count++
		}
	}
	return count
}

// equalSlices compares two string slices.
func equalSlices(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for index := range a {
		if a[index] != b[index] {
			return false
		}
	}
	return true
}
