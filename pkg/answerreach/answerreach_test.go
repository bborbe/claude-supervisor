// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package answerreach

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	libtime "github.com/bborbe/time"
)

// These tests are the parity fixture for `scripts/answer-reach.py`, deleted
// 2026-12-13. Every value below was captured from the script's own behaviour, not
// invented: the 404/409-only rule, the exact JSON shape, the millisecond `Z`
// timestamp, and the refusal of an id that is not a bare filename.

// fixedInstant is the clock the tests pin, so `ts` is asserted byte-for-byte rather
// than matched against a format.
func fixedInstant() libtime.DateTime {
	return libtime.NewDateTime(2026, time.December, 13, 10, 0, 0, 123_000_000, time.UTC)
}

func TestRecordWrapperWritesTheScriptsExactRecord(t *testing.T) {
	for _, status := range []int{404, 409} {
		t.Run("status", func(t *testing.T) {
			dir := t.TempDir()
			t.Setenv(DirEnv, dir)

			recorded, reason := RecordWrapper(context.Background(), "sess-1", status, fixedInstant(), nil)
			if !recorded {
				t.Fatalf("status %d should record, got false: %s", status, reason)
			}

			raw, err := os.ReadFile(filepath.Join(dir, "sess-1.wrapper.json"))
			if err != nil {
				t.Fatalf("read reach: %v", err)
			}
			if raw[len(raw)-1] != '\n' {
				t.Errorf("the script wrote one newline-terminated line; got %q", raw)
			}

			var got Record
			if err := json.Unmarshal(raw, &got); err != nil {
				t.Fatalf("unmarshal reach: %v", err)
			}
			want := Record{
				SessionID: "sess-1",
				Leg:       "wrapper",
				TS:        "2026-12-13T10:00:00.123Z",
				Outcome:   "http-" + strconv.Itoa(status),
			}
			if got != want {
				t.Errorf("record = %+v, want %+v", got, want)
			}
		})
	}
}

func TestRecordWrapperWritesNothingForAStatusThatProvesNothing(t *testing.T) {
	// A denied command, a 5xx or an unreachable wrapper leaves the session with no
	// reach. Writing one would manufacture the evidence the spawn gate reads.
	for _, status := range []int{0, 200, 401, 403, 500, 502} {
		t.Run(strconv.Itoa(status), func(t *testing.T) {
			dir := t.TempDir()
			t.Setenv(DirEnv, dir)

			recorded, _ := RecordWrapper(context.Background(), "sess-2", status, fixedInstant(), nil)
			if recorded {
				t.Errorf("status %d must not record a reach", status)
			}
			entries, err := os.ReadDir(dir)
			if err != nil {
				t.Fatalf("read dir: %v", err)
			}
			if len(entries) != 0 {
				t.Errorf("status %d wrote %d file(s), want 0", status, len(entries))
			}
		})
	}
}

func TestRecordWrapperRefusesAnIdItCannotJoinIntoAPath(t *testing.T) {
	for _, sessionID := range []string{"", ".", "..", "../escape", "a/b", `a\b`, "a\nb"} {
		t.Run(sessionID, func(t *testing.T) {
			dir := t.TempDir()
			t.Setenv(DirEnv, dir)

			recorded, _ := RecordWrapper(context.Background(), sessionID, 404, fixedInstant(), nil)
			if recorded {
				t.Errorf("id %q must be refused", sessionID)
			}
			entries, err := os.ReadDir(dir)
			if err != nil {
				t.Fatalf("read dir: %v", err)
			}
			if len(entries) != 0 {
				t.Errorf("id %q wrote %d file(s), want 0", sessionID, len(entries))
			}
		})
	}
}

func TestLegsAreSeparateFiles(t *testing.T) {
	// The two legs are written by two processes; one file per session would be a
	// lost-update race in which whichever wrote second erases the other.
	dir := t.TempDir()
	t.Setenv(DirEnv, dir)
	ctx := context.Background()

	if err := RecordMCP(ctx, "sess-3", "allow", fixedInstant()); err != nil {
		t.Fatalf("record mcp: %v", err)
	}
	if recorded, reason := RecordWrapper(ctx, "sess-3", 409, fixedInstant(), nil); !recorded {
		t.Fatalf("record wrapper: %s", reason)
	}

	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("read dir: %v", err)
	}
	if len(entries) != 2 {
		t.Fatalf("got %d files, want 2 (one per leg)", len(entries))
	}
}
