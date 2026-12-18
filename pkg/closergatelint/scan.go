// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package closergatelint

import (
	"regexp"
	"strings"

	"github.com/bborbe/claude-supervisor/pkg/reapcloser"
)

// BlockedLineRE is the `🔴 BLOCKED` state-line matcher from closer-gate-lint.py.
var BlockedLineRE = regexp.MustCompile(`(?m)^[\s>*#-]*🔴\s*BLOCKED\b.*·`)

// CloserBody is everything after `👤 You: `, with entities and backticks stripped.
func CloserBody(line string) string {
	body := line
	if idx := strings.Index(line, "👤 You:"); idx >= 0 {
		body = line[idx+len("👤 You:"):]
	}
	body = strings.ReplaceAll(body, "&nbsp;", " ")
	body = strings.TrimSpace(body)
	body = strings.Trim(body, "`")
	return strings.TrimSpace(body)
}

// LastCloserScan ports closer-gate-lint's single transcript scan. It returns
// the timestamp, the last `👤 You:` line, the message text, whether a message
// exists (false for a partial-line salvage), and whether a closer was found.
func LastCloserScan(path string) (timestamp, youLine, message string, hasMessage, found bool, err error) {
	scan, err := reapcloser.Scan(path, reapcloser.ScanBytes)
	if err != nil || !scan.Found {
		return "", "", "", false, false, err
	}
	return scan.Timestamp, scan.YouLine, scan.Message, scan.HasMessage, true, nil
}
