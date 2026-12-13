// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

// Package answerreach records that a session's answering command reached its route.
//
// It is a LEAF package on purpose: `pkg` already imports `pkg/fleetkeeper`, which
// imports `pkg/managerliveness`, so the reach recorder cannot live in `pkg` and be
// called from `pkg/managerliveness` without an import cycle. `pkg` re-exports this
// package's API, so existing callers are unchanged.
package answerreach

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strconv"

	"github.com/bborbe/errors"
	libtime "github.com/bborbe/time"
)

// Leg names. The two legs are written by two different processes — the server and the
// manager's own answer command — so a single file per session would be a lost-update
// race in which whichever wrote second erases the other's leg.
const (
	// LegMCP is the leg the server writes on its foreign-park path.
	LegMCP = "mcp"
	// LegWrapper is the leg a manager's own answer command writes.
	LegWrapper = "wrapper"
)

// DirEnv is the override, shared verbatim with every other writer and reader
// (`server/config.mjs` `reachDir`). A reader honouring a different name than the
// writer is how a manager that reached the route reads as having reached nothing.
const DirEnv = "SUPERVISOR_ANSWER_REACH_DIR"

// AcceptedStatuses are the only HTTP statuses that mean "arrived and was refused
// there" — 409 no open question or already answered, 404 unknown session. Both land
// nothing, which is exactly what proves the route is reachable. Any other status
// writes NOTHING: a denied command, a 5xx or an unreachable wrapper leaves the
// session with no reach, and manufacturing one is the fail-open direction.
var AcceptedStatuses = []int{404, 409}

// Record is one record that a session's answering command reached its route.
type Record struct {
	SessionID string `json:"session_id"`
	Leg       string `json:"leg"`
	TS        string `json:"ts"`
	Outcome   string `json:"outcome"`
}

// TimestampFormat is the `ts` every writer emits — milliseconds, UTC, `Z` suffix,
// byte-identical to the Python `isoformat(timespec="milliseconds")` it replaces.
const TimestampFormat = "2006-01-02T15:04:05.000Z"

// Dir resolves the store: the env override, else the XDG default every other writer
// uses. `getenv` is injected so a caller's own environment seam (and a test's) is the
// one consulted — a nil reads the process environment.
func Dir(getenv func(string) string) string {
	if getenv == nil {
		getenv = os.Getenv
	}
	if dir := getenv(DirEnv); dir != "" {
		return dir
	}
	stateHome := getenv("XDG_STATE_HOME")
	if stateHome == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return ""
		}
		stateHome = filepath.Join(home, ".local", "state")
	}
	return filepath.Join(stateHome, "claude-supervisor", "answer-reach")
}

// IsBareID reports whether the id is safe to join into a path — one filename, no
// traversal. Control characters are refused as well: the id is also logged on a failed
// write, and a newline in it would let a caller forge a log line.
func IsBareID(sessionID string) bool {
	if sessionID == "" || sessionID == "." || sessionID == ".." {
		return false
	}
	for _, r := range sessionID {
		if r == '/' || r == '\\' || r == 0 || r < 0x20 || r == 0x7f {
			return false
		}
	}
	return true
}

// RecordMCP writes the server's own leg. A failure is returned for the caller to log
// and then ignore: a state-write error must never turn an answer into an error the
// manager reads as a denied permission.
func RecordMCP(
	ctx context.Context,
	sessionID string,
	outcome string,
	now libtime.DateTime,
) error {
	if sessionID == "" {
		// A call that cannot name its caller cannot be keyed, and the spawn gate
		// refuses an unnamed session anyway — fabricating a reach would manufacture
		// evidence.
		return nil
	}
	if !IsBareID(sessionID) {
		return errors.Errorf(ctx, "session id %q is not a bare filename — refusing to join it into a path", sessionID)
	}
	return write(ctx, Record{
		SessionID: sessionID,
		Leg:       LegMCP,
		TS:        now.Time().UTC().Format(TimestampFormat),
		Outcome:   outcome,
	}, nil)
}

// RecordWrapper writes the `wrapper` leg — the record a manager's own answer command
// produces when its curl reached the wrapper's answer route.
//
// Ported from `scripts/answer-reach.py` (deleted 2026-12-13). Each clause is a guard
// the script carried:
//
//   - Only AcceptedStatuses write. Every other status writes NOTHING.
//   - A non-accepted status is NOT an error. The script exited non-zero and its caller
//     ignored that, so "nothing written" must be an ordinary outcome.
//   - The id must be a bare filename, because it is joined into a path.
//
// Returns (recorded, reason); reason is text for the caller's log, never control flow.
func RecordWrapper(
	ctx context.Context,
	sessionID string,
	status int,
	now libtime.DateTime,
	getenv func(string) string,
) (bool, string) {
	if sessionID == "" {
		return false, "no session id"
	}
	if !IsBareID(sessionID) {
		return false, "session id is not a bare filename — refusing to join it into a path"
	}
	accepted := false
	for _, candidate := range AcceptedStatuses {
		if status == candidate {
			accepted = true
			break
		}
	}
	if !accepted {
		return false, "status does not mean 'arrived and was refused there' — only 404/409 do; nothing written"
	}
	err := write(ctx, Record{
		SessionID: sessionID,
		Leg:       LegWrapper,
		TS:        now.Time().UTC().Format(TimestampFormat),
		Outcome:   "http-" + strconv.Itoa(status),
	}, getenv)
	if err != nil {
		return false, "could not write the wrapper reach (" + err.Error() + ")"
	}
	return true, ""
}

func write(ctx context.Context, record Record, getenv func(string) string) error {
	dir := Dir(getenv)
	if dir == "" {
		return errors.Errorf(ctx, "cannot resolve a state directory for answer reaches")
	}
	// 0o750 / 0o600 rather than 0755 / 0644: the repo lints with gosec, and a reach
	// names a session — a directory the user alone can read is the right default.
	if err := os.MkdirAll(dir, 0o750); err != nil {
		return errors.Wrapf(ctx, err, "create reach dir %s failed", dir)
	}
	body, err := json.Marshal(record)
	if err != nil {
		return errors.Wrapf(ctx, err, "marshal reach failed")
	}
	path := filepath.Join(dir, record.SessionID+"."+record.Leg+".json")
	//nolint:gosec // G703: sessionID passed IsBareID above — no separator, no traversal, no control characters.
	if err := os.WriteFile(path, append(body, '\n'), 0o600); err != nil {
		return errors.Wrapf(ctx, err, "write reach %s failed", path)
	}
	return nil
}
