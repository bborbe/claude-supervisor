// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/bborbe/claude-supervisor/pkg/ownership"
)

// These tests carry the assertions of scripts/tests/test_owner.py in Go. Each
// test function is named after the Python method it carries; the mapping table
// lives on the port task page.

var ownerLiveSet = []string{"OK", "WORKING", "LAPSED", "IDLE", "STALE"}

var ownerExpectedLiveVerdict = map[string]string{
	"OK": "owner", "WORKING": "owner", "LAPSED": "owner", "IDLE": "owner",
	"STALE": "owner", "STOPPED": "not-owner", "SLEEPING": "cannot-tell",
	"UNARMED": "cannot-tell", "INVALID": "cannot-tell",
	"WRONG-BRANCH": "cannot-tell", "EXITED": "cannot-tell",
}

func TestOwnerVerdictLiveArmedIsOwner(t *testing.T) {
	for _, loop := range ownerLiveSet {
		verdict, reason := VerdictOf(SessionVerdictLive, loop)
		if verdict != OwnershipOwner || reason != "live-armed" {
			t.Fatalf("loop %s: got (%s, %s), want (owner, live-armed)", loop, verdict, reason)
		}
	}
}

func TestOwnerVerdictLiveStoppedIsNotOwner(t *testing.T) {
	verdict, reason := VerdictOf(SessionVerdictLive, LoopStateStopped)
	if verdict != OwnershipNotOwner || reason != "loop-stopped" {
		t.Fatalf("got (%s, %s), want (not-owner, loop-stopped)", verdict, reason)
	}
}

func TestOwnerVerdictStoppedOutranksSession(t *testing.T) {
	for _, session := range []string{"LIVE", "ABSENT", "UNKNOWN", "MALFORMED", "NONE", ""} {
		verdict, reason := VerdictOf(session, LoopStateStopped)
		if verdict != OwnershipNotOwner || reason != "loop-stopped" {
			t.Fatalf("session %q: got (%s, %s), want (not-owner, loop-stopped)", session, verdict, reason)
		}
	}
}

func TestOwnerVerdictUnmeasurableLoopStates(t *testing.T) {
	for loop, reason := range map[string]string{
		"SLEEPING": "loop-sleeping", "UNARMED": "loop-unarmed", "INVALID": "loop-invalid",
		"UNREADABLE": "loop-unreadable", "WRONG-BRANCH": "loop-wrong-branch",
	} {
		verdict, got := VerdictOf(SessionVerdictLive, loop)
		if verdict != OwnershipCannotTell || got != reason {
			t.Fatalf("loop %s: got (%s, %s), want (cannot-tell, %s)", loop, verdict, got, reason)
		}
	}
}

func TestOwnerVerdictUnreadableSessionProbe(t *testing.T) {
	for _, session := range []string{"UNKNOWN", "AMBIGUOUS", "MALFORMED"} {
		verdict, reason := VerdictOf(session, LoopStateOK)
		if verdict != OwnershipCannotTell || reason != "session-undecidable" {
			t.Fatalf("session %s: got (%s, %s)", session, verdict, reason)
		}
	}
}

func TestOwnerVerdictAbsentSession(t *testing.T) {
	for _, loop := range []string{"OK", "STALE", "UNARMED", "INVALID"} {
		verdict, reason := VerdictOf(SessionVerdictAbsent, loop)
		if verdict != OwnershipNotOwner || reason != "session-absent" {
			t.Fatalf("loop %s: got (%s, %s)", loop, verdict, reason)
		}
	}
}

func TestOwnerVerdictNoRecordedSession(t *testing.T) {
	for _, loop := range []string{"OK", "UNARMED", "INVALID", "NONE"} {
		verdict, reason := VerdictOf(SessionVerdictNone, loop)
		if verdict != OwnershipNotOwner || reason != "no-session" {
			t.Fatalf("loop %s: got (%s, %s)", loop, verdict, reason)
		}
	}
}

func TestOwnerVerdictLiveNoLoopRead(t *testing.T) {
	verdict, reason := VerdictOf(SessionVerdictLive, LoopStateNone)
	if verdict != OwnershipCannotTell || reason != "loop-unread" {
		t.Fatalf("got (%s, %s), want (cannot-tell, loop-unread)", verdict, reason)
	}
}

func TestOwnerVerdictExhaustiveOwnerSet(t *testing.T) {
	sessions := []string{"LIVE", "ABSENT", "UNKNOWN", "AMBIGUOUS", "MALFORMED", "NONE"}
	loops := []string{
		"OK", "WORKING", "LAPSED", "IDLE", "STALE", "STOPPED", "SLEEPING", "UNARMED",
		"INVALID", "UNREADABLE", "WRONG-BRANCH", "EXITED", "NONE",
	}
	owners := map[string]bool{}
	for _, session := range sessions {
		for _, loop := range loops {
			if verdict, _ := VerdictOf(session, loop); verdict == OwnershipOwner {
				owners[session+"|"+loop] = true
			}
		}
	}
	want := map[string]bool{}
	for _, loop := range ownerLiveSet {
		want["LIVE|"+loop] = true
	}
	if len(owners) != len(want) {
		t.Fatalf("owner pairs = %v, want %v", owners, want)
	}
	for key := range want {
		if !owners[key] {
			t.Fatalf("missing owner pair %s (got %v)", key, owners)
		}
	}
}

func ownerVerdictTable(loopStates []string, expected map[string]string) (map[string]string, error) {
	table := make(map[string]string, len(loopStates))
	for _, state := range loopStates {
		verdict, ok := expected[state]
		if !ok {
			return nil, fmt.Errorf("loop state %s has no verdict", state)
		}
		table[state] = verdict
	}
	return table, nil
}

func TestOwnerVerdictEveryLoopStateHasVerdict(t *testing.T) {
	table, err := ownerVerdictTable(LoopStates, ownerExpectedLiveVerdict)
	if err != nil {
		t.Fatal(err)
	}
	if len(table) != len(LoopStates) {
		t.Fatalf("table len = %d, want %d", len(table), len(LoopStates))
	}
	for loop, want := range table {
		if got, _ := VerdictOf(SessionVerdictLive, loop); got != want {
			t.Fatalf("loop %s: got %s, want %s", loop, got, want)
		}
	}
}

func TestOwnerVerdictStateAddedWithoutVerdictFails(t *testing.T) {
	fake := append(append([]string{}, LoopStates...), "BRAND-NEW")
	if _, err := ownerVerdictTable(fake, ownerExpectedLiveVerdict); err == nil {
		t.Fatal("a loop state with no verdict row did not fail")
	}
}

func TestOwnerVerdictExitedBesideGoneSession(t *testing.T) {
	verdict, reason := VerdictOf(SessionVerdictAbsent, LoopStateExited)
	if verdict != OwnershipNotOwner || reason != "session-absent" {
		t.Fatalf("got (%s, %s), want (not-owner, session-absent)", verdict, reason)
	}
}

var ownerStateToken = regexp.MustCompile("`([A-Z][A-Z-]*)`")

func ownerLoopStatesIn(text string, known []string) map[string]bool {
	knownSet := map[string]bool{}
	for _, state := range known {
		knownSet[state] = true
	}
	out := map[string]bool{}
	for _, match := range ownerStateToken.FindAllStringSubmatch(text, -1) {
		if knownSet[match[1]] {
			out[match[1]] = true
		}
	}
	return out
}

func ownerLiveSetMap() map[string]bool {
	out := map[string]bool{}
	for _, state := range ownerLiveSet {
		out[state] = true
	}
	return out
}

func ownerDocLines(t *testing.T) []string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("..", "docs", "session-tiers.md"))
	if err != nil {
		t.Fatalf("read session-tiers.md: %v", err)
	}
	return strings.Split(string(data), "\n")
}

func TestOwnerDocOwnerStatements(t *testing.T) {
	lines := ownerDocLines(t)
	var sentence, bullet []string
	for _, line := range lines {
		if strings.HasPrefix(line, "**Owner:**") {
			sentence = append(sentence, line)
		}
		if strings.HasPrefix(line, "- **`owner`**") {
			bullet = append(bullet, line)
		}
	}
	if len(sentence) != 1 || len(bullet) != 1 {
		t.Fatalf("expected one Owner sentence and one owner bullet, got %d/%d", len(sentence), len(bullet))
	}
	want := ownerLiveSetMap()
	for name, text := range map[string]string{"sentence": sentence[0], "bullet": bullet[0]} {
		got := ownerLoopStatesIn(text, LoopStates)
		if len(got) != len(want) {
			t.Fatalf("%s loop states = %v, want %v", name, got, want)
		}
		for state := range want {
			if !got[state] {
				t.Fatalf("%s missing loop state %s", name, state)
			}
		}
	}
}

func TestOwnerDocCannotTellStatements(t *testing.T) {
	lines := ownerDocLines(t)
	start := -1
	for i, line := range lines {
		if strings.HasPrefix(line, "- **`cannot-tell`**") {
			start = i
		}
	}
	if start < 0 {
		t.Fatal("expected one cannot-tell bullet")
	}
	end := start + 5
	if end > len(lines) {
		end = len(lines)
	}
	bullet := strings.Join(lines[start:end], " ")
	got := ownerLoopStatesIn(bullet, LoopStates)
	want := map[string]bool{}
	for state, verdict := range ownerExpectedLiveVerdict {
		if verdict == "cannot-tell" && state != "EXITED" {
			want[state] = true
		}
	}
	if len(got) != len(want) {
		t.Fatalf("cannot-tell states = %v, want %v", got, want)
	}
	for state := range want {
		if !got[state] {
			t.Fatalf("cannot-tell bullet missing %s", state)
		}
	}
}

// TestOwnerDocstringStatements carries the owner.py docstring assertion on the
// surviving doc: the docstring itself is Python-only machinery.
func TestOwnerDocstringStatements(t *testing.T) {
	TestOwnerDocOwnerStatements(t)
}

type ownerProbeRunner struct {
	stdout, stderr string
	code           int
	err            error
	args           [][]string
	deadlines      []time.Time
}

func (r *ownerProbeRunner) run(ctx context.Context, name string, args ...string) (string, string, int, error) {
	r.args = append(r.args, append([]string{name}, args...))
	deadline, _ := ctx.Deadline()
	r.deadlines = append(r.deadlines, deadline)
	return r.stdout, r.stderr, r.code, r.err
}

func TestOwnerSessionVerdictAbsentFromExit1(t *testing.T) {
	runner := &ownerProbeRunner{code: 1, stderr: "ABSENT — sid-1\n"}
	got, _ := newSessionLivenessProbe("", runner.run)(context.Background(), "sid-1")
	if got != SessionVerdictAbsent {
		t.Fatalf("got %q, want ABSENT", got)
	}
}

func TestOwnerSessionVerdictLiveFromExit0(t *testing.T) {
	runner := &ownerProbeRunner{code: 0, stdout: "LIVE — sid-1\n"}
	got, _ := newSessionLivenessProbe("", runner.run)(context.Background(), "sid-1")
	if got != SessionVerdictLive {
		t.Fatalf("got %q, want LIVE", got)
	}
}

func TestOwnerSessionVerdictExitCodeWinsOverStdout(t *testing.T) {
	runner := &ownerProbeRunner{code: 1, stdout: "LIVE — sid-1\n",
		stderr: "ABSENT — no session id matches sid-1\n"}
	got, _ := newSessionLivenessProbe("", runner.run)(context.Background(), "sid-1")
	if got != SessionVerdictAbsent {
		t.Fatalf("got %q, want ABSENT (exit code must win over stdout)", got)
	}
}

func TestOwnerSessionVerdictExit1WithoutAbsentLine(t *testing.T) {
	runner := &ownerProbeRunner{code: 1,
		stderr: "Traceback (most recent call last):\n  ...\nKeyError: \"session_id\"\n"}
	got, _ := newSessionLivenessProbe("", runner.run)(context.Background(), "sid-1")
	if got != SessionVerdictUnknown {
		t.Fatalf("got %q, want UNKNOWN", got)
	}
}

func TestOwnerSessionVerdictAbsentSeparatorVariants(t *testing.T) {
	for _, stderr := range []string{
		"ABSENT — no session id matches sid-1\n",
		"ABSENT: no session id matches sid-1\n",
		"\nABSENT — no session id matches sid-1\n",
	} {
		runner := &ownerProbeRunner{code: 1, stderr: stderr}
		got, _ := newSessionLivenessProbe("", runner.run)(context.Background(), "sid-1")
		if got != SessionVerdictAbsent {
			t.Fatalf("stderr %q: got %q, want ABSENT", stderr, got)
		}
	}
}

func TestOwnerSessionVerdictNonAbsentWord(t *testing.T) {
	for _, stderr := range []string{
		"ABSENTEE — sid-1\n", "warning: ABSENT is licensed per id\n",
	} {
		runner := &ownerProbeRunner{code: 1, stderr: stderr}
		got, _ := newSessionLivenessProbe("", runner.run)(context.Background(), "sid-1")
		if got != SessionVerdictUnknown {
			t.Fatalf("stderr %q: got %q, want UNKNOWN", stderr, got)
		}
	}
}

func TestOwnerSessionVerdictProbeBoundedByTimeout(t *testing.T) {
	runner := &ownerProbeRunner{code: 0}
	_, _ = newSessionLivenessProbe("", runner.run)(context.Background(), "sid-1")
	if len(runner.deadlines) != 1 || runner.deadlines[0].IsZero() {
		t.Fatalf("expected one bounded probe call, got %v", runner.deadlines)
	}
	remaining := time.Until(runner.deadlines[0])
	if remaining > topicProbeTimeout || remaining < topicProbeTimeout-2*time.Second {
		t.Fatalf("deadline in %v, want about %v", remaining, topicProbeTimeout)
	}
}

func TestOwnerSessionVerdictProbeInvokedWithCheckAndID(t *testing.T) {
	runner := &ownerProbeRunner{code: 0}
	_, _ = newSessionLivenessProbe("", runner.run)(context.Background(), "sid-1")
	if len(runner.args) != 1 {
		t.Fatalf("calls = %d, want 1", len(runner.args))
	}
	args := runner.args[0]
	if len(args) < 3 || args[len(args)-3] != "liveness-oracle" ||
		args[len(args)-2] != "--check" || args[len(args)-1] != "sid-1" {
		t.Fatalf("args = %v, want ... liveness-oracle --check sid-1", args)
	}
}

func TestOwnerSessionVerdictUnrunnableProbe(t *testing.T) {
	runner := &ownerProbeRunner{err: fmt.Errorf("no interpreter")}
	got, _ := newSessionLivenessProbe("", runner.run)(context.Background(), "sid-1")
	if got != SessionVerdictUnknown {
		t.Fatalf("got %q, want UNKNOWN", got)
	}
}

func TestOwnerSessionVerdictHungProbe(t *testing.T) {
	runner := &ownerProbeRunner{err: context.DeadlineExceeded}
	got, _ := newSessionLivenessProbe("", runner.run)(context.Background(), "sid-1")
	if got != SessionVerdictUnknown {
		t.Fatalf("got %q, want UNKNOWN", got)
	}
}

func TestOwnerSessionVerdictEveryDocumentedCode(t *testing.T) {
	cases := []struct {
		code int
		want string
	}{
		{0, SessionVerdictLive}, {1, SessionVerdictAbsent}, {2, SessionVerdictUnknown},
		{3, SessionVerdictAmbiguous}, {4, SessionVerdictMalformed},
	}
	for _, c := range cases {
		stderr := ""
		if c.code == 1 {
			stderr = "ABSENT — sid-1\n"
		}
		runner := &ownerProbeRunner{code: c.code, stderr: stderr}
		got, _ := newSessionLivenessProbe("", runner.run)(context.Background(), "sid-1")
		if got != c.want {
			t.Fatalf("code %d: got %q, want %q", c.code, got, c.want)
		}
	}
}

func TestOwnerSessionVerdictUndocumentedExit(t *testing.T) {
	runner := &ownerProbeRunner{code: 7}
	got, _ := newSessionLivenessProbe("", runner.run)(context.Background(), "sid-1")
	if got != SessionVerdictUnknown {
		t.Fatalf("got %q, want UNKNOWN", got)
	}
}

func TestOwnerSessionVerdictTableMatchesInstrument(t *testing.T) {
	want := map[int]string{
		0: SessionVerdictLive, 1: SessionVerdictAbsent, 2: SessionVerdictUnknown,
		3: SessionVerdictAmbiguous, 4: SessionVerdictMalformed,
	}
	if len(sessionVerdictByExit) != len(want) {
		t.Fatalf("sessionVerdictByExit = %v, want %v", sessionVerdictByExit, want)
	}
	for code, word := range want {
		if sessionVerdictByExit[code] != word {
			t.Fatalf("code %d = %q, want %q", code, sessionVerdictByExit[code], word)
		}
	}
	words := map[string]bool{}
	for _, state := range AllLivenessStates {
		word := livenessWordByState[state]
		if word == "" || words[word] {
			t.Fatalf("state %s maps to %q; want a distinct non-empty word", state, word)
		}
		words[word] = true
	}
}

func TestOwnerSessionVerdictCodesDistinct(t *testing.T) {
	words := []string{
		SessionVerdictLive, SessionVerdictAbsent, SessionVerdictUnknown,
		SessionVerdictAmbiguous, SessionVerdictMalformed,
	}
	seen := map[string]bool{}
	for _, word := range words {
		if seen[word] {
			t.Fatalf("duplicate session verdict word %q", word)
		}
		seen[word] = true
	}
}

type ownerLoopInvoker struct {
	stdout, stderr string
	code           int
	err            error
	args           [][]string
	deadlines      []time.Time
}

func (i *ownerLoopInvoker) invoke(ctx context.Context, args ...string) (string, string, int, error) {
	i.args = append(i.args, append([]string{}, args...))
	deadline, _ := ctx.Deadline()
	i.deadlines = append(i.deadlines, deadline)
	return i.stdout, i.stderr, i.code, i.err
}

func TestOwnerLoopStateBoundedByTimeout(t *testing.T) {
	inv := &ownerLoopInvoker{stdout: "OK\tslug\tdetail\n"}
	probe := NewLoopStateProbe(inv.invoke)
	_, _, _ = probe(context.Background(), "A Goal", "goal", "")
	if len(inv.deadlines) != 1 || inv.deadlines[0].IsZero() {
		t.Fatalf("expected one bounded call, got %v", inv.deadlines)
	}
	remaining := time.Until(inv.deadlines[0])
	if remaining > topicProbeTimeout || remaining < topicProbeTimeout-2*time.Second {
		t.Fatalf("deadline in %v, want about %v", remaining, topicProbeTimeout)
	}
}

func TestOwnerLoopStateVaultForwarded(t *testing.T) {
	inv := &ownerLoopInvoker{stdout: "OK\tslug\tdetail\n"}
	probe := NewLoopStateProbe(inv.invoke)
	_, _, _ = probe(context.Background(), "A Goal", "goal", "/tmp/some-vault")
	args := inv.args[0]
	index := -1
	for i, arg := range args {
		if arg == "--vault" {
			index = i
		}
	}
	if index < 0 || index+1 >= len(args) || args[index+1] != "/tmp/some-vault" {
		t.Fatalf("args = %v, want --vault /tmp/some-vault", args)
	}
}

func TestOwnerLoopStateNoVaultFlag(t *testing.T) {
	inv := &ownerLoopInvoker{stdout: "OK\tslug\tdetail\n"}
	probe := NewLoopStateProbe(inv.invoke)
	_, _, _ = probe(context.Background(), "A Goal", "goal", "")
	for _, arg := range inv.args[0] {
		if arg == "--vault" {
			t.Fatalf("args = %v, want no --vault", inv.args[0])
		}
	}
}

func TestOwnerLoopStateUnrunnableProbe(t *testing.T) {
	inv := &ownerLoopInvoker{err: fmt.Errorf("no interpreter")}
	state, _, _ := NewLoopStateProbe(inv.invoke)(context.Background(), "A Goal", "goal", "")
	if state != LoopStateUnreadable {
		t.Fatalf("state = %q, want UNREADABLE", state)
	}
}

func TestOwnerLoopStateHungProbe(t *testing.T) {
	inv := &ownerLoopInvoker{err: context.DeadlineExceeded}
	state, _, _ := NewLoopStateProbe(inv.invoke)(context.Background(), "A Goal", "goal", "")
	if state != LoopStateUnreadable {
		t.Fatalf("state = %q, want UNREADABLE", state)
	}
}

func TestOwnerLoopStateCrashedProbeNotInvalid(t *testing.T) {
	inv := &ownerLoopInvoker{code: 1, stderr: "Traceback (most recent call last):\n"}
	state, _, _ := NewLoopStateProbe(inv.invoke)(context.Background(), "A Goal", "goal", "")
	if state == LoopStateInvalid {
		t.Fatalf("crashed probe read as INVALID")
	}
	if state != LoopStateUnreadable {
		t.Fatalf("state = %q, want UNREADABLE", state)
	}
}

func TestOwnerLoopStateEveryDocumentedState(t *testing.T) {
	for _, state := range []string{
		"OK", "WORKING", "IDLE", "STALE", "STOPPED", "UNARMED", "INVALID", "WRONG-BRANCH",
	} {
		inv := &ownerLoopInvoker{stdout: state + "\tslug\tdetail\n"}
		got, _, _ := NewLoopStateProbe(inv.invoke)(context.Background(), "A Goal", "goal", "")
		if got != state {
			t.Fatalf("state = %q, want %q", got, state)
		}
	}
}

func TestOwnerLoopStateUnrecognisedStateIsUnreadable(t *testing.T) {
	inv := &ownerLoopInvoker{stdout: "BANANA\tslug\tdetail\n"}
	got, _, _ := NewLoopStateProbe(inv.invoke)(context.Background(), "A Goal", "goal", "")
	if got != LoopStateUnreadable {
		t.Fatalf("state = %q, want UNREADABLE", got)
	}
}

func TestOwnerLoopStateWrongBranch(t *testing.T) {
	inv := &ownerLoopInvoker{stdout: "WRONG-BRANCH\tslug\trecord is on branch goal\n"}
	got, detail, _ := NewLoopStateProbe(inv.invoke)(context.Background(), "A Goal", "goal", "")
	if got != "WRONG-BRANCH" || detail != "record is on branch goal" {
		t.Fatalf("got (%q, %q), want (WRONG-BRANCH, record is on branch goal)", got, detail)
	}
}

func TestOwnerLoopStateSleepingDetailReturned(t *testing.T) {
	inv := &ownerLoopInvoker{
		stdout: "SLEEPING\tslug\tuntil 2026-11-09T08:00:00+01:00 (70856s remaining)\n",
	}
	got, detail, _ := NewLoopStateProbe(inv.invoke)(context.Background(), "A Goal", "goal", "")
	if got != "SLEEPING" || detail != "until 2026-11-09T08:00:00+01:00 (70856s remaining)" {
		t.Fatalf("got (%q, %q)", got, detail)
	}
}

func TestOwnerLoopStateStateAloneAvailable(t *testing.T) {
	inv := &ownerLoopInvoker{stdout: "SLEEPING\tslug\tuntil 2026-11-09T08:00:00+01:00\n"}
	got, _, _ := NewLoopStateProbe(inv.invoke)(context.Background(), "A Goal", "goal", "")
	if got != "SLEEPING" {
		t.Fatalf("state = %q, want SLEEPING", got)
	}
}

func TestOwnerLoopStateNoDetailEmpty(t *testing.T) {
	inv := &ownerLoopInvoker{stdout: "OK\n"}
	got, detail, _ := NewLoopStateProbe(inv.invoke)(context.Background(), "A Goal", "goal", "")
	if got != "OK" || detail != "" {
		t.Fatalf("got (%q, %q), want (OK, \"\")", got, detail)
	}
}

func TestOwnerFrontmatterEmptyWithoutDelimiter(t *testing.T) {
	if got := FlaggedFrontmatter("no frontmatter here"); got != "" {
		t.Fatalf("got %q, want empty", got)
	}
	if got := FlaggedFrontmatter("---\nnever closed"); got != "" {
		t.Fatalf("got %q, want empty", got)
	}
}

func TestOwnerScalarDoesNotSwallowNextKey(t *testing.T) {
	empty := "claude_session_id:\nstatus: in_progress\n"
	value := Scalar(&empty, "claude_session_id")
	if value == nil || *value != "" {
		t.Fatalf("empty value = %v, want empty", value)
	}
	filled := "claude_session_id: abc\n"
	value = Scalar(&filled, "claude_session_id")
	if value == nil || *value != "abc" {
		t.Fatalf("filled value = %v, want abc", value)
	}
}

type ownerRowsLister struct {
	vaultName string
	rows      map[string]string
}

func (f ownerRowsLister) ListAll(_ context.Context, _ string) ([]VaultAPIRow, error) {
	out := make([]VaultAPIRow, 0, len(f.rows))
	for path, sid := range f.rows {
		out = append(out, VaultAPIRow{Vault: f.vaultName, Path: path, SessionID: sid})
	}
	return out, nil
}

func ownerVault(t *testing.T, files map[string]string) string {
	t.Helper()
	vault := t.TempDir()
	for rel, content := range files {
		path := filepath.Join(vault, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatalf("mkdir %s: %v", filepath.Dir(path), err)
		}
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatalf("write %s: %v", path, err)
		}
	}
	return vault
}

func ownerTestProbes(
	vault string,
	sessions map[string]string,
	loops map[string][2]string,
	rows map[string]string,
) OwnershipProbes {
	return OwnershipProbes{
		SessionVerdict: func(_ context.Context, sid string) (string, error) {
			return sessions[sid], nil
		},
		LoopState: func(_ context.Context, subject, branch, _ string) (string, string, error) {
			if loop, ok := loops[subject+"|"+branch]; ok {
				return loop[0], loop[1], nil
			}
			return LoopStateNone, "", nil
		},
		PageLister: ownerRowsLister{vaultName: filepath.Base(vault), rows: rows},
	}
}

func TestOwnerPageStoppedNotOwned(t *testing.T) {
	probes := ownerTestProbes("", map[string]string{"gm-1": "LIVE"},
		map[string][2]string{"A Goal|goal": {"STOPPED", "marker present"}}, nil)
	got := OfPage(context.Background(), probes, "gm-1", "A Goal", "goal", "")
	if got.Verdict != OwnershipNotOwner || got.Reason != "loop-stopped" {
		t.Fatalf("got (%s, %s), want (not-owner, loop-stopped)", got.Verdict, got.Reason)
	}
}

func TestOwnerPageFailedLoopProbeCannotTell(t *testing.T) {
	probes := OwnershipProbes{
		SessionVerdict: func(_ context.Context, _ string) (string, error) {
			return SessionVerdictLive, nil
		},
		LoopState: func(_ context.Context, _, _, _ string) (string, string, error) {
			return "", "", fmt.Errorf("probe failed")
		},
	}
	got := OfPage(context.Background(), probes, "gm-1", "A Goal", "goal", "")
	if got.Verdict != OwnershipCannotTell || got.Reason != "loop-unreadable" {
		t.Fatalf("got (%s, %s), want (cannot-tell, loop-unreadable)", got.Verdict, got.Reason)
	}
}

func TestOwnerPageFailedSessionProbeCannotTell(t *testing.T) {
	probes := ownerTestProbes("", map[string]string{"gm-1": "UNKNOWN"},
		map[string][2]string{"A Goal|goal": {"OK", ""}}, nil)
	got := OfPage(context.Background(), probes, "gm-1", "A Goal", "goal", "")
	if got.Verdict != OwnershipCannotTell || got.Reason != "session-undecidable" {
		t.Fatalf("got (%s, %s), want (cannot-tell, session-undecidable)", got.Verdict, got.Reason)
	}
}

func TestOwnerPagePathMatchesExactBasename(t *testing.T) {
	vault := ownerVault(t, map[string]string{
		"24 Goals/A Goal.md":       "---\nclaude_session_id: gm-1\n---\n",
		"24 Goals/A Goal Extra.md": "---\nclaude_session_id: gm-2\n---\n",
	})
	found, _ := ownership.Locate(vault, "A Goal", "goal", "")
	if filepath.Base(found) != "A Goal.md" {
		t.Fatalf("found %q, want A Goal.md", found)
	}
}

func TestOwnerPagePathFindsTopicPage(t *testing.T) {
	vault := ownerVault(t, map[string]string{
		"23 Topics/A Topic.md": "---\nclaude_session_id: tm-1\n---\n",
	})
	found, _ := ownership.Locate(vault, "A Topic", "topic", "")
	if !strings.HasSuffix(filepath.ToSlash(found), "23 Topics/A Topic.md") {
		t.Fatalf("found %q, want .../23 Topics/A Topic.md", found)
	}
}

func TestOwnerPagePathNoSubjectPageForFleet(t *testing.T) {
	vault := ownerVault(t, map[string]string{
		"24 Goals/A Goal.md": "---\nclaude_session_id: gm-1\n---\n",
	})
	found, _ := ownership.Locate(vault, "A Goal", "fleet", "")
	if found != "" {
		t.Fatalf("found %q, want empty for fleet", found)
	}
}

func TestOwnerGoalManagerOwnsGoalDirectly(t *testing.T) {
	vault := ownerVault(t, map[string]string{
		"23 Topics/A Topic.md": "---\nclaude_session_id: tm-1\n---\n## Goals\n\n- [[A Goal]] — x\n",
		"24 Goals/A Goal.md":   "---\nclaude_session_id: gm-1\n---\n",
	})
	rows := map[string]string{"23 Topics/A Topic.md": "tm-1", "24 Goals/A Goal.md": "gm-1"}
	probes := ownerTestProbes(vault, map[string]string{"gm-1": "LIVE", "tm-1": "LIVE"},
		map[string][2]string{"A Goal|goal": {"OK", ""}, "A Topic|topic": {"OK", ""}}, rows)
	got := OfSubject(context.Background(), probes, vault, "A Goal", "goal", "", "")
	if got.Verdict != OwnershipOwner || got.SessionID != "gm-1" {
		t.Fatalf("got (%s, %s), want (owner, gm-1)", got.Verdict, got.SessionID)
	}
}

func TestOwnerGoalManagerOwnsGoalWithNoTopic(t *testing.T) {
	vault := ownerVault(t, map[string]string{
		"24 Goals/A Goal.md": "---\nclaude_session_id: gm-1\n---\n",
	})
	probes := ownerTestProbes(vault, map[string]string{"gm-1": "LIVE"},
		map[string][2]string{"A Goal|goal": {"OK", ""}},
		map[string]string{"24 Goals/A Goal.md": "gm-1"})
	got := OfSubject(context.Background(), probes, vault, "A Goal", "goal", "", "")
	if got.Verdict != OwnershipOwner || got.SessionID != "gm-1" {
		t.Fatalf("got (%s, %s), want (owner, gm-1)", got.Verdict, got.SessionID)
	}
}

func TestOwnerGoalNoTopicNoLiveManagerFallsToFleet(t *testing.T) {
	vault := ownerVault(t, map[string]string{
		"24 Goals/A Goal.md": "---\nclaude_session_id: gm-gone\n---\n",
	})
	probes := ownerTestProbes(vault, map[string]string{},
		map[string][2]string{"A Goal|goal": {"OK", ""}},
		map[string]string{"24 Goals/A Goal.md": "gm-gone"})
	got := OfSubject(context.Background(), probes, vault, "A Goal", "goal", "", "")
	if got.Verdict != OwnershipNotOwner {
		t.Fatalf("verdict = %q, want not-owner", got.Verdict)
	}
}

func TestOwnerStoodDownGoalManagerNotOwner(t *testing.T) {
	vault := ownerVault(t, map[string]string{
		"24 Goals/A Goal.md": "---\nclaude_session_id: gm-1\n---\n",
	})
	probes := ownerTestProbes(vault, map[string]string{"gm-1": "LIVE"},
		map[string][2]string{"A Goal|goal": {"STOPPED", "marker present"}},
		map[string]string{"24 Goals/A Goal.md": "gm-1"})
	got := OfSubject(context.Background(), probes, vault, "A Goal", "goal", "", "")
	if got.Verdict != OwnershipNotOwner || got.Reason != "loop-stopped" {
		t.Fatalf("got (%s, %s), want (not-owner, loop-stopped)", got.Verdict, got.Reason)
	}
}

func TestOwnerStoodDownGoalHandsToLiveTopic(t *testing.T) {
	vault := ownerVault(t, map[string]string{
		"23 Topics/A Topic.md": "---\nclaude_session_id: tm-1\n---\n## Goals\n\n- [[A Goal]] — x\n",
		"24 Goals/A Goal.md":   "---\nclaude_session_id: gm-1\n---\n",
	})
	rows := map[string]string{"23 Topics/A Topic.md": "tm-1", "24 Goals/A Goal.md": "gm-1"}
	probes := ownerTestProbes(vault, map[string]string{"gm-1": "LIVE", "tm-1": "LIVE"},
		map[string][2]string{"A Goal|goal": {"STOPPED", "marker present"}, "A Topic|topic": {"OK", ""}}, rows)
	got := OfSubject(context.Background(), probes, vault, "A Goal", "goal", "", "")
	if got.Verdict != OwnershipOwner || got.SessionID != "tm-1" {
		t.Fatalf("got (%s, %s), want (owner, tm-1)", got.Verdict, got.SessionID)
	}
}

func TestOwnerUnmeasurableGoalManagerNeverAnsweredByTopic(t *testing.T) {
	vault := ownerVault(t, map[string]string{
		"23 Topics/A Topic.md": "---\nclaude_session_id: tm-1\n---\n## Goals\n\n- [[A Goal]] — x\n",
		"24 Goals/A Goal.md":   "---\nclaude_session_id: gm-1\n---\n",
	})
	rows := map[string]string{"23 Topics/A Topic.md": "tm-1", "24 Goals/A Goal.md": "gm-1"}
	probes := ownerTestProbes(vault, map[string]string{"gm-1": "UNKNOWN", "tm-1": "LIVE"},
		map[string][2]string{"A Goal|goal": {"OK", ""}, "A Topic|topic": {"OK", ""}}, rows)
	got := OfSubject(context.Background(), probes, vault, "A Goal", "goal", "", "")
	if got.Verdict != OwnershipCannotTell || got.SessionID != "gm-1" {
		t.Fatalf("got (%s, %s), want (cannot-tell, gm-1)", got.Verdict, got.SessionID)
	}
}

func TestOwnerDeclaringTopicHonoursTopicsDirOverride(t *testing.T) {
	vault := ownerVault(t, map[string]string{
		"custom-topics/A Topic.md": "---\nclaude_session_id: tm-1\n---\n## Goals\n\n- [[A Goal]]\n",
		"24 Goals/A Goal.md":       "---\nclaude_session_id: gm-gone\n---\n",
	})
	rows := map[string]string{"custom-topics/A Topic.md": "tm-1", "24 Goals/A Goal.md": "gm-gone"}
	probes := ownerTestProbes(vault, map[string]string{"tm-1": "LIVE"},
		map[string][2]string{"A Goal|goal": {"OK", ""}, "A Topic|topic": {"OK", ""}}, rows)
	got := OfSubject(context.Background(), probes, vault, "A Goal", "goal", "", "custom-topics")
	if got.Verdict != OwnershipOwner || got.SessionID != "tm-1" {
		t.Fatalf("got (%s, %s), want (owner, tm-1)", got.Verdict, got.SessionID)
	}
}

func TestOwnerGoalCallerPassingGoalsFolderStillResolves(t *testing.T) {
	vault := ownerVault(t, map[string]string{
		"23 Topics/A Topic.md": "---\nclaude_session_id: tm-1\n---\n## Goals\n\n- [[A Goal]]\n",
		"24 Goals/A Goal.md":   "---\nclaude_session_id: gm-gone\n---\n",
	})
	rows := map[string]string{"23 Topics/A Topic.md": "tm-1", "24 Goals/A Goal.md": "gm-gone"}
	probes := ownerTestProbes(vault, map[string]string{"tm-1": "LIVE"},
		map[string][2]string{"A Goal|goal": {"OK", ""}, "A Topic|topic": {"OK", ""}}, rows)
	got := OfSubject(context.Background(), probes, vault, "A Goal", "goal",
		filepath.Join(vault, "24 Goals"), "")
	if got.Verdict != OwnershipOwner || got.SessionID != "tm-1" {
		t.Fatalf("got (%s, %s), want (owner, tm-1)", got.Verdict, got.SessionID)
	}
}

func TestOwnerUnlistableSubjectFolderIsCannotTell(t *testing.T) {
	vault := ownerVault(t, map[string]string{
		"23 Topics/A Topic.md": "x",
	})
	notADir := filepath.Join(vault, "23 Topics", "A Topic.md")
	probes := ownerTestProbes(vault, nil, nil, nil)
	got := OfSubject(context.Background(), probes, vault, "A Topic", "topic", notADir, "")
	if got.Verdict != OwnershipCannotTell || got.Reason != "page-unreadable" {
		t.Fatalf("got (%s, %s), want (cannot-tell, page-unreadable)", got.Verdict, got.Reason)
	}
}

func TestOwnerMissingOverrideFolderIsKnownAbsence(t *testing.T) {
	vault := ownerVault(t, map[string]string{})
	probes := ownerTestProbes(vault, nil, nil, nil)
	got := OfSubject(context.Background(), probes, vault, "A Goal", "goal",
		filepath.Join(vault, "no-such-folder"), "")
	if got.Verdict != OwnershipNotOwner {
		t.Fatalf("verdict = %q, want not-owner", got.Verdict)
	}
}

func TestOwnerGenuinelyAbsentPageNotOwner(t *testing.T) {
	vault := ownerVault(t, map[string]string{})
	probes := ownerTestProbes(vault, map[string]string{}, nil, map[string]string{})
	got := OfSubject(context.Background(), probes, vault, "No Such Goal", "goal", "", "")
	if got.Verdict != OwnershipNotOwner || got.Reason != "no-session" {
		t.Fatalf("got (%s, %s), want (not-owner, no-session)", got.Verdict, got.Reason)
	}
}

func TestOwnerKeeperGoalManagerAloneNoTopic(t *testing.T) {
	vault := ownerVault(t, map[string]string{
		"24 Goals/A Goal.md":   "---\nclaude_session_id: gm-1\n---\n",
		"23 Topics/A Topic.md": "---\nclaude_session_id: tm-gone\n---\n## Goals\n\n- [[A Goal]]\n",
	})
	rows := map[string]string{"24 Goals/A Goal.md": "gm-1", "23 Topics/A Topic.md": "tm-gone"}
	probes := ownerTestProbes(vault, map[string]string{"gm-1": "LIVE"},
		map[string][2]string{"A Goal|goal": {"OK", ""}, "A Topic|topic": {"OK", ""}}, rows)
	if tier := KeeperFor(context.Background(), probes, vault, []string{"A Goal"}, nil, "", ""); tier != "goal" {
		t.Fatalf("tier = %q, want goal", tier)
	}
}

func TestOwnerKeeperBothGoneFallsToFleet(t *testing.T) {
	vault := ownerVault(t, map[string]string{
		"24 Goals/A Goal.md":   "---\nclaude_session_id: gm-gone\n---\n",
		"23 Topics/A Topic.md": "---\nclaude_session_id: tm-gone\n---\n## Goals\n\n- [[A Goal]]\n",
	})
	rows := map[string]string{"24 Goals/A Goal.md": "gm-gone", "23 Topics/A Topic.md": "tm-gone"}
	probes := ownerTestProbes(vault, map[string]string{},
		map[string][2]string{"A Goal|goal": {"OK", ""}, "A Topic|topic": {"OK", ""}}, rows)
	if tier := KeeperFor(context.Background(), probes, vault, []string{"A Goal"}, nil, "", ""); tier != "fleet" {
		t.Fatalf("tier = %q, want fleet", tier)
	}
}

func TestOwnerKeeperGoalLessTaskDeadTopicFallsToFleet(t *testing.T) {
	vault := ownerVault(t, map[string]string{
		"23 Topics/A Topic.md": "---\nclaude_session_id: tm-gone\n---\n",
	})
	probes := ownerTestProbes(vault, map[string]string{},
		map[string][2]string{"A Topic|topic": {"OK", ""}},
		map[string]string{"23 Topics/A Topic.md": "tm-gone"})
	if tier := KeeperFor(context.Background(), probes, vault, nil, []string{"A Topic"}, "", ""); tier != "fleet" {
		t.Fatalf("tier = %q, want fleet", tier)
	}
}

func TestOwnerKeeperUndecidableGoalManagerStopsWalk(t *testing.T) {
	vault := ownerVault(t, map[string]string{
		"24 Goals/A Goal.md":   "---\nclaude_session_id: gm-1\n---\n",
		"23 Topics/A Topic.md": "---\nclaude_session_id: tm-1\n---\n## Goals\n\n- [[A Goal]]\n",
	})
	rows := map[string]string{"24 Goals/A Goal.md": "gm-1", "23 Topics/A Topic.md": "tm-1"}
	probes := ownerTestProbes(vault, map[string]string{"gm-1": "UNKNOWN", "tm-1": "LIVE"},
		map[string][2]string{"A Goal|goal": {"OK", ""}, "A Topic|topic": {"OK", ""}}, rows)
	tier, own, _ := KeeperDetail(context.Background(), probes, vault, []string{"A Goal"}, nil, "", "")
	if tier != "goal" || own == nil || !own.IsCannotTell() {
		t.Fatalf("got tier=%s own=%v, want goal cannot-tell", tier, own)
	}
}

func TestOwnerKeeperWrongBranchHandsToTopic(t *testing.T) {
	vault := ownerVault(t, map[string]string{
		"24 Goals/A Goal.md":   "---\nclaude_session_id: gm-1\n---\n",
		"23 Topics/A Topic.md": "---\nclaude_session_id: tm-1\n---\n## Goals\n\n- [[A Goal]]\n",
	})
	rows := map[string]string{"24 Goals/A Goal.md": "gm-1", "23 Topics/A Topic.md": "tm-1"}
	probes := ownerTestProbes(vault, map[string]string{"gm-1": "LIVE", "tm-1": "LIVE"},
		map[string][2]string{"A Goal|goal": {"WRONG-BRANCH", ""}, "A Topic|topic": {"OK", ""}}, rows)
	tier, own, _ := KeeperDetail(context.Background(), probes, vault, []string{"A Goal"}, nil, "", "")
	if tier != "topic" || own == nil || own.IsCannotTell() {
		t.Fatalf("got tier=%s own=%v, want topic owner", tier, own)
	}
}

func TestOwnerKeeperCannotTellReasonsAssignedToBucket(t *testing.T) {
	stops := map[string]bool{
		"loop-sleeping": true, "loop-invalid": true, "loop-unreadable": true,
		"page-unreadable": true, "topic-unreadable": true, "session-undecidable": true,
		"loop-unread": true, "page records no session": true,
	}
	if len(handsUpReasons) == 0 {
		t.Fatal("handsUpReasons is empty")
	}
	for _, reason := range handsUpReasons {
		if stops[reason] {
			t.Fatalf("reason %q is in both buckets", reason)
		}
	}
	for _, session := range []string{SessionVerdictLive, SessionVerdictAbsent, SessionVerdictNone} {
		for _, loop := range LoopStates {
			verdict, reason := VerdictOf(session, loop)
			if verdict != OwnershipCannotTell {
				continue
			}
			if !stops[reason] && !containsString(handsUpReasons, reason) {
				t.Fatalf("cannot-tell reason %q is in no bucket", reason)
			}
		}
	}
}

func TestOwnerKeeperUndecidableTopicManagerStopsWalk(t *testing.T) {
	vault := ownerVault(t, map[string]string{
		"24 Goals/A Goal.md":   "---\nclaude_session_id: gm-gone\n---\n",
		"23 Topics/A Topic.md": "---\nclaude_session_id: tm-1\n---\n## Goals\n\n- [[A Goal]]\n",
	})
	rows := map[string]string{"24 Goals/A Goal.md": "gm-gone", "23 Topics/A Topic.md": "tm-1"}
	probes := ownerTestProbes(vault, map[string]string{"tm-1": "UNKNOWN"},
		map[string][2]string{"A Goal|goal": {"OK", ""}, "A Topic|topic": {"OK", ""}}, rows)
	tier, own, _ := KeeperDetail(context.Background(), probes, vault, []string{"A Goal"}, nil, "", "")
	if tier != "topic" || own == nil || !own.IsCannotTell() {
		t.Fatalf("got tier=%s own=%v, want topic cannot-tell", tier, own)
	}
}

func TestOwnerCallerTaskBranchResolvesTaskPage(t *testing.T) {
	vault := ownerVault(t, map[string]string{
		"25 Tasks/A Task.md": "---\nclaude_session_id: caller-1\n---\n",
	})
	probes := ownerTestProbes(vault, nil, nil, map[string]string{"25 Tasks/A Task.md": "caller-1"})
	got := OfCaller(context.Background(), probes, "caller-1", vault, "A Task", "task", "")
	if got.Verdict != OwnershipOwner {
		t.Fatalf("verdict = %q, want owner", got.Verdict)
	}
}

func TestOwnerVaultRootAbsolutePathPassesThrough(t *testing.T) {
	if got := VaultRoot(context.Background(), "/tmp/v"); got != "/tmp/v" {
		t.Fatalf("got %q, want /tmp/v", got)
	}
}

func ownerWriteVaultConfig(t *testing.T, content string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "vaults.json")
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatalf("write vault config: %v", err)
	}
	t.Setenv("SUPERVISOR_VAULT_CONFIG", path)
}

func TestOwnerVaultRootNameMapsThroughConfig(t *testing.T) {
	ownerWriteVaultConfig(t, `[{"name":"private-personal","path":"/p"}]`)
	if got := VaultRoot(context.Background(), "private-personal"); got != "/p" {
		t.Fatalf("got %q, want /p", got)
	}
}

func TestOwnerVaultRootUnknownNameEmpty(t *testing.T) {
	ownerWriteVaultConfig(t, `[{"name":"private-personal","path":"/p"}]`)
	if got := VaultRoot(context.Background(), "nope"); got != "" {
		t.Fatalf("got %q, want empty", got)
	}
}

func TestOwnerVaultRootNameMatchesCaseInsensitively(t *testing.T) {
	ownerWriteVaultConfig(t, `[{"name":"private-personal","path":"/p"}]`)
	if got := VaultRoot(context.Background(), "Private-Personal"); got != "/p" {
		t.Fatalf("got %q, want /p", got)
	}
}

func TestOwnerVaultRootEmptyValueEmpty(t *testing.T) {
	if got := VaultRoot(context.Background(), ""); got != "" {
		t.Fatalf("got %q, want empty", got)
	}
}

func TestOwnerVaultRootUnreadableConfigMapsNothing(t *testing.T) {
	t.Setenv("SUPERVISOR_VAULT_CONFIG", filepath.Join(t.TempDir(), "missing.json"))
	if got := VaultRoot(context.Background(), "private-personal"); got != "" {
		t.Fatalf("got %q, want empty", got)
	}
}
