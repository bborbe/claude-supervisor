// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package nextfocus

import (
	"strconv"
	"strings"
)

// ConsumedEntryResult is one line of what a consume run did to one card.
type ConsumedEntryResult struct {
	// ItemID is the card's id; only its first eight characters are printed.
	ItemID string `json:"item_id"`
	// Action is `added` or `dismissed`.
	Action string `json:"action"`
	// Name is the task or goal the card named.
	Name string `json:"name"`
	// Block is the weekly note's block number, or 0 when none was written.
	Block int `json:"block"`
	// Row is the `## ✅ Picked` row number, or 0 when none was written.
	Row int `json:"row"`
}

// Render is the consume run's report.
//
// ⚠️ **The notes print on BOTH branches.** Dropping them on the empty branch swallowed exactly
// the failures this run exists to surface — an unhandled answer, a card carrying no payload
// name, an unreadable log line — and left "nothing to consume" reading as a clean tick.
//
// ⚠️ **The `added` line guards on block AND row.** A live note shape carries `### N.` blocks and
// no Picked table, so a guard on `block` alone printed "picked row 0" to the operator.
func Render(consumed []ConsumedEntryResult, notes []string, openCards, pending int) string {
	var lines []string
	if len(consumed) == 0 {
		lines = append(lines, "next-focus consume: nothing to consume ("+
			strconv.Itoa(pending)+" answered card(s) awaiting; "+
			strconv.Itoa(openCards)+" open)")
	} else {
		for _, entry := range consumed {
			card := entry.ItemID
			if len(card) > 8 {
				card = card[:8]
			}
			if entry.Action == "added" {
				lines = append(lines, `next-focus consume: added "`+entry.Name+`" (`+
					where(entry.Block, entry.Row)+`) — card `+card)
				continue
			}
			lines = append(lines, `next-focus consume: dismissed "`+entry.Name+`" — card `+card)
		}
	}
	for _, note := range notes {
		lines = append(lines, "  note: "+note)
	}
	return joinLines(lines)
}

// where names the artifacts an `added` entry wrote.
func where(block, row int) string {
	switch {
	case block != 0 && row != 0:
		return "block " + strconv.Itoa(block) + ", picked row " + strconv.Itoa(row)
	case block != 0:
		return "block " + strconv.Itoa(block)
	case row != 0:
		return "picked row " + strconv.Itoa(row)
	default:
		return "recorded"
	}
}

// joinLines joins with a newline, matching the Python's `"\n".join`.
func joinLines(lines []string) string {
	var b strings.Builder
	for i, line := range lines {
		if i > 0 {
			b.WriteByte('\n')
		}
		b.WriteString(line)
	}
	return b.String()
}
