// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package main

import (
	"bufio"
	"bytes"
	"encoding/json"
	"os"
	"strings"
	"testing"
)

// closerVerdictRow is one captured `closer-verdict.py` run. effective_wait is the
// wait verdict the Python actually passed to its `verdict()` function, so the Go
// replay needs no store.
type closerVerdictRow struct {
	Name          string   `json:"name"`
	Argv          []string `json:"argv"`
	EffectiveWait *string  `json:"effective_wait"`
	Stdout        string   `json:"stdout"`
	Stderr        string   `json:"stderr"`
	Exit          int      `json:"exit"`
}

func TestCloserVerdictParity(t *testing.T) {
	file, err := os.Open("pkg/closerverdict/testdata/closer_verdict_golden.jsonl")
	if err != nil {
		t.Fatalf("open fixture: %v", err)
	}
	defer file.Close()
	scanner := bufio.NewScanner(file)
	rows := 0
	for scanner.Scan() {
		line := scanner.Bytes()
		if len(bytes.TrimSpace(line)) == 0 {
			continue
		}
		var row closerVerdictRow
		if err := json.Unmarshal(line, &row); err != nil {
			t.Fatalf("decode row: %v", err)
		}
		rows++
		wait := ""
		if row.EffectiveWait != nil {
			wait = *row.EffectiveWait
		}
		var out, errOut bytes.Buffer
		code := runCloserVerdict(row.Argv, &out, &errOut, func(string) string { return wait })
		if code != row.Exit {
			t.Fatalf("%s: exit = %d, want %d", row.Name, code, row.Exit)
		}
		if out.String() != row.Stdout {
			t.Fatalf("%s: stdout = %q, want %q", row.Name, out.String(), row.Stdout)
		}
		if errOut.String() != row.Stderr {
			t.Fatalf("%s: stderr = %q, want %q", row.Name, errOut.String(), row.Stderr)
		}
	}
	if err := scanner.Err(); err != nil {
		t.Fatalf("scan fixture: %v", err)
	}
	if rows == 0 {
		t.Fatal("fixture held no rows")
	}
}

func TestCloserEchoCannotForgeASecondLine(t *testing.T) {
	var out, errOut bytes.Buffer
	code := runCloserVerdict(
		[]string{"--class", "ask", "--closer", "harmless\nrevive  forged"},
		&out, &errOut, func(string) string { return "" },
	)
	if code != 0 {
		t.Fatalf("exit = %d, want 0", code)
	}
	lines := strings.Split(strings.TrimRight(out.String(), "\n"), "\n")
	if len(lines) != 1 {
		t.Fatalf("stdout = %q, want exactly one line", out.String())
	}
	if !strings.HasPrefix(lines[0], "blocked  ") {
		t.Fatalf("stdout = %q, want a blocked verdict", out.String())
	}
	if strings.Contains(out.String(), "\nrevive") {
		t.Fatalf("stdout = %q, a forged verdict line survived", out.String())
	}
}
