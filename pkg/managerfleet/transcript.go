// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package managerfleet

import (
	"time"

	"github.com/bborbe/claude-supervisor/pkg/stuckidle"
)

// TranscriptAge is `session_transcript_age()`: how long since the session's
// transcript was last written, and whether one exists at all.
//
// It reads the transcript file's own MTIME, not the last line's embedded
// timestamp — so `touch` moves this reading and not that one. The two answer
// different questions on purpose, and the close path wants this one.
//
// ok=false is the Python's `float("inf")`: nothing has been written for a
// session with no transcript. That reads as STALE, which is the honest answer —
// a missing transcript is not a fresh one, and reporting it as age zero would
// make every unreadable session look alive.
//
// Resolution and mtime are stuckidle's, not a second glob here: a resumed session
// has one transcript per project directory it ran in, and the live one is the
// newest, so a caller that re-derived the path would grade the wrong file.
func TranscriptAge(now time.Time, sessionID, projectsRoot string) (time.Duration, bool) {
	path := stuckidle.ResolveTranscript(sessionID, projectsRoot)
	if path == "" {
		return 0, false
	}
	when, ok := stuckidle.TranscriptMTime(path)
	if !ok {
		return 0, false
	}
	return now.Sub(time.Unix(when, 0)), true
}
