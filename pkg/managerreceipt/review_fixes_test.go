// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package managerreceipt

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/bborbe/errors"
)

func TestConfigFromEnvEmptyWrapperBinFallsBack(t *testing.T) {
	cfg := ConfigFromEnv(func(name string) (string, bool) {
		if name == "CLAUDE_WRAPPER_BIN" {
			return "", true
		}
		return "", false
	})
	if cfg.WrapperBin == "" {
		t.Fatal("empty CLAUDE_WRAPPER_BIN must fall back to the default wrapper")
	}
	if filepath.Base(cfg.WrapperBin) != "claude-wrapper" {
		t.Fatalf("unexpected wrapper bin %q", cfg.WrapperBin)
	}
}

func TestDecodeJSONRejectsTrailingData(t *testing.T) {
	if _, err := decodeJSON(`{"a": 1} trailing`); err == nil {
		t.Fatal("expected trailing data to be rejected")
	}
	if _, err := decodeJSON("{\"a\": 1}\n"); err != nil {
		t.Fatalf("trailing whitespace must be accepted: %v", err)
	}
}

func TestPyOSErrorUnwrapsWrappedPermissionError(t *testing.T) {
	wrapped := errors.Wrapf(context.Background(),
		&os.PathError{Op: "open", Path: "/tmp/debt", Err: os.ErrPermission},
		"read debt %s", "/tmp/debt")
	got := pyOSError(wrapped, "/tmp/debt")
	want := "[Errno 13] Permission denied: '/tmp/debt'"
	if got != want {
		t.Fatalf("got %q, want %q", got, want)
	}
}

func TestRecordEpochNaiveUsesLocalTime(t *testing.T) {
	saved := time.Local
	time.Local = time.FixedZone("TST", 3600)
	defer func() { time.Local = saved }()
	got, ok := recordEpoch(map[string]any{"timestamp": "2025-10-09T01:12:00"})
	want := float64(time.Date(2025, 10, 9, 1, 12, 0, 0, time.Local).Unix())
	if !ok || got != want {
		t.Fatalf("got (%v, %v), want (%v, true)", got, ok, want)
	}
}

func TestReadDurationsSkipsNonFinite(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "s.durations"), []byte("inf 1\nnan 2\n10 5\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	r := &Runner{cfg: Config{StateDir: dir}}
	got := r.readDurations("s")
	if len(got) != 1 || got[0] != [2]int{10, 5} {
		t.Fatalf("unexpected durations %v", got)
	}
}
