// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package sessioncensus

import (
	"os"
	"strings"
	"time"
)

const (
	// startupKillMarker is the wrapper's own wording for a spawn terminated at
	// the startup deadline.
	startupKillMarker = `rested in "starting"`
	// wrapperStampLayout is the wrapper's log stamp; only the first 19 chars
	// are read.
	wrapperStampLayout = "2006/01/02 15:04:05"
)

// StartupKills counts spawns killed at the startup deadline since local
// midnight. nil means the log could not be read, which is NOT zero: publishing
// 0 for a missing log would claim a clean day the census cannot see.
func StartupKills(path string, now time.Time) *int {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil
	}
	midnight := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, now.Location())
	count := 0
	for _, line := range strings.Split(string(data), "\n") {
		if !strings.Contains(line, startupKillMarker) {
			continue
		}
		if len(line) < len(wrapperStampLayout) {
			continue
		}
		stamp, err := time.ParseInLocation(wrapperStampLayout, line[:len(wrapperStampLayout)], now.Location())
		if err != nil {
			continue
		}
		if !stamp.Before(midnight) {
			count++
		}
	}
	return &count
}
