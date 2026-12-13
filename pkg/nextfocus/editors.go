// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package nextfocus

import (
	"errors"
	"strconv"
	"strings"
)

// ErrNoBlock is returned when the weekly note carries no `### N.` block to number from.
var ErrNoBlock = errors.New("the weekly note carries no `### N.` block to number from")

// InsertBlock inserts a `### N.` block after the LAST existing one, inside its section.
//
// `parse_weekly` closes a block on any `^#{1,2} ` heading, so the block must sit before the next
// heading — appending it at EOF would put it outside the section a reader lands in.
func InsertBlock(lines []string, number int, name string) ([]string, error) {
	starts := make([]int, 0, 8)
	for i, line := range lines {
		if blockPattern.MatchString(line) {
			starts = append(starts, i)
		}
	}
	if len(starts) == 0 {
		return nil, ErrNoBlock
	}
	last := starts[len(starts)-1]
	end := len(lines)
	for i := last + 1; i < len(lines); i++ {
		if tableEndPattern.MatchString(lines[i]) {
			end = i
			break
		}
	}
	block := []string{
		"### " + strconv.Itoa(number) + ". 📌 " + name,
		"",
		"**Task:** [[" + name + "]]",
		"",
	}
	out := make([]string, 0, len(lines)+len(block))
	out = append(out, lines[:end]...)
	out = append(out, block...)
	out = append(out, lines[end:]...)
	return out, nil
}

// pickedTable is the `## ✅ Picked` heading index and its numbered row indices, or -1 and nil.
func pickedTable(lines []string) (int, []int) {
	heading := -1
	for i, line := range lines {
		if pickedHeadingPattern.MatchString(line) {
			heading = i
			break
		}
	}
	if heading < 0 {
		return -1, nil
	}
	var rows []int
	for i := heading + 1; i < len(lines); i++ {
		if tableEndPattern.MatchString(lines[i]) {
			break
		}
		if pickedRowPattern.MatchString(lines[i]) {
			rows = append(rows, i)
		}
	}
	return heading, rows
}

// InsertPickedRow appends a row, numbered from the table itself, reporting the row number and
// whether one was written.
//
// ⚠️ **The row number comes from THIS table, never from the `### N.` block number.** A weekly
// note routinely carries far more blocks than Picked rows (W44: 72 blocks, 42 rows), so reusing
// the block number appends `| 73 |` after row 42 and rewrites the heading to `(73)`.
//
// ⚠️ **Blank lines are skipped before the header.** Real notes put a blank line between the
// heading and the table header, so skipping only `|` lines from `heading+1` exits on that blank
// and inserts the row ABOVE the header, outside the table.
func InsertPickedRow(lines []string, name, why string) ([]string, int, bool) {
	heading, rows := pickedTable(lines)
	if heading < 0 {
		return lines, 0, false
	}
	if len(rows) == 0 {
		at := heading + 1
		for at < len(lines) && strings.TrimSpace(lines[at]) == "" {
			at++
		}
		start := at
		for at < len(lines) && strings.HasPrefix(strings.TrimLeft(lines[at], " \t"), "|") {
			at++
		}
		if at == start {
			// The heading has no table under it — refuse rather than writing a row line into
			// whatever prose follows the heading.
			return lines, 0, false
		}
		number := pickedCount(lines[heading]) + 1
		row := "| " + strconv.Itoa(number) + " | 📌 " + name + " | " + why + " |"
		return insertAt(lines, at, row), number, true
	}
	highest := 0
	for _, i := range rows {
		if n := pickedRowNumber(lines[i]); n > highest {
			highest = n
		}
	}
	number := highest + 1
	row := "| " + strconv.Itoa(number) + " | 📌 " + name + " | " + why + " |"
	return insertAt(lines, rows[len(rows)-1]+1, row), number, true
}

// insertAt inserts one line at index `at`.
func insertAt(lines []string, at int, line string) []string {
	out := make([]string, 0, len(lines)+1)
	out = append(out, lines[:at]...)
	out = append(out, line)
	out = append(out, lines[at:]...)
	return out
}

// pickedCount reads the `(N)` from a `## ✅ Picked (N)` heading.
func pickedCount(heading string) int {
	match := pickedHeadingPattern.FindStringSubmatch(heading)
	if match == nil {
		return 0
	}
	n, err := strconv.Atoi(match[1])
	if err != nil {
		return 0
	}
	return n
}

// pickedRowNumber reads the leading number of a table row.
func pickedRowNumber(row string) int {
	match := pickedRowPattern.FindStringSubmatch(row)
	if match == nil {
		return 0
	}
	n, err := strconv.Atoi(match[1])
	if err != nil {
		return 0
	}
	return n
}

// BumpPickedCount rewrites the heading's own count, leaving the note unchanged when it carries
// no Picked table.
func BumpPickedCount(lines []string, number int) []string {
	heading, _ := pickedTable(lines)
	if heading < 0 {
		return lines
	}
	out := make([]string, len(lines))
	copy(out, lines)
	out[heading] = "## ✅ Picked (" + strconv.Itoa(number) + ")"
	return out
}
