// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package flaggedtriage

import (
	"slices"
	"unicode/utf8"

	"github.com/bborbe/claude-supervisor/pkg"
)

// The brief's limits, in characters.
const (
	briefLimit      = 2500
	briefWaitLimit  = 400
	briefEntryLimit = 400
	briefBoxLimit   = 200
	briefBoxes      = 8
	briefEntries    = 3
	// briefEnds is how many entries of each end stand in for the newest ones.
	briefEnds = 2
)

// Brief is what a reader needs to judge a wait no probe decides, so the reader
// does not have to open the page.
type Brief struct {
	WaitText   string `json:"wait_text"`
	WaitSource string `json:"wait_source"`
	DeferDate  string `json:"defer_date"`
	ParkEvent  string `json:"park_event"`
	// OpenGatingBoxes and OpenTasks are the page's first open boxes.
	OpenGatingBoxes []string `json:"open_gating_boxes"`
	OpenTasks       []string `json:"open_tasks"`
	// Progress holds the newest entries, newest first. When the stamps do not say
	// which end of the page is newer, it holds entries from both, in page order.
	Progress      []string `json:"progress"`
	ProgressOrder string   `json:"progress_order"`
	// Omitted counts the boxes and entries left out to stay within the limits.
	Omitted int `json:"omitted"`
}

// newBrief cuts the page to its limits. What still exceeds the total goes in the
// order a reader misses it least: tasks, then gating boxes, then older entries.
func newBrief(wait waitText, page pkg.VaultWaitPage) *Brief {
	entries, order, omitted := briefProgress(progressEntries(page.Body))
	brief := &Brief{
		WaitText:   clip(oneLine(wait.Text), briefWaitLimit),
		WaitSource: wait.Source,
		DeferDate:  page.DeferDate,
		ParkEvent:  clip(oneLine(page.ParkEvent), briefWaitLimit),

		ProgressOrder: order,
	}
	take := func(texts []string, count, limit int) []string {
		out := make([]string, 0, count)
		for _, text := range texts[:min(count, len(texts))] {
			out = append(out, clip(oneLine(text), limit))
		}
		return out
	}
	gating := openBoxes(page.Body, gatingHeadingRe)
	tasks := openBoxes(page.Body, tasksHeadingRe)
	brief.OpenGatingBoxes = take(gating, briefBoxes, briefBoxLimit)
	brief.OpenTasks = take(tasks, briefBoxes, briefBoxLimit)
	brief.Progress = take(entries, len(entries), briefEntryLimit)
	brief.Omitted = omitted + len(gating) + len(tasks) -
		len(brief.OpenGatingBoxes) - len(brief.OpenTasks)
	for _, list := range []*[]string{&brief.OpenTasks, &brief.OpenGatingBoxes, &brief.Progress} {
		for brief.size() > briefLimit && len(*list) > 1 {
			*list = (*list)[:len(*list)-1]
			brief.Omitted++
		}
	}
	return brief
}

// briefProgress picks the entries a reader sees, says how they are ordered, and
// counts the entries it dropped.
func briefProgress(entries []entry) (texts []string, order string, omitted int) {
	total := len(entries)
	order = "newest first"
	if count := len(entries); count > 1 {
		first, last := entries[0], entries[count-1]
		switch {
		case last.after(first):
			slices.Reverse(entries)
		case !prepends(entries):
			order = "unknown"
			if count > 2*briefEnds {
				entries = slices.Concat(entries[:briefEnds], entries[count-briefEnds:])
			}
		}
	}
	if order != "unknown" {
		entries = entries[:min(briefEntries, len(entries))]
	}
	for _, e := range entries {
		texts = append(texts, e.text)
	}
	return texts, order, total - len(entries)
}

// size is the brief's text length in characters, without the JSON around it.
func (b *Brief) size() int {
	total := 0
	for _, text := range slices.Concat(
		[]string{b.WaitText, b.WaitSource, b.DeferDate, b.ParkEvent},
		b.OpenGatingBoxes, b.OpenTasks, b.Progress,
	) {
		total += utf8.RuneCountInString(text)
	}
	return total
}
