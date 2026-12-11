// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

// Package fleetsnapshot stamps a fleet round's `.digest` marker from the round's
// roster payload.
//
// ⚠️ **The SNAPSHOT itself is not written here.** `bborbe/claude-wrapper`'s
// `pkg/sweepgate` persists `~/.claude/state/fleet-snapshot.json` on every tick, over
// the whole registry roster. Two writers to a diff baseline is a race: whichever ran
// last decided what the next round diffed against. What survives on this side is the
// DIGEST MARKER, which the wrapper does not write.
//
// ⚠️ **An empty session list is REFUSED, and so is a malformed one.** Writing either
// would replace a real baseline with an empty one and still exit 0, so the next round
// diffs against nothing: every session reads first-seen, `stall_count` resets, and the
// loss is attributed to the fleet rather than to the read that failed. A failed read and
// a genuinely empty fleet must not produce the same file — the sweep can recover from a
// refused write, never from a clobbered snapshot.
package fleetsnapshot

import (
	"context"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/bborbe/errors"
)

// Label is the round's digest label. The three ASCII markers `DIGEST `, `sessions` and
// `snapshot written:` are the shape `manager-receipt.py` reads a digest by, so none is
// optional.
const Label = "snapshot written:"

// StampFormat is the `swept_at` shape the round's readers parse.
const StampFormat = "2006-01-02T15:04:05Z"

// ExtractSessions returns the sessions from either `{"sessions": {...}}` or the bare
// value.
func ExtractSessions(payload interface{}) interface{} {
	if object, ok := payload.(map[string]interface{}); ok {
		if sessions, present := object["sessions"]; present {
			return sessions
		}
	}
	return payload
}

// EntriesAreObjects reports whether every entry is an object, per the documented schema
// `{"<id>": {...}}`.
//
// ⚠️ An empty guard alone is not enough: a failed read that returns an error envelope
// rather than nothing — `{"error": "roster read failed"}` — is non-empty, so it would
// pass the guard, be written as a one-session snapshot, and exit 0. The VALUE shape is
// the discriminator, not the key shape: real keys are UUIDs but live snapshots also
// carry a `…dup` suffix, so key-format validation would reject production data.
func EntriesAreObjects(sessions interface{}) bool {
	switch typed := sessions.(type) {
	case map[string]interface{}:
		for _, value := range typed {
			if _, ok := value.(map[string]interface{}); !ok {
				return false
			}
		}
		return true
	case []interface{}:
		for _, value := range typed {
			if _, ok := value.(map[string]interface{}); !ok {
				return false
			}
		}
		return true
	}
	return false
}

// Count returns how many sessions the payload carries.
func Count(sessions interface{}) int {
	switch typed := sessions.(type) {
	case map[string]interface{}:
		return len(typed)
	case []interface{}:
		return len(typed)
	}
	return 0
}

// ComposeHeader composes a round's `.digest` first line — the one place the label is
// written.
//
// ⚠️ `sweptAt` is unwrapped before it is used. A caller that hands back a whole labelled
// line must still yield one label: a round's first line once read
// `snapshot written: snapshot written: … - 43 sessions`, because a prompt pasted this
// script's already-labelled stdout into a template slot that carried the label itself.
func ComposeHeader(sessionCount int, sweptAt string) string {
	value := strings.TrimSpace(sweptAt)
	for strings.HasPrefix(strings.ToLower(value), strings.ToLower(Label)) {
		value = strings.TrimSpace(value[len(Label):])
	}
	return "DIGEST " + value + " · " + strconv.Itoa(sessionCount) + " sessions · " + Label + " " + value
}

// WriteDigestMarker writes the round's `.digest` first line at the instant the snapshot
// was taken, atomically.
//
// The watcher judges freshness from the newest `.digest` on disk, so a round whose file
// lands after its own `snapshot written:` line reads as a lapse even when the round ran
// on time. Writing the marker inside the same call that stamps the snapshot makes the
// file's arrival and the baseline it carries the same instant.
func WriteDigestMarker(sweptAt, digestPath string, sessionCount int) (string, error) {
	if digestPath == "" {
		return "", nil
	}
	if parent := filepath.Dir(digestPath); parent != "" && parent != "." {
		if err := os.MkdirAll(parent, 0o755); err != nil {
			return "", errors.Wrapf(context.Background(), err, "create %s", parent)
		}
	}
	temp := digestPath + ".tmp"
	if err := os.WriteFile(temp, []byte(ComposeHeader(sessionCount, sweptAt)+"\n"), 0o644); err != nil {
		return "", errors.Wrapf(context.Background(), err, "write %s", temp)
	}
	if err := os.Rename(temp, digestPath); err != nil {
		_ = os.Remove(temp)
		return "", errors.Wrapf(context.Background(), err, "rename %s", digestPath)
	}
	return digestPath, nil
}

// Run reads one round's payload and stamps its digest marker.
//
// The returned code is the process exit: 0 on success, 1 for each refusal. The refusal
// text goes to stderr, exactly as the Python's did, because a caller reads the exit code
// and the round's own report carries the reason.
func Run(stdin io.Reader, digestPath string, now time.Time) (int, int, string, string, error) {
	body, err := io.ReadAll(stdin)
	if err != nil {
		return 1, 0, "", "", errors.Wrapf(context.Background(), err, "read stdin")
	}
	var payload interface{}
	if err := json.Unmarshal(body, &payload); err != nil {
		return 1, 0, "", "", errors.Wrapf(context.Background(), err, "parse stdin")
	}
	sessions := ExtractSessions(payload)
	if Count(sessions) == 0 {
		return 1, 0, "", "refusing to write an empty snapshot: the payload carries no sessions. " +
			"A failed read and an empty fleet must not look alike; the existing " +
			"snapshot is left unchanged.", nil
	}
	if !EntriesAreObjects(sessions) {
		return 1, 0, "", "refusing to write a malformed snapshot: an entry is not an object, so " +
			`this payload did not come from a roster read (schema: {"<session id>": ` +
			`{"...": ...}}). The existing snapshot is left unchanged.`, nil
	}
	// ⚠️ With no `--digest-path` this command has NOTHING to write: the snapshot is the
	// wrapper's and the marker is the only thing left. Printing `snapshot written:` and
	// exiting 0 in that state would be a recovery path that reports success while doing
	// nothing.
	if digestPath == "" {
		return 1, 0, "", "refusing to run without --digest-path: the snapshot is written by the " +
			"wrapper's sweep tick, so the only thing left to do here is stamp this " +
			"round's .digest marker. Pass --digest-path <this round's payload path>.", nil
	}
	sweptAt := now.UTC().Format(StampFormat)
	if _, err := WriteDigestMarker(sweptAt, digestPath, Count(sessions)); err != nil {
		return 1, 0, "", "", err
	}
	return 0, Count(sessions), sweptAt, "", nil
}
