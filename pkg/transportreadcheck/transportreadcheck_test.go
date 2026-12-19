// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package transportreadcheck

import (
	"bytes"
	"context"
	"os"
	"strings"
	"testing"
)

// TestCheckPassesOnThisTree is the Go replacement for
// `scripts/tests/test_transport_reads.py`: the check runs clean on this tree.
func TestCheckPassesOnThisTree(t *testing.T) {
	checked, failures := Check(context.Background())
	if len(failures) > 0 {
		for _, failure := range failures {
			t.Errorf("%s: %s", failure.Label, failure.Detail)
		}
	}
	if checked == 0 {
		t.Fatal("no checks ran")
	}
}

func TestMainPassesOnThisTree(t *testing.T) {
	var out bytes.Buffer
	code := Main(&out, []string{"/tmp/tree"})
	if code != 0 {
		t.Fatalf("Main exit %d: %s", code, out.String())
	}
	if !strings.HasPrefix(out.String(), "✅ ") || !strings.Contains(out.String(), " checks passed against /tmp/tree") {
		t.Fatalf("unexpected output %q", out.String())
	}
}

func TestMainCaptureOutputShape(t *testing.T) {
	var out bytes.Buffer
	code := Main(&out, []string{"--capture", "/tmp/tree"})
	if code != 0 {
		t.Fatalf("Main exit %d: %s", code, out.String())
	}
	want := "== three-state captures — /tmp/tree\n" +
		"  wnmsurface.WeztermPanes\n" +
		"    broken        -> None\n" +
		"    healthy-empty -> {}\n"
	if !strings.HasPrefix(out.String(), want) {
		t.Fatalf("capture output %q does not start with %q", out.String(), want)
	}
}

func TestMainHelpAndUnknownFlag(t *testing.T) {
	var out bytes.Buffer
	if code := Main(&out, []string{"--help"}); code != 0 {
		t.Fatalf("--help exit %d", code)
	}
	if !strings.Contains(out.String(), usageLine) {
		t.Fatalf("help lacks usage line: %q", out.String())
	}
	if code := Main(&out, []string{"--bogus"}); code != 2 {
		t.Fatalf("--bogus exit %d, want 2", code)
	}
}

// TestParityWithPythonCapture replays the Python check's --capture output
// (captured before the Python script was deleted) against the Go check's site
// table and three-state rendering.
func TestParityWithPythonCapture(t *testing.T) {
	captured, err := os.ReadFile("testdata/python_capture.txt")
	if err != nil {
		t.Fatalf("read python capture: %v", err)
	}
	passLine, err := os.ReadFile("testdata/python_pass.txt")
	if err != nil {
		t.Fatalf("read python pass line: %v", err)
	}
	pythonText := string(captured)
	passText := strings.TrimSpace(string(passLine))

	// The Python check's pass line shape is what the Go check reproduces.
	if !strings.HasPrefix(passText, "✅ ") || !strings.Contains(passText, " checks passed against <tree>") {
		t.Fatalf("python pass line has unexpected shape: %q", passText)
	}

	// Every Python site with a Go accessor must be covered by a Go site, and
	// the shared sites render the same three-state shape.
	coverage := map[string]string{
		"wnm.wezterm_panes": "wnmsurface.WeztermPanes",
		"ng.panes":          "notifygate.ReadPanes",
	}
	rows := map[string]CaptureRow{}
	for _, row := range Capture(context.Background()) {
		rows[row.Name] = row
	}
	for pythonName, goName := range coverage {
		if !strings.Contains(pythonText, "\n  "+pythonName+"\n") {
			t.Fatalf("python capture does not name site %q", pythonName)
		}
		row, ok := rows[goName]
		if !ok {
			t.Fatalf("Go check does not drive site %q (python %q)", goName, pythonName)
		}
		if row.Broken != "None" {
			t.Errorf("%s broken renders %q, want None", goName, row.Broken)
		}
		if row.Empty != "{}" && row.Empty != "[]" {
			t.Errorf("%s healthy-empty renders %q, want {} or []", goName, row.Empty)
		}
	}

	// Every Go site must render broken as None and healthy-empty as an empty
	// container — the same three-state shape the Python capture shows.
	for _, row := range rows {
		if row.Broken != "None" {
			t.Errorf("%s broken renders %q, want None", row.Name, row.Broken)
		}
		if row.Empty != "{}" && row.Empty != "[]" {
			t.Errorf("%s healthy-empty renders %q, want {} or []", row.Name, row.Empty)
		}
	}
}

func TestFormatAndIsEmpty(t *testing.T) {
	if got := format(nil); got != "None" {
		t.Errorf("format(nil) = %q", got)
	}
	if got := format(map[string]string{}); got != "{}" {
		t.Errorf("format(empty map) = %q", got)
	}
	if got := format([]string{}); got != "[]" {
		t.Errorf("format(empty slice) = %q", got)
	}
	if !isEmpty(nil) || !isEmpty(map[string]string{}) || !isEmpty([]string{}) {
		t.Error("isEmpty must treat nil and empty containers as empty")
	}
	if isEmpty(map[string]string{"a": "b"}) || isEmpty([]string{"a"}) {
		t.Error("isEmpty must treat non-empty containers as content")
	}
}
