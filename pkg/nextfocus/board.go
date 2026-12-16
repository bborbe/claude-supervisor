// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package nextfocus

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

// PlanDir is where the weekly/monthly/quarterly/yearly plan notes live.
const PlanDir = "60 Periodic Notes"

// ProposalPrefix is the dedup-key prefix of a next-focus proposal card.
const ProposalPrefix = "next-focus:"

// The two answers a proposal card offers.
const (
	AddAnswer   = "add it to the plan"
	LeaveAnswer = "leave it out"
)

// Board resolves a proposal name to its page across the four board directories.
type Board struct {
	Vault    string
	TasksDir string
}

type boardDir struct {
	kind string
	path string
}

func (b Board) dirs() []boardDir {
	return []boardDir{
		{kind: "task", path: filepath.Join(b.Vault, b.TasksDir)},
		{kind: "goal", path: filepath.Join(b.Vault, "24 Goals")},
		{kind: "objective", path: filepath.Join(b.Vault, "22 Objectives")},
		{kind: "topic", path: filepath.Join(b.Vault, "23 Topics")},
	}
}

// Find returns the kind and path for name, or empty strings when no page resolves.
//
// ⚠️ Containment: a plan page is vault content and can write any wikilink it likes. Without
// this a `[[../../etc/passwd]]` link resolves outside every board dir.
func (b Board) Find(name string) (string, string) {
	if !safeName(name) {
		return "", ""
	}
	for _, dir := range b.dirs() {
		path := filepath.Join(dir.path, name+".md")
		if _, err := os.Stat(path); err == nil {
			return dir.kind, path
		}
	}
	return "", ""
}

func safeName(name string) bool {
	if name == "" || strings.HasPrefix(name, "/") || strings.HasPrefix(name, "~") {
		return false
	}
	for _, part := range strings.Split(name, "/") {
		if part == ".." {
			return false
		}
	}
	return true
}

// PagePath is the board page path for name, or "" when no page resolves.
func (b Board) PagePath(name string) string {
	_, path := b.Find(name)
	return path
}

// ReadText returns the file's text, or a short reason when it cannot be read.
func ReadText(path string) (string, string) {
	raw, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return "", "missing"
		}
		return "", "unreadable (" + errName(err) + ")"
	}
	return string(raw), ""
}

func errName(err error) string {
	if err == nil {
		return ""
	}
	text := err.Error()
	if idx := strings.Index(text, ":"); idx > 0 {
		text = text[:idx]
	}
	return text
}

var (
	fmLinePattern = regexp.MustCompile(`^([a-z_]+):\s*(.*)$`)
	fmItemPattern = regexp.MustCompile(`^\s+-\s+(.*)$`)
)

// Frontmatter reads the leading `---` block only.
func Frontmatter(text string) map[string]string {
	out := map[string]string{}
	if !strings.HasPrefix(text, "---\n") {
		return out
	}
	end := strings.Index(text[4:], "\n---")
	if end < 0 {
		return out
	}
	block := text[4 : 4+end]
	pending := ""
	for _, line := range strings.Split(block, "\n") {
		if item := fmItemPattern.FindStringSubmatch(line); item != nil && pending != "" {
			more := strings.Trim(strings.TrimSpace(item[1]), `"'`)
			if out[pending] != "" {
				out[pending] = out[pending] + ", " + more
			} else {
				out[pending] = more
			}
			continue
		}
		if match := fmLinePattern.FindStringSubmatch(line); match != nil {
			key := match[1]
			value := strings.Trim(strings.TrimSpace(match[2]), `"'`)
			out[key] = value
			if value == "" {
				pending = key
			} else {
				pending = ""
			}
			continue
		}
		pending = ""
	}
	return out
}

// IsoWeek formats day as the ISO week key `YYYY-Www`.
func IsoWeek(day time.Time) string {
	year, week := day.ISOWeek()
	return fmt.Sprintf("%04d-W%02d", year, week)
}

// PlanPath is the plan note path for one period and key.
func PlanPath(vault, period, key string) string {
	return filepath.Join(vault, PlanDir, strings.ToUpper(period[:1])+period[1:], key+".md")
}

// WeeklyRow is one parsed `### N.` block carrying at least one **Task:** link.
type WeeklyRow struct {
	Title string
	Line  int
	Names []string
}

var (
	weeklyBlockPattern = regexp.MustCompile(`^###\s+(\d+)\.\s+(.*)$`)
	headingEndPattern  = regexp.MustCompile(`^#{1,2}\s`)
	wikilinkPattern    = regexp.MustCompile(`\[\[([^\]|]+)`)
)

// ParseWeekly returns the `### N.` blocks carrying `**Task:** [[name]]`.
func ParseWeekly(text string) []WeeklyRow {
	var rows []WeeklyRow
	var cur *WeeklyRow
	for i, line := range splitLines(text) {
		if match := weeklyBlockPattern.FindStringSubmatch(line); match != nil {
			cur = &WeeklyRow{Title: strings.TrimSpace(match[2]), Line: i + 1}
			rows = append(rows, *cur)
			cur = &rows[len(rows)-1]
			continue
		}
		if cur != nil {
			if headingEndPattern.MatchString(line) {
				cur = nil
				continue
			}
			if strings.HasPrefix(line, "**Task:**") {
				cur.Names = wikilinks(line)
			}
		}
	}
	out := make([]WeeklyRow, 0, len(rows))
	for _, row := range rows {
		if len(row.Names) > 0 {
			out = append(out, row)
		}
	}
	return out
}

func wikilinks(text string) []string {
	var out []string
	for _, match := range wikilinkPattern.FindAllStringSubmatch(text, -1) {
		out = append(out, linkTarget(match[1]))
	}
	return out
}

func linkTarget(raw string) string {
	name := raw
	if idx := strings.Index(name, "#"); idx >= 0 {
		name = name[:idx]
	}
	name = strings.TrimSpace(name)
	if strings.HasSuffix(strings.ToLower(name), ".md") {
		name = name[:len(name)-3]
	}
	if idx := strings.LastIndex(name, "/"); idx >= 0 {
		name = name[idx+1:]
	}
	return strings.TrimSpace(name)
}

// splitLines matches Python's str.splitlines for the line shapes these notes carry.
func splitLines(text string) []string {
	if text == "" {
		return nil
	}
	lines := strings.Split(text, "\n")
	if strings.HasSuffix(text, "\n") {
		lines = lines[:len(lines)-1]
	}
	for i, line := range lines {
		lines[i] = strings.TrimSuffix(line, "\r")
	}
	return lines
}
