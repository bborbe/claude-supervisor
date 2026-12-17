// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package progresswindow

import (
	"encoding/json"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"
)

// Expected values captured from CPython 3: json.dumps(s) and json.dumps(s, ensure_ascii=False).
func TestPyStringMatchesPythonJSONDumps(t *testing.T) {
	cases := []struct {
		in          string
		ensureASCII string
		raw         string
	}{
		{"\x00", `"\u0000"`, `"\u0000"`},
		{"\x07", `"\u0007"`, `"\u0007"`},
		{"\b\t\n\f\r", `"\b\t\n\f\r"`, `"\b\t\n\f\r"`},
		{"\x0b", `"\u000b"`, `"\u000b"`},
		{"\x1f", `"\u001f"`, `"\u001f"`},
		{"\x7f", `"\u007f"`, "\"\x7f\""},
		{"é", `"\u00e9"`, `"é"`},
		{"€", `"\u20ac"`, `"€"`},
		{"😀", `"\ud83d\ude00"`, `"😀"`},
		{" ", `"\u2028"`, "\"\u2028\""},
		{"/", `"/"`, `"/"`},
		{"\"", `"\""`, `"\""`},
		{"\\", `"\\"`, `"\\"`},
	}
	for _, tc := range cases {
		if got := pyString(tc.in, true); got != tc.ensureASCII {
			t.Errorf("pyString(%q, true) = %s, want %s", tc.in, got, tc.ensureASCII)
		}
		if got := pyString(tc.in, false); got != tc.raw {
			t.Errorf("pyString(%q, false) = %s, want %s", tc.in, got, tc.raw)
		}
	}
}

// Expected values captured from CPython 3: json.dumps(float).
func TestPyFloatMatchesPythonRepr(t *testing.T) {
	one, two := 0.1, 0.2
	cases := []struct {
		in   float64
		want string
	}{
		{0.0, "0.0"},
		{1.0, "1.0"},
		{-1.0, "-1.0"},
		{1.5, "1.5"},
		{100.0, "100.0"},
		{1e15, "1000000000000000.0"},
		{1e16, "1e+16"},
		{1e20, "1e+20"},
		{1e-4, "0.0001"},
		{1e-5, "1e-05"},
		{one + two, "0.30000000000000004"},
		{1.0 / 3.0, "0.3333333333333333"},
		{1234567890123456.8, "1234567890123456.8"},
		{123456789012345.0, "123456789012345.0"},
		{1.7976931348623157e308, "1.7976931348623157e+308"},
		{5e-324, "5e-324"},
		{math.Copysign(0, -1), "-0.0"},
	}
	for _, tc := range cases {
		if got := pyFloat(tc.in); got != tc.want {
			t.Errorf("pyFloat(%v) = %s, want %s", tc.in, got, tc.want)
		}
	}
}

// Expected values captured from CPython 3: json.dumps(json.loads(raw)).
func TestPyNumberNormalizesLikePython(t *testing.T) {
	cases := []struct {
		in   string
		want string
	}{
		{"1e3", "1000.0"},
		{"1.0", "1.0"},
		{"1E3", "1000.0"},
		{"1.50", "1.5"},
		{"1e-5", "1e-05"},
		{"-0", "0"},
		{"0.0", "0.0"},
		{"10000000000000000000000000000000000000000", "10000000000000000000000000000000000000000"},
	}
	for _, tc := range cases {
		if got := pyNumber(json.Number(tc.in)); got != tc.want {
			t.Errorf("pyNumber(%s) = %s, want %s", tc.in, got, tc.want)
		}
	}
}

func TestParseTSReadsJSONNumber(t *testing.T) {
	decoded, ok := DecodeJSON(`{"timestamp": 1760000000123}`)
	if !ok {
		t.Fatal("DecodeJSON failed")
	}
	record, ok := decoded.(*JSONObject)
	if !ok {
		t.Fatal("record is not an object")
	}
	stamp, err := ParseTS(record.value("timestamp"))
	if err != nil {
		t.Fatalf("ParseTS: %v", err)
	}
	if stamp == nil {
		t.Fatal("ParseTS returned nil")
	}
	if got, want := stamp.UTC().Format(time.RFC3339Nano), time.UnixMilli(1760000000123).UTC().Format(time.RFC3339Nano); got != want {
		t.Errorf("ParseTS = %s, want %s", got, want)
	}
	fractional, ok := DecodeJSON(`{"timestamp": 1760000000123.5}`)
	if !ok {
		t.Fatal("DecodeJSON fractional failed")
	}
	fractionalObject, ok := fractional.(*JSONObject)
	if !ok {
		t.Fatal("fractional record is not an object")
	}
	stamp, err = ParseTS(fractionalObject.value("timestamp"))
	if err != nil || stamp == nil {
		t.Fatalf("ParseTS fractional: %v %v", stamp, err)
	}
	if want := time.Unix(0, 1760000000123*int64(time.Millisecond)+500000).UTC(); !stamp.Equal(want) {
		t.Errorf("ParseTS fractional = %s, want %s", stamp, want)
	}
}

func TestFindSHATokensAppliesLetterAndDigitLookahead(t *testing.T) {
	tokens := findSHATokens("abc1234 deadbeef 1234567 abcdefg 0123456789abcdef0123")
	want := []string{"abc1234", "0123456789abcdef0123"}
	if len(tokens) != len(want) {
		t.Fatalf("findSHATokens = %v, want %v", tokens, want)
	}
	for i := range want {
		if tokens[i] != want[i] {
			t.Errorf("findSHATokens[%d] = %s, want %s", i, tokens[i], want[i])
		}
	}
	if isSHAToken("1234567") || !isSHAToken("abc1234") || isSHAToken("abc123") {
		t.Error("isSHAToken constraint mismatch")
	}
}

func TestExpandUserMatchesPython(t *testing.T) {
	home, err := os.UserHomeDir()
	if err != nil {
		t.Skip("no home dir")
	}
	if got := expandUser("~"); got != home {
		t.Errorf("expandUser(~) = %s, want %s", got, home)
	}
	if got := expandUser("~/x/y"); got != home+"/x/y" {
		t.Errorf("expandUser(~/x/y) = %s, want %s", got, home+"/x/y")
	}
	if got := expandUser("relative/path"); got != "relative/path" {
		t.Errorf("expandUser(relative/path) = %s", got)
	}
	if got := expandUser("~no-such-user-xyz/x"); got != "~no-such-user-xyz/x" {
		t.Errorf("expandUser(unknown user) = %s", got)
	}
}

func TestCommitsBetweenIgnoresEmptyRel(t *testing.T) {
	repo := t.TempDir()
	runGit := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-c", "user.name=t", "-c", "user.email=t@t", "-c", "commit.gpgsign=false"}, args...)...)
		cmd.Dir = repo
		cmd.Env = append(os.Environ(), "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_NOSYSTEM=1")
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	runGit("init", "-q", "-b", "master")
	if err := os.WriteFile(filepath.Join(repo, "a.txt"), []byte("one\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGit("add", "--", "a.txt")
	runGit("commit", "-q", "-m", "first")
	when := time.Now().UTC()
	empty := ""
	commits, err := CommitsBetween(repo, when.Add(-time.Hour), when.Add(time.Hour), &empty)
	if err != nil {
		t.Fatalf("CommitsBetween: %v", err)
	}
	if len(commits) != 1 {
		t.Fatalf("CommitsBetween empty rel = %d commits, want 1", len(commits))
	}
}
