// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package managerreceipt

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/bborbe/errors"
)

const fixtureNow = 1760000000.0

var baseEnv = map[string]string{
	"TZ":                            "UTC",
	"PATH":                          "/usr/bin:/bin:/usr/sbin:/sbin",
	"HOME":                          "<ROOT>/home",
	"MANAGER_RECEIPT_STATE_DIR":     "<ROOT>/state",
	"MANAGER_LIVENESS_STATE_DIR":    "<ROOT>/liveness",
	"MANAGER_HANDBACK_STATE_DIR":    "<ROOT>/handback",
	"MANAGER_PREDISPATCH_STATE_DIR": "<ROOT>/predispatch",
	"MANAGER_RECEIPT_PROJECTS_ROOT": "<ROOT>/projects",
	"SUPERVISOR_SESSIONS_DIR":       "<ROOT>/sessions",
	"CLAUDE_WRAPPER_BIN":            "<ROOT>/claude-wrapper",
	"CLAUDE_CODE_SESSION_ID":        "",
}

type fixtureFile struct {
	Content string   `json:"content"`
	MTime   *float64 `json:"mtime"`
	Mode    string   `json:"mode"`
}

type fixtureCase struct {
	Name       string                 `json:"name"`
	Argv       []string               `json:"argv"`
	Env        map[string]string      `json:"env"`
	Before     map[string]fixtureFile `json:"before"`
	BeforeDirs []string               `json:"before_dirs"`
	Stdout     string                 `json:"stdout"`
	Stderr     string                 `json:"stderr"`
	Exit       int                    `json:"exit"`
	After      map[string]string      `json:"after"`
}

type fixtureDoc struct {
	Cases []fixtureCase `json:"cases"`
}

func loadFixture(t *testing.T) fixtureDoc {
	t.Helper()
	body, err := os.ReadFile(filepath.Join("..", "..", "testdata", "managerreceipt", "cases.json"))
	if err != nil {
		t.Fatalf("read fixture: %v", err)
	}
	var doc fixtureDoc
	if err := json.Unmarshal(body, &doc); err != nil {
		t.Fatalf("decode fixture: %v", err)
	}
	if len(doc.Cases) == 0 {
		t.Fatal("fixture has no cases")
	}
	return doc
}

func materialize(t *testing.T, root string, test fixtureCase) {
	t.Helper()
	for _, dir := range test.BeforeDirs {
		if err := os.MkdirAll(filepath.Join(root, dir), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	for rel, spec := range test.Before {
		target := filepath.Join(root, rel)
		if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
			t.Fatal(err)
		}
		content := strings.ReplaceAll(spec.Content, "<ROOT>", root)
		mode := os.FileMode(0o600)
		if parsed, err := strconv.ParseUint(spec.Mode, 8, 32); err == nil {
			mode = os.FileMode(parsed)
		}
		if err := os.WriteFile(target, []byte(content), mode); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(target, mode); err != nil {
			t.Fatal(err)
		}
		mtimeValue := fixtureNow
		if spec.MTime != nil {
			mtimeValue = *spec.MTime
		}
		stamp := time.Unix(0, int64(mtimeValue*1e9))
		if err := os.Chtimes(target, stamp, stamp); err != nil {
			t.Fatal(err)
		}
	}
}

func applyEnv(test fixtureCase, root string) func() {
	combined := map[string]string{}
	for key, value := range baseEnv {
		combined[key] = value
	}
	for key, value := range test.Env {
		combined[key] = value
	}
	saved := map[string]*string{}
	for key := range combined {
		if value, ok := os.LookupEnv(key); ok {
			copied := value
			saved[key] = &copied
		} else {
			saved[key] = nil
		}
	}
	for key, value := range combined {
		_ = os.Setenv(key, strings.ReplaceAll(value, "<ROOT>", root))
	}
	return func() {
		for key, value := range saved {
			if value == nil {
				_ = os.Unsetenv(key)
			} else {
				_ = os.Setenv(key, *value)
			}
		}
	}
}

func readTree(t *testing.T, root string) map[string]string {
	t.Helper()
	files := map[string]string{}
	err := filepath.Walk(root, func(path string, info os.FileInfo, walkErr error) error {
		if walkErr != nil || info.IsDir() {
			return walkErr
		}
		body, readErr := os.ReadFile(path)
		if readErr != nil {
			return readErr
		}
		rel, relErr := filepath.Rel(root, path)
		if relErr != nil {
			return relErr
		}
		files[rel] = strings.ReplaceAll(string(body), root, "<ROOT>")
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return files
}

func jsonEqual(expected, actual string) bool {
	var left, right any
	if err := json.Unmarshal([]byte(expected), &left); err != nil {
		return false
	}
	if err := json.Unmarshal([]byte(actual), &right); err != nil {
		return false
	}
	return reflect.DeepEqual(left, right)
}

func TestManagerReceiptParity(t *testing.T) {
	originalLocal := time.Local
	time.Local = time.UTC
	defer func() { time.Local = originalLocal }()

	doc := loadFixture(t)
	for _, test := range doc.Cases {
		test := test
		t.Run(test.Name, func(t *testing.T) {
			root, err := os.MkdirTemp("", "mreceipt-")
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = os.RemoveAll(root) }()
			resolved, err := filepath.EvalSymlinks(root)
			if err != nil {
				t.Fatal(err)
			}
			root = resolved
			materialize(t, root, test)
			restore := applyEnv(test, root)
			defer restore()

			var stdout, stderr bytes.Buffer
			exit := Run(
				context.Background(),
				test.Argv,
				&stdout,
				&stderr,
				WithClock(func() time.Time {
					return time.Unix(0, int64(fixtureNow*1e9))
				}),
			)

			actualOut := strings.ReplaceAll(stdout.String(), root, "<ROOT>")
			actualErr := strings.ReplaceAll(stderr.String(), root, "<ROOT>")
			if exit != test.Exit {
				t.Fatalf("exit: got %d want %d\nstdout: %s\nstderr: %s",
					exit, test.Exit, actualOut, actualErr)
			}
			if actualOut != test.Stdout {
				t.Fatalf("stdout mismatch\n got: %q\nwant: %q", actualOut, test.Stdout)
			}
			if actualErr != test.Stderr {
				t.Fatalf("stderr mismatch\n got: %q\nwant: %q", actualErr, test.Stderr)
			}

			actualTree := readTree(t, root)
			actualKeys := make([]string, 0, len(actualTree))
			for rel := range actualTree {
				actualKeys = append(actualKeys, rel)
			}
			expectedKeys := make([]string, 0, len(test.After))
			for rel := range test.After {
				expectedKeys = append(expectedKeys, rel)
			}
			sort.Strings(actualKeys)
			sort.Strings(expectedKeys)
			if !reflect.DeepEqual(actualKeys, expectedKeys) {
				t.Fatalf("file set mismatch\n got: %v\nwant: %v", actualKeys, expectedKeys)
			}
			for _, rel := range expectedKeys {
				expected := test.After[rel]
				actual := actualTree[rel]
				if strings.HasSuffix(rel, ".json") {
					if !jsonEqual(expected, actual) {
						t.Fatalf("json file %s mismatch\n got: %s\nwant: %s", rel, actual, expected)
					}
					continue
				}
				if actual != expected {
					t.Fatalf("file %s mismatch\n got: %q\nwant: %q", rel, actual, expected)
				}
			}
		})
	}
}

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
