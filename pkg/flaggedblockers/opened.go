// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package flaggedblockers

import (
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"
)

// openedWindow bounds how old a taken to-open.txt.<UTC> file may be and still count as the
// previous round's opens. The round tail writes a taken file at the end of a round and the
// next round's delegate runs one wakeup cadence later (15 min default); four cadences cover
// a delayed wake. An older file is history, not the previous round — its rows are listed
// again so a row whose session ended long ago is not hidden from the open list.
const openedWindow = 60 * time.Minute

// takenName matches the round tail's taken copies of to-open.txt: to-open.txt.<UTC>, and
// captures the UTC stamp so the file's age can be read from its name.
var takenName = regexp.MustCompile(`^to-open\.txt\.(\d{8}T\d{6}Z)$`)

// OpenedRows returns the `vault|name` rows the round must not list as open again: every
// line of the pending to-open.txt and of the newest taken to-open.txt.<UTC> file when that
// file is no older than openedWindow — the record of the rows the previous round opened.
func OpenedRows(stateDir string, now time.Time) map[string]bool {
	opened := map[string]bool{}
	addFile := func(path string) {
		raw, err := os.ReadFile(path)
		if err != nil {
			return
		}
		for _, line := range strings.Split(string(raw), "\n") {
			line = strings.TrimSpace(line)
			if line != "" {
				opened[line] = true
			}
		}
	}
	addFile(filepath.Join(stateDir, "to-open.txt"))
	if newest, taken := newestTaken(stateDir); newest != "" && now.Sub(taken) <= openedWindow {
		addFile(newest)
	}
	return opened
}

// newestTaken returns the newest to-open.txt.<UTC> taken file in stateDir and its UTC
// stamp, or "" when there is none. The stamp sorts chronologically.
func newestTaken(stateDir string) (string, time.Time) {
	entries, err := os.ReadDir(stateDir)
	if err != nil {
		return "", time.Time{}
	}
	var names []string
	for _, entry := range entries {
		if !entry.IsDir() && takenName.MatchString(entry.Name()) {
			names = append(names, entry.Name())
		}
	}
	if len(names) == 0 {
		return "", time.Time{}
	}
	sort.Strings(names)
	name := names[len(names)-1]
	taken, err := time.Parse("20060102T150405Z", takenName.FindStringSubmatch(name)[1])
	if err != nil {
		return "", time.Time{}
	}
	return filepath.Join(stateDir, name), taken
}

// DropOpenedOpen removes every open or decide row already queued or opened in the
// previous round, so the round does not re-list or re-start a row it just opened, and
// records how many it dropped so the render can count them.
func DropOpenedOpen(plan *Plan, opened map[string]bool) *Plan {
	if len(opened) == 0 {
		return plan
	}
	out := *plan
	out.Blockers = make([]Blocker, 0, len(plan.Blockers))
	dropped := 0
	for _, b := range plan.Blockers {
		if (b.Action == "open" || b.Action == "decide") && opened[b.Vault+"|"+b.Name] {
			dropped++
			continue
		}
		out.Blockers = append(out.Blockers, b)
	}
	out.OpenedSkipped = dropped
	return &out
}
