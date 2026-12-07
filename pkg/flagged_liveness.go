// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// The flagged tick's liveness classification, moved out of flagged_tick.go
// unchanged so that file stays under the 2000-line limit (same move as v0.87.3
// made for roster_mcp.go and supervisor.go).

// liveWindow is the transcript-mtime window inside which a session is live.
const liveWindow = 5 * time.Minute

// livenessVerdict is the wrapper's own liveness classification for a session.
type livenessVerdict int

const (
	livenessLive livenessVerdict = iota
	livenessAbsent
	livenessIndeterminate
)

// classifyLiveness reads the wrapper's own stores — a live child, the transcript
// mtime against liveWindow, and the ledger's ended set — so the tick no longer
// holds a row `not-absent-dead` merely because the ledger says its session ended.
func (t *FlaggedTick) classifyLiveness(
	ctx context.Context, row FlaggedRow, dead map[string]struct{}, childLive map[string]bool,
	childErr error, now time.Time,
) livenessVerdict {
	if t.Idle != nil && t.Idle.HoldsIdleChild(ctx, row) {
		return livenessLive
	}
	// The source's registry read is the next signal: LIVE is proof, UNKNOWN is an
	// unreadable store and must never be auto-opened.
	switch row.Liveness {
	case "LIVE":
		return livenessLive
	case "UNKNOWN":
		return livenessIndeterminate
	}
	if row.SessionID == "" {
		return livenessAbsent
	}
	if alive, known := childLive[row.SessionID]; known {
		if alive {
			return livenessLive
		}
		return livenessAbsent
	}
	// A failed child-store read cannot prove absence: a transient error would
	// otherwise reopen a live conversation. Same rule as the childLiveness comment.
	if childErr != nil {
		return livenessIndeterminate
	}
	mtime, err := t.transcriptMtime(row)
	if err != nil {
		return livenessIndeterminate
	}
	if !mtime.IsZero() {
		if now.Sub(mtime) < liveWindow {
			return livenessLive
		}
		return livenessAbsent
	}
	if _, ended := dead[row.SessionID]; ended {
		return livenessAbsent
	}
	// The stores are readable and the session is not among them: that is absence,
	// not an indeterminate read. Only a failed read is indeterminate.
	return livenessAbsent
}

// projectsDir is the Claude projects root the transcripts live under.
func (t *FlaggedTick) projectsDir() (string, error) {
	if t.ProjectsDir != "" {
		return t.ProjectsDir, nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, ".claude", "projects"), nil
}

// transcriptMtime is the session transcript's mtime, zero when it does not exist.
func (t *FlaggedTick) transcriptMtime(row FlaggedRow) (time.Time, error) {
	if row.Cwd == "" {
		return time.Time{}, nil
	}
	dir, err := t.projectsDir()
	if err != nil {
		return time.Time{}, err
	}
	slug := strings.NewReplacer("/", "-", ".", "-").Replace(row.Cwd)
	info, err := os.Stat(filepath.Join(dir, slug, row.SessionID+".jsonl"))
	if err != nil {
		if os.IsNotExist(err) {
			return time.Time{}, nil
		}
		return time.Time{}, err
	}
	return info.ModTime(), nil
}

// skipNotAbsent decides whether a row whose liveness is not ABSENT is skipped,
// and with which reason. It returns skip=false only when the row is provably
// gone — the ledger says its session ended AND the session store holds a child
// record whose pid is dead.
//
// A terminal ledger entry alone is NOT proof of death: a session whose turn
// closed keeps running and reads LIVE until it exits (measured 2026-11-23 —
// `done` at 19:14:19, pid alive until 20:13:30). And a missing child record
// proves nothing — a registry-only session has already been proved live by the
// registry — so only an explicit dead pid admits the row.
func skipNotAbsent(verdict livenessVerdict) (reason string, skip bool) {
	switch verdict {
	case livenessLive:
		return reasonNotAbsent, true
	case livenessIndeterminate:
		return reasonIndeterminate, true
	default:
		return "", false
	}
}
