// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package answerpath

import (
	"bufio"
	"encoding/json"
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

type goldenRow struct {
	Case           string            `json:"case"`
	Fn             string            `json:"fn"`
	SessionID      string            `json:"session_id"`
	WantReason     *string           `json:"want_reason"`
	WantSubject    *string           `json:"want_subject"`
	WantBranch     *string           `json:"want_branch"`
	Line           string            `json:"line"`
	WantPeriod     *int              `json:"want_period"`
	Ts             string            `json:"ts"`
	NowISO         string            `json:"now_iso"`
	WantAge        *float64          `json:"want_age"`
	Period         *int              `json:"period"`
	WantAllowed    *int              `json:"want_allowed"`
	Subject        string            `json:"subject"`
	Branch         string            `json:"branch"`
	FakeRC         int               `json:"fake_rc"`
	FakeStdout     string            `json:"fake_stdout"`
	FakeStderr     string            `json:"fake_stderr"`
	WantState      *string           `json:"want_state"`
	Files          map[string]string `json:"files"`
	Want           string            `json:"want"`
	Allowed        int               `json:"allowed"`
	WantOK         *bool             `json:"want_ok"`
	LivenessState  *string           `json:"liveness_state"`
	LivenessReason *string           `json:"liveness_reason"`
	LivenessPeriod *int              `json:"liveness_period"`
	ReachFiles     map[string]string `json:"reach_files"`
	WantDetail     *string           `json:"want_detail"`
	Args           []string          `json:"args"`
	EnvSession     string            `json:"env_session"`
	WantStdout     string            `json:"want_stdout"`
	WantRC         int               `json:"want_rc"`
	CheckOK        *bool             `json:"check_ok"`
	CheckSubject   *string           `json:"check_subject"`
	CheckBranch    *string           `json:"check_branch"`
	CheckDetail    *string           `json:"check_detail"`
}

func readGolden(t *testing.T) []goldenRow {
	t.Helper()
	f, err := os.Open("testdata/answer_path_golden.jsonl")
	if err != nil {
		t.Fatalf("open fixture: %v", err)
	}
	defer f.Close()
	var rows []goldenRow
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 0, 64*1024), 1024*1024)
	for sc.Scan() {
		if len(sc.Bytes()) == 0 {
			continue
		}
		var r goldenRow
		if err := json.Unmarshal(sc.Bytes(), &r); err != nil {
			t.Fatalf("decode row: %v", err)
		}
		rows = append(rows, r)
	}
	if err := sc.Err(); err != nil {
		t.Fatalf("scan: %v", err)
	}
	return rows
}

func seedManagerDir(t *testing.T, dir string) {
	t.Helper()
	files := map[string]string{
		"bad.json":      "{not json",
		"null.json":     "null",
		"list.json":     "[]",
		"str.json":      `"x"`,
		"nosub.json":    `{"branch":"b"}`,
		"subint.json":   `{"subject":123,"branch":"b"}`,
		"emptysub.json": `{"subject":"","branch":"b"}`,
		"ok.json":       `{"subject":"fleet--fleet-manager","branch":"fleet"}`,
	}
	for name, text := range files {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(text), 0o600); err != nil {
			t.Fatalf("seed %s: %v", name, err)
		}
	}
}

func resetDir(t *testing.T, dir string) {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("read dir: %v", err)
	}
	for _, e := range entries {
		if err := os.Remove(filepath.Join(dir, e.Name())); err != nil {
			t.Fatalf("remove %s: %v", e.Name(), err)
		}
	}
}

func writeFiles(t *testing.T, dir string, files map[string]string) {
	t.Helper()
	for name, text := range files {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(text), 0o600); err != nil {
			t.Fatalf("write %s: %v", name, err)
		}
	}
}

func normPath(s, mgr, rch string) string {
	s = strings.ReplaceAll(s, mgr, "<DIR>")
	return strings.ReplaceAll(s, rch, "<RDIR>")
}

// TestAnswerPathParity replays every captured row. Each row was produced by the
// Python before this port, so a mismatch is a real divergence.
func TestAnswerPathParity(t *testing.T) {
	rows := readGolden(t)
	if len(rows) == 0 {
		t.Fatal("fixture is empty")
	}
	mgr := t.TempDir()
	rch := t.TempDir()
	t.Setenv("WORKER_MANAGER_STATE_DIR", mgr)
	t.Setenv("SUPERVISOR_ANSWER_REACH_DIR", rch)
	seedManagerDir(t, mgr)

	seen := map[string]bool{}
	for _, r := range rows {
		r := r
		t.Run(r.Case, func(t *testing.T) {
			seen[r.Fn] = true
			resetDir(t, rch)
			now, err := time.Parse(time.RFC3339, r.NowISO)
			if r.NowISO != "" && err != nil {
				t.Fatalf("parse now: %v", err)
			}
			switch r.Fn {
			case "registration":
				subject, branch, reason := Registration(r.SessionID)
				if r.WantReason != nil {
					got := normPath(reason, mgr, rch)
					if got != *r.WantReason {
						t.Fatalf("reason = %q, want %q", got, *r.WantReason)
					}
					return
				}
				if reason != "" {
					t.Fatalf("unexpected refusal: %q", reason)
				}
				if subject != *r.WantSubject || branch != *r.WantBranch {
					t.Fatalf("got (%q,%q), want (%q,%q)", subject, branch, *r.WantSubject, *r.WantBranch)
				}
			case "liveness_period":
				period, ok := LivenessPeriod(r.Line)
				if r.WantPeriod == nil {
					if ok {
						t.Fatalf("LivenessPeriod(%q) = %d, want none", r.Line, period)
					}
					return
				}
				if !ok || period != *r.WantPeriod {
					t.Fatalf("LivenessPeriod(%q) = (%d,%v), want %d", r.Line, period, ok, *r.WantPeriod)
				}
			case "reach_age_seconds":
				age, ok := ReachAgeSecondsAt(r.Ts, now)
				if r.WantAge == nil {
					if ok {
						t.Fatalf("ReachAgeSecondsAt(%q) = %v, want none", r.Ts, age)
					}
					return
				}
				if !ok || math.Abs(age-*r.WantAge) > 1e-6 {
					t.Fatalf("ReachAgeSecondsAt(%q) = (%v,%v), want %v", r.Ts, age, ok, *r.WantAge)
				}
			case "reach_allowed_age":
				p := 0
				if r.Period != nil {
					p = *r.Period
				}
				if got := ReachAllowedAge(p); got != *r.WantAllowed {
					t.Fatalf("ReachAllowedAge(%d) = %d, want %d", p, got, *r.WantAllowed)
				}
			case "liveness_state":
				orig := execLiveness
				execLiveness = func(subject, branch string) (string, string, int, error) {
					return r.FakeStdout, r.FakeStderr, r.FakeRC, nil
				}
				defer func() { execLiveness = orig }()
				state, reason, period, hasPeriod := LivenessState(r.Subject, r.Branch)
				wantState := ""
				if r.WantState != nil {
					wantState = *r.WantState
				}
				if state != wantState {
					t.Fatalf("state = %q, want %q", state, wantState)
				}
				wantReason := ""
				if r.WantReason != nil {
					wantReason = *r.WantReason
				}
				if reason != wantReason {
					t.Fatalf("reason = %q, want %q", reason, wantReason)
				}
				if r.WantPeriod == nil {
					if hasPeriod {
						t.Fatalf("hasPeriod true, want false")
					}
				} else if !hasPeriod || period != *r.WantPeriod {
					t.Fatalf("period = (%d,%v), want %d", period, hasPeriod, *r.WantPeriod)
				}
			case "reach_report":
				writeFiles(t, rch, r.Files)
				if got := ReachReportAt(r.SessionID, now); got != r.Want {
					t.Fatalf("ReachReportAt = %q, want %q", got, r.Want)
				}
			case "reach_verdict":
				writeFiles(t, rch, r.Files)
				ok, reason := ReachVerdictAt(r.SessionID, r.Allowed, now)
				if ok != *r.WantOK || reason != *r.WantReason {
					t.Fatalf("ReachVerdictAt = (%v,%q), want (%v,%q)", ok, reason, *r.WantOK, *r.WantReason)
				}
			case "check":
				writeFiles(t, rch, r.ReachFiles)
				orig := livenessStateFn
				livenessStateFn = func(subject, branch string) (string, string, int, bool) {
					st := ""
					if r.LivenessState != nil {
						st = *r.LivenessState
					}
					rs := ""
					if r.LivenessReason != nil {
						rs = *r.LivenessReason
					}
					p := 0
					hp := false
					if r.LivenessPeriod != nil {
						p = *r.LivenessPeriod
						hp = true
					}
					return st, rs, p, hp
				}
				defer func() { livenessStateFn = orig }()
				ok, subject, branch, detail := CheckAt(r.SessionID, now)
				if ok != *r.WantOK {
					t.Fatalf("ok = %v, want %v (detail %q)", ok, *r.WantOK, detail)
				}
				wantSubject, wantBranch := "", ""
				if r.WantSubject != nil {
					wantSubject = *r.WantSubject
				}
				if r.WantBranch != nil {
					wantBranch = *r.WantBranch
				}
				if subject != wantSubject || branch != wantBranch {
					t.Fatalf("subject/branch = (%q,%q), want (%q,%q)", subject, branch, wantSubject, wantBranch)
				}
				got := normPath(detail, mgr, rch)
				if got != *r.WantDetail {
					t.Fatalf("detail = %q, want %q", got, *r.WantDetail)
				}
			case "main":
				t.Setenv("CLAUDE_CODE_SESSION_ID", r.EnvSession)
				orig := checkFn
				if r.CheckOK != nil {
					checkFn = func(sid string) (bool, string, string, string) {
						subj, br, det := "", "", ""
						if r.CheckSubject != nil {
							subj = *r.CheckSubject
						}
						if r.CheckBranch != nil {
							br = *r.CheckBranch
						}
						if r.CheckDetail != nil {
							det = *r.CheckDetail
						}
						return *r.CheckOK, subj, br, det
					}
				} else {
					checkFn = func(sid string) (bool, string, string, string) {
						t.Fatalf("check called for a row that must refuse before it")
						return false, "", "", ""
					}
				}
				defer func() { checkFn = orig }()
				var buf strings.Builder
				rc := Main(&buf, r.Args)
				if rc != r.WantRC {
					t.Fatalf("rc = %d, want %d (stdout %q)", rc, r.WantRC, buf.String())
				}
				if buf.String() != r.WantStdout {
					t.Fatalf("stdout = %q, want %q", buf.String(), r.WantStdout)
				}
			default:
				t.Fatalf("unknown fn %q", r.Fn)
			}
		})
	}
	for _, fn := range []string{"registration", "liveness_period", "reach_age_seconds",
		"reach_allowed_age", "liveness_state", "reach_report", "reach_verdict", "check", "main"} {
		if !seen[fn] {
			t.Fatalf("no fixture row exercises %q", fn)
		}
	}
}
