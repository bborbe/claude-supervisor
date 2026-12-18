// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package reapcloser

import (
	"encoding/json"
	"strings"
)

// CloserScan is one transcript scan: the closer line plus the whole message
// text the checks reading a `🔴 BLOCKED` state line need.
type CloserScan struct {
	Timestamp  string
	YouLine    string
	Message    string
	HasMessage bool
	Found      bool
}

// Scan ports `reap-closer.py`'s `last_closer_scan`: one backward scan returning
// the timestamp, the last `👤 You:` line, and the message text (or no message
// when the closer was salvaged from a partial line).
//
//nolint:gocognit // mirrors reap-closer.py's scan loop.
func Scan(path string, maxBytes int64) (CloserScan, error) {
	tail, err := TailLines(path, maxBytes)
	if err != nil {
		return CloserScan{}, err
	}
	for _, raw := range tail.Lines {
		var record transcriptRecord
		if json.Unmarshal([]byte(raw), &record) != nil {
			if timestamp, line, ok := partialCloser(raw); ok {
				return CloserScan{Timestamp: timestamp, YouLine: line, Found: true}, nil
			}
			if assistantPattern.MatchString(raw) {
				return CloserScan{}, nil
			}
			continue
		}
		if record.Type != "assistant" {
			continue
		}
		text := messageText(raw)
		lines := make([]string, 0, 4)
		for _, line := range strings.Split(text, "\n") {
			if strings.Contains(line, "👤 You:") {
				lines = append(lines, strings.TrimSpace(line))
			}
		}
		if len(lines) > 0 {
			timestamp := record.Timestamp
			if timestamp == "" {
				timestamp = "?"
			}
			return CloserScan{
				Timestamp: timestamp, YouLine: lines[len(lines)-1],
				Message: text, HasMessage: true, Found: true,
			}, nil
		}
	}
	return CloserScan{}, nil
}
