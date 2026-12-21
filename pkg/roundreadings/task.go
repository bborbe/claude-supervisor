// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package roundreadings

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

// TasksDirname is the vault folder a member's tasks live in.
const TasksDirname = "25 Tasks"

var (
	// The section boundaries are scanned line by line, not by regex: Go's RE2 has
	// no lookahead, and a hand-rolled scan is also the only way to keep the
	// delimiter newline OUT of the body the way the Python's lookahead did.
	checkboxLine = regexp.MustCompile(`(?m)^\s*-\s*\[([ xX/])\]`)
	struckRow    = regexp.MustCompile(`^\s*-\s*\[ \]\s*~~\[\[[^\]]+\]\]~~`)
)

// SourceRow is the typed projection a reading needs — the fields vault-api serves
// on its task list, so the reader never opens a page's frontmatter. `MTime` is the
// page's FILE mtime, stat-ed by the caller: vault-api's `updated_at` is the
// index-build stamp, not the page mtime (measured 2026-12-14).
type SourceRow struct {
	Name      string
	Status    string
	Phase     string
	DeferDate string
	Session   string
	Sessions  []string
	Goals     []string
	BlockedBy []string
	Path      string
	MTime     float64
}

// Reader answers a reading's two questions: which rows a vault holds, and one row's
// markdown body. An interface rather than a concrete client so the reading is
// testable against a stub that returns rows and bodies without a server.
type Reader interface {
	ListRows(ctx context.Context) ([]SourceRow, error)
	Body(ctx context.Context, name string) (string, error)
}

// MTimeReader is implemented by a Reader that stats a page's file mtime on
// demand. ListRows then leaves SourceRow.MTime zero, and ResolveTrackedByMember
// asks only for the admitted rows: a vault list holds 16,786 rows, and stat-ing
// every one cost 1.7 s wall / ~0.4 s CPU of a 2.6 s invocation (measured
// 2026-12-21) to read the 9–159 mtimes a round actually uses.
type MTimeReader interface {
	MTime(path string) float64
}

// Task is one task's reading.
type Task struct {
	Name         string
	Status       string
	Phase        string
	DeferDate    string
	Session      string
	Sessions     []string
	Goals        []string
	ProgressHash string
	BlockedBy    string
	Met          string
	MTime        float64
}

// ReadTask reads one row plus its markdown body.
//
// The frontmatter fields arrive typed on the row; only the body is read as text,
// and only to hash its `# Progress` section and count its boxes. `mtime` is passed
// in because vault-api's `updated_at` is the index-build stamp, not the page's file
// mtime, so the caller stats the file.
func ReadTask(row SourceRow, body string, mtime float64) Task {
	return Task{
		Name:         row.Name,
		Status:       row.Status,
		Phase:        row.Phase,
		DeferDate:    row.DeferDate,
		Session:      row.Session,
		Sessions:     row.Sessions,
		Goals:        row.Goals,
		ProgressHash: progressHash(body),
		BlockedBy:    strings.Join(row.BlockedBy, "\n"),
		Met:          checkboxCount(body, ""),
		MTime:        mtime,
	}
}

// ResolveTrackedByMember returns the tracked tasks and the members that admitted at
// least one of them.
//
// `resolve_tracked`'s flat list erases *which* member produced a task, and a caller
// that renders one row per member cannot recover it: a member is a goal name or a task
// name, and only a task name ever equals a row's name. Measured 2026-11-08: a caller
// deriving its unresolved set from the row names alone read a goal that admitted 30
// tasks as unresolved, carrying a spurious unread row beside them.
//
// Vault-only and pure: it never touches the registry.
func ResolveTrackedByMember(
	ctx context.Context,
	reader Reader,
	members []string,
) ([]Task, []string) {
	rows, err := reader.ListRows(ctx)
	if err != nil {
		return nil, nil
	}

	memberSet := make(map[string]bool, len(members))
	for _, member := range members {
		memberSet[member] = true
	}

	tracked := make([]Task, 0, len(rows))
	matched := make(map[string]bool, len(members))
	for _, row := range rows {
		admitted := false
		for _, goal := range row.Goals {
			if memberSet[goal] {
				matched[goal] = true
				admitted = true
			}
		}
		if memberSet[row.Name] { // declared directly as a task entry
			matched[row.Name] = true
			admitted = true
		}
		if !admitted {
			continue
		}
		body, bodyErr := reader.Body(ctx, row.Name)
		if bodyErr != nil {
			// A row whose body cannot be read is still a match; it reads as no
			// progress, which the caller treats as "unchanged" rather than as a
			// verdict. Dropping it would change the match count.
			body = ""
		}
		mtime := row.MTime
		if mtimeReader, ok := reader.(MTimeReader); ok {
			mtime = mtimeReader.MTime(row.Path)
		}
		tracked = append(tracked, ReadTask(row, body, mtime))
	}

	sort.Slice(tracked, func(left, right int) bool {
		return tracked[left].Name < tracked[right].Name
	})
	names := make([]string, 0, len(matched))
	for name := range matched {
		names = append(names, name)
	}
	sort.Strings(names)
	return tracked, names
}

// progressHash hashes the task's `# Progress` section — the sweep's change signal.
//
// The boundaries are the half a reader gets wrong, and the error is silent in the
// expensive direction: measured 2026-10-01, a reader that hashed the section INCLUDING
// its heading reported a mismatch against the stored value for 37 of 38 tracked rows.
func progressHash(text string) string {
	body, _ := sectionBody(text, "Progress")
	sum := sha256.Sum256([]byte(body))
	return hex.EncodeToString(sum[:])[:16]
}

// sectionBody returns a top-level `# <heading>` section's body, excluding the newline
// that precedes the next `# ` heading.
//
// The boundaries are the half a reader gets wrong: measured 2026-10-01, a reader that
// hashed the section INCLUDING its heading reported a mismatch for 37 of 38 tracked
// rows — a near-total false-positive rate that reads as movement on every row.
func sectionBody(text, heading string) (string, bool) {
	lines := strings.Split(text, "\n")
	start := -1
	for index, line := range lines {
		if strings.TrimRight(line, " \t") == "# "+heading {
			start = index + 1
			break
		}
	}
	if start < 0 {
		return "", false
	}
	// `\s*` in the Python's pattern is greedy, so the blank line(s) immediately after
	// the heading are part of the DELIMITER, not the body. Keeping them would put a
	// leading newline into the hash and move it on every task.
	for start < len(lines) && strings.TrimSpace(lines[start]) == "" {
		start++
	}
	body := make([]string, 0, 16)
	for _, line := range lines[start:] {
		if strings.HasPrefix(line, "# ") {
			break
		}
		body = append(body, line)
	}
	return strings.Join(body, "\n"), true
}

// checkboxCount renders the section's met/total box count, or "—" when it has none.
//
// A struck row (`- [ ] ~~[[Task]]~~`) is excluded only when its box is UNTICKED: a
// struck row that was already ticked is a met box, and dropping it would hide completed
// work. Lines are split on a newline only — never a Unicode-aware split — because a
// struck row carrying one of those separators would split in two and escape the
// exclusion.
func checkboxCount(text, section string) string {
	body := text
	if section != "" {
		extracted, ok := sectionBody(text, section)
		if !ok {
			return "—"
		}
		body = extracted
	}

	boxes := make([]string, 0, 16)
	for _, line := range strings.Split(body, "\n") {
		match := checkboxLine.FindStringSubmatch(line)
		if match == nil || struckRow.MatchString(line) {
			continue
		}
		boxes = append(boxes, match[1])
	}
	if len(boxes) == 0 {
		return "—"
	}
	met := 0
	for _, box := range boxes {
		if box == "x" || box == "X" {
			met++
		}
	}
	return strconv.Itoa(met) + "/" + strconv.Itoa(len(boxes))
}

// containsString reports whether the slice holds the value.
func containsString(values []string, value string) bool {
	for _, candidate := range values {
		if candidate == value {
			return true
		}
	}
	return false
}
