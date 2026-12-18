// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package stuckheal

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

const (
	testSID  = "64a0e8f1-eb96-45be-97fb-3359c65f4624"
	testSID8 = "64a0e8f1"
	testTask = "my task"
)

func TestDecide(t *testing.T) {
	cases := []struct {
		kind   Kind
		deaths int
		want   Action
	}{
		{KindStreamClosed, 0, ActionResumeHeadless},
		{KindStreamClosed, 1, ActionReopenInteractive},
		{KindStreamClosed, 2, ActionReopenInteractive},
		{KindPermissionChannel, 0, ActionResumeHeadless},
		{KindIdleNoWait, 0, ActionResumeHeadless},
		{KindPermissionChannel, 1, ActionReopenInteractive},
		{KindIdleNoWait, 1, ActionReopenInteractive},
		{KindBlockedCloser, 0, ActionReportOnly},
		{KindPermissionFailures, 0, ActionReportOnly},
		{"bogus", 0, ActionReportOnly},
	}
	for _, c := range cases {
		if got := Decide(string(c.kind), c.deaths); got != string(c.want) {
			t.Fatalf("Decide(%q, %d) = %q, want %q", c.kind, c.deaths, got, c.want)
		}
	}
}

type healRecorder struct {
	resumed     []string
	modes       []string
	cards       []string
	jumps       []string
	spawnedTask string
	spawnPane   string
	spawnErr    error
	panicOnCard bool
}

func (r *healRecorder) effects() Effects {
	return Effects{
		SpawnHeadless: func(sid string) { r.resumed = append(r.resumed, sid) },
		SpawnInteractive: func(task string) (string, error) {
			r.spawnedTask = task
			return r.spawnPane, r.spawnErr
		},
		SetTaskMode: func(task, mode string) { r.modes = append(r.modes, task+":"+mode) },
		PostCard: func(text, jump string) {
			if r.panicOnCard {
				panic("card failed")
			}
			r.cards = append(r.cards, text)
			r.jumps = append(r.jumps, jump)
		},
		JumpLink: func(pane string) string { return "jump:" + pane },
	}
}

func TestHeal(t *testing.T) {
	// First death resumes exactly once, same session id.
	r := &healRecorder{}
	action, err := Heal(testSID, testTask, KindStreamClosed, 0, r.effects())
	if err != nil || action != ActionResumeHeadless {
		t.Fatalf("first death: action=%q err=%v", action, err)
	}
	if len(r.resumed) != 1 || r.resumed[0] != testSID {
		t.Fatalf("resumed = %v, want [%s]", r.resumed, testSID)
	}

	// Second death goes interactive and never resumes again.
	r = &healRecorder{spawnPane: "42"}
	action, err = Heal(testSID, testTask, KindStreamClosed, 1, r.effects())
	if err != nil || action != ActionReopenInteractive {
		t.Fatalf("second death: action=%q err=%v", action, err)
	}
	if len(r.resumed) != 0 {
		t.Fatalf("second death resumed headless: %v", r.resumed)
	}
	if len(r.modes) != 1 || r.modes[0] != testTask+":interactive" {
		t.Fatalf("modes = %v, want [%s:interactive]", r.modes, testTask)
	}
	if r.spawnedTask != testTask {
		t.Fatalf("SpawnInteractive task = %q, want %q", r.spawnedTask, testTask)
	}
	if len(r.cards) != 1 || !strings.Contains(r.cards[0], "reopened as an interactive tab") {
		t.Fatalf("cards = %v", r.cards)
	}
	if len(r.jumps) != 1 || r.jumps[0] != "jump:42" {
		t.Fatalf("jump links = %v, want [jump:42]", r.jumps)
	}

	// A parked judgement gate is reported and never answered.
	r = &healRecorder{}
	action, _ = Heal(testSID, testTask, KindBlockedCloser, 0, r.effects())
	if action != ActionReportOnly || len(r.resumed) != 0 || len(r.modes) != 0 {
		t.Fatalf("parked gate: action=%q resumed=%v modes=%v", action, r.resumed, r.modes)
	}
	if len(r.cards) != 1 || !strings.Contains(r.cards[0], "past the heal ladder") {
		t.Fatalf("parked gate cards = %v", r.cards)
	}

	// A failed interactive reopen restores the mode and surfaces the error.
	r = &healRecorder{spawnErr: context.DeadlineExceeded}
	_, err = Heal(testSID, testTask, KindStreamClosed, 1, r.effects())
	if err == nil {
		t.Fatal("failed spawn: want an error")
	}
	if len(r.modes) != 2 || r.modes[1] != testTask+":headless" {
		t.Fatalf("modes = %v, want mode restored to headless", r.modes)
	}

	// A failing card does not mask the spawn failure.
	r = &healRecorder{spawnErr: context.DeadlineExceeded, panicOnCard: true}
	if _, err := Heal(testSID, testTask, KindStreamClosed, 1, r.effects()); err == nil {
		t.Fatal("failing card masked the spawn failure")
	}
}

// fixtureServer serves an empty attention store and a session ledger.
type fixtureServer struct {
	items     []map[string]any
	ledger    []map[string]any
	ledgerRaw string
}

func (f *fixtureServer) start(t *testing.T) *httptest.Server {
	t.Helper()
	mux := http.NewServeMux()
	mux.HandleFunc("/api/1.0/attention", func(w http.ResponseWriter, r *http.Request) {
		items := f.items
		if items == nil {
			items = []map[string]any{}
		}
		_ = json.NewEncoder(w).Encode(items)
	})
	mux.HandleFunc("/api/1.0/session-ledger", func(w http.ResponseWriter, r *http.Request) {
		if f.ledgerRaw != "" {
			_, _ = w.Write([]byte(f.ledgerRaw))
			return
		}
		ledger := f.ledger
		if ledger == nil {
			ledger = []map[string]any{}
		}
		_ = json.NewEncoder(w).Encode(ledger)
	})
	server := httptest.NewServer(mux)
	t.Cleanup(server.Close)
	return server
}

func TestDeathsFromLedger(t *testing.T) {
	f := &fixtureServer{}
	server := f.start(t)

	if got := DeathsFromLedger(testSID8, server.URL); got != 0 {
		t.Fatalf("empty ledger: deaths = %d, want 0", got)
	}
	f.ledger = []map[string]any{
		{"session_id": testSID, "resumed_from": testSID},
		{"session_id": "other", "resumed_from": "other-session"},
		{"session_id": "fresh"},
	}
	if got := DeathsFromLedger(testSID8, server.URL); got != 1 {
		t.Fatalf("one resume by prefix: deaths = %d, want 1", got)
	}
	if got := DeathsFromLedger(testSID, server.URL); got != 1 {
		t.Fatalf("one resume by full id: deaths = %d, want 1", got)
	}
	if got := DeathsFromLedger("deadbeef", server.URL); got != 0 {
		t.Fatalf("unrelated session: deaths = %d, want 0", got)
	}
}

func TestDeathsFromLedgerSkipsNonObjectRows(t *testing.T) {
	f := &fixtureServer{ledgerRaw: `["not-an-object", {"session_id": "x", "resumed_from": "` + testSID + `"}]`}
	server := f.start(t)
	if got := DeathsFromLedger(testSID8, server.URL); got != 1 {
		t.Fatalf("non-object row hid the valid one: deaths = %d, want 1", got)
	}
}

func TestOpenCardFallbacks(t *testing.T) {
	f := &fixtureServer{}
	server := f.start(t)

	// producer_id is the wire field; session_id is the normalised fallback.
	f.items = []map[string]any{{"session_id": testSID, "item_id": "item-1"}}
	if card, err := OpenCard(context.Background(), testSID8, server.URL); err != nil || card != "item-1" {
		t.Fatalf("session_id fallback: card=%q err=%v", card, err)
	}
	// item_id preferred; id is the fallback.
	f.items = []map[string]any{{"producer_id": testSID, "id": "item-2"}}
	if card, err := OpenCard(context.Background(), testSID8, server.URL); err != nil || card != "item-2" {
		t.Fatalf("id fallback: card=%q err=%v", card, err)
	}
}

func TestStoreURLAndTimeout(t *testing.T) {
	t.Setenv("ATTENTION_STORE_URL", "http://env-store:1234/")
	if got := StoreURL(""); got != "http://env-store:1234" {
		t.Fatalf("StoreURL env = %q", got)
	}
	if got := StoreURL("http://override:9/"); got != "http://override:9" {
		t.Fatalf("StoreURL override = %q", got)
	}
	t.Setenv("ATTENTION_STORE_TIMEOUT", "7.5")
	if got := StoreTimeout(); got != 7500*time.Millisecond {
		t.Fatalf("StoreTimeout env = %v", got)
	}
	t.Setenv("ATTENTION_STORE_TIMEOUT", "")
	if got := StoreTimeout(); got != 3*time.Second {
		t.Fatalf("StoreTimeout default = %v", got)
	}
}

func TestRun(t *testing.T) {
	f := &fixtureServer{}
	server := f.start(t)

	run := func(argv ...string) (int, string, string) {
		var out, errOut bytes.Buffer
		code := Run(append(argv, "--endpoint", server.URL), &out, &errOut, Deps{})
		return code, out.String(), errOut.String()
	}

	// Line shape for a first stream-closed death.
	code, out, _ := run("--session", testSID8, "--task", testTask, "--kind", "stream-closed")
	want := "HEAL " + testSID8 + " [stream-closed] task='my task' resumes=0 -> resume-headless\n"
	if code != 0 || out != want {
		t.Fatalf("first death: code=%d out=%q want %q", code, out, want)
	}

	// Kind is passed through; a non-healable kind only reports.
	_, out, _ = run("--session", testSID8, "--task", testTask, "--kind", "permission-failures")
	if !strings.HasSuffix(strings.TrimSpace(out), "-> report-only") {
		t.Fatalf("permission-failures: out=%q", out)
	}

	// After one resume it reopens interactive.
	f.ledger = []map[string]any{{"session_id": testSID, "resumed_from": testSID}}
	_, out, _ = run("--session", testSID8, "--task", testTask, "--kind", "stream-closed")
	want = "HEAL " + testSID8 + " [stream-closed] task='my task' resumes=1 -> reopen-interactive\n"
	if out != want {
		t.Fatalf("after one resume: out=%q want %q", out, want)
	}
	// A padded session is stripped before the ledger join.
	_, out, _ = run("--session", "  "+testSID8+" ", "--task", testTask, "--kind", "stream-closed")
	if !strings.HasSuffix(strings.TrimSpace(out), "resumes=1 -> reopen-interactive") {
		t.Fatalf("padded session: out=%q", out)
	}

	// An open card refuses the restart with its token first.
	f.ledger = nil
	f.items = []map[string]any{{"producer_id": testSID, "item_id": "a3e612d9908f0dba269a950b18f3e90f"}}
	code, out, _ = run("--session", testSID8, "--task", testTask, "--kind", "stream-closed")
	lines := strings.Split(strings.TrimSpace(out), "\n")
	if code != 1 || len(lines) != 2 || lines[0] != RefusalOpenCard ||
		!strings.Contains(lines[1], "a3e612d9908f0dba269a950b18f3e90f") {
		t.Fatalf("open card: code=%d out=%q", code, out)
	}
	f.items = nil

	// An unreadable store refuses rather than clearing.
	{
		var o, e bytes.Buffer
		code := Run([]string{"--session", testSID8, "--task", testTask, "--kind", "stream-closed",
			"--endpoint", "http://127.0.0.1:1"}, &o, &e, Deps{})
		if code != 1 || !strings.HasPrefix(o.String(), RefusalStoreUnreachable+"\n") {
			t.Fatalf("unreadable store: code=%d out=%q", code, o.String())
		}
	}

	// An option token is not a flag value.
	if code, _, _ := run("--session", "--task", testTask, "--kind", "stream-closed"); code != 2 {
		t.Fatalf("option token as value: code=%d, want 2", code)
	}
	// Kind is required; an unknown/unsplit kind is an error.
	if code, _, _ := run("--session", testSID8, "--task", testTask); code != 2 {
		t.Fatalf("missing kind: code=%d, want 2", code)
	}
	for _, bad := range []string{"stuck:stream-closed", "stream_closed", "parked-gate"} {
		if code, _, _ := run("--session", testSID8, "--task", testTask, "--kind", bad); code != 2 {
			t.Fatalf("bad kind %q: code=%d, want 2", bad, code)
		}
	}
	// A short session is refused.
	for _, bad := range []string{"", "abc"} {
		if code, _, _ := run("--session", bad, "--task", testTask, "--kind", "stream-closed"); code != 2 {
			t.Fatalf("short session %q: code=%d, want 2", bad, code)
		}
	}
	// --ledger-dir is accepted and ignored, with a warning.
	var o, e bytes.Buffer
	code = Run([]string{"--session", testSID8, "--task", testTask, "--kind", "stream-closed",
		"--endpoint", server.URL, "--ledger-dir", "/tmp/old"}, &o, &e, Deps{})
	if code != 0 || !strings.Contains(e.String(), "accepted and IGNORED") {
		t.Fatalf("--ledger-dir: code=%d stderr=%q", code, e.String())
	}
}

func TestStoreTimeoutRejectsInvalidValues(t *testing.T) {
	for _, bad := range []string{"0", "-1", "NaN", "Inf", "+Inf", "-Inf", "abc"} {
		t.Setenv("ATTENTION_STORE_TIMEOUT", bad)
		if got := StoreTimeout(); got != 3*time.Second {
			t.Fatalf("ATTENTION_STORE_TIMEOUT=%q: got %v, want the 3s default", bad, got)
		}
	}
}

func TestPyReprEscapesControlCharacters(t *testing.T) {
	got := pyRepr("a\x00b\x1fc")
	want := "'a\\x00b\\x1fc'"
	if got != want {
		t.Fatalf("pyRepr = %q, want %q", got, want)
	}
	if got := pyRepr("it's"); got != `"it's"` {
		t.Fatalf("pyRepr single-quote = %q", got)
	}
	// A non-printable Unicode character is escaped, not emitted raw.
	if got := pyRepr("a\u200bb"); got != `'a\u200bb'` {
		t.Fatalf("pyRepr non-printable unicode = %q", got)
	}
}

func TestDeathsFromLedgerUnreadableStoreIsZero(t *testing.T) {
	if got := DeathsFromLedger(testSID8, "http://127.0.0.1:1"); got != 0 {
		t.Fatalf("unreadable ledger: deaths = %d, want 0", got)
	}
}

func TestHealNilEffectsDoNotPanic(t *testing.T) {
	if _, err := Heal(testSID, testTask, KindStreamClosed, 0, Effects{}); err != nil {
		t.Fatalf("nil effects resume: %v", err)
	}
	if _, err := Heal(testSID, testTask, KindStreamClosed, 1, Effects{}); err != nil {
		t.Fatalf("nil effects interactive: %v", err)
	}
	if _, err := Heal(testSID, testTask, KindBlockedCloser, 0, Effects{}); err != nil {
		t.Fatalf("nil effects report: %v", err)
	}
}
