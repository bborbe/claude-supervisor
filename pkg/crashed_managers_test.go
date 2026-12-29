// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The crashed-managers decision: three conditions, each a way the card must NOT
// fire. The two probes are injected, so these tests exercise the decision, not the
// instruments.

func crashedWrite(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatalf("write: %v", err)
	}
}

func crashedStub(state, detail, verdict string) CrashedManagersProbes {
	return CrashedManagersProbes{
		CadenceState: func(context.Context, string, string) (string, string) { return state, detail },
		SessionState: func(context.Context, string) string { return verdict },
		Post:         func(context.Context, CrashedManagersRow) (string, error) { return "posted", nil },
	}
}

// crashedTestField reads one scalar from a fixture page's leading block. It is a
// TEST fixture reader, not the production path: the scan now asks the index, and
// these specs still describe their subjects as pages.
func crashedTestField(text, key string) string {
	for _, line := range strings.Split(text, "\n") {
		name, value, found := strings.Cut(line, ":")
		if found && strings.TrimSpace(name) == key {
			return strings.Trim(strings.TrimSpace(value), `"'`)
		}
	}
	return ""
}

// crashedTestRows turns the fixture pages under vault into the rows the scan reads,
// so a spec keeps describing its subjects as files while the production path asks
// the index.
func crashedTestRows(t *testing.T, vault string) *fakeVaultTaskRows {
	t.Helper()
	byKind := map[string]map[string][]VaultAPIRow{
		"goal":  {"test": {}},
		"topic": {"test": {}},
	}
	for _, kind := range []string{"goal", "topic"} {
		dir := filepath.Join(vault, CrashedGoalsDir)
		if kind == "topic" {
			dir = filepath.Join(vault, CrashedTopicsDir)
		}
		entries, err := os.ReadDir(dir)
		if err != nil {
			continue
		}
		for _, entry := range entries {
			if !strings.HasSuffix(entry.Name(), ".md") {
				continue
			}
			body, err := os.ReadFile(filepath.Join(dir, entry.Name()))
			if err != nil {
				continue
			}
			byKind[kind]["test"] = append(byKind[kind]["test"], VaultAPIRow{
				Title:     strings.TrimSuffix(entry.Name(), ".md"),
				Vault:     "test",
				Status:    crashedTestField(string(body), "status"),
				SessionID: crashedTestField(string(body), "claude_session_id"),
			})
		}
	}
	return &fakeVaultTaskRows{byKind: byKind}
}

// crashedTestLister resolves the fixture vault's path to the name the rows use.
func crashedTestLister(vault string) VaultLister {
	return &fakeVaults{vaults: []Vault{{Name: "test", Path: vault}}}
}

func crashedEval(t *testing.T, vault, branch, base, state, detail, verdict string) CrashedManagersRow {
	t.Helper()
	row, err := crashedEvaluate(
		context.Background(), crashedTestRows(t, vault), vault, "test", branch, base,
		crashedStub(state, detail, verdict),
	)
	if err != nil {
		t.Fatalf("evaluate: %v", err)
	}
	return row
}

func crashedVault(t *testing.T) string {
	t.Helper()
	vault := t.TempDir()
	if err := os.MkdirAll(filepath.Join(vault, CrashedGoalsDir), 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(vault, CrashedTopicsDir), 0o750); err != nil {
		t.Fatal(err)
	}
	return vault
}

func crashedKeptGoal(t *testing.T, vault, name, status, phase string) {
	t.Helper()
	crashedWrite(t, filepath.Join(vault, CrashedGoalsDir, name+".md"),
		"---\nclaude_session_id: aaaa1111-0000-0000-0000-000000000000\n"+
			"status: "+status+"\nphase: "+phase+"\n---\n\n# Impact\n")
}

func TestCrashedLiveLapsedInProgressGoalIsCarded(t *testing.T) {
	vault := crashedVault(t)
	crashedKeptGoal(t, vault, "Topicless Goal", "in_progress", "execution")
	row := crashedEval(t, vault, "goal", "topicless-goal", "STALE", "", "LIVE")
	if !row.Card {
		t.Fatalf("expected card, got reason %q", row.Reason)
	}
}

func TestCrashedLapsedGoalIsCarded(t *testing.T) {
	// LAPSED is a lapse (2026-12-08): the arm file is past the hard cap while the session's
	// transcript still moves, so the manager is alive but will never be re-armed. Before this
	// change evaluate() rejected every state but STALE, so a LAPSED manager raised nothing.
	vault := crashedVault(t)
	crashedKeptGoal(t, vault, "Lapsed Goal", "in_progress", "execution")
	row := crashedEval(t, vault, "goal", "lapsed-goal", "LAPSED", "", "LIVE")
	if !row.Card {
		t.Fatalf("LAPSED must card, got reason %q", row.Reason)
	}
	if row.State != "LAPSED" {
		t.Fatalf("expected state LAPSED, got %q", row.State)
	}
}

func TestCrashedGoalWithNoStatusIsNotCarded(t *testing.T) {
	vault := crashedVault(t)
	crashedWrite(t, filepath.Join(vault, CrashedGoalsDir, "Lonely Goal.md"),
		"---\nclaude_session_id: aaaa1111-0000-0000-0000-000000000000\n---\n")
	row := crashedEval(t, vault, "goal", "lonely-goal", "STALE", "", "LIVE")
	if row.Card || !strings.Contains(row.Reason, "status") {
		t.Fatalf("expected no card naming status, got card=%v reason=%q", row.Card, row.Reason)
	}
}

func TestCrashedNonInProgressGoalIsNotCarded(t *testing.T) {
	for _, tc := range []struct{ name, phase, status string }{
		{"Todo Goal", "todo", "todo"},
		{"Backlog Goal", "execution", "backlog"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			vault := crashedVault(t)
			crashedKeptGoal(t, vault, tc.name, tc.status, tc.phase)
			row := crashedEval(t, vault, "goal", baseSlug(tc.name), "STALE", "", "LIVE")
			if row.Card {
				t.Fatalf("expected no card, got reason %q", row.Reason)
			}
		})
	}
}

func TestCrashedAbsentSessionIsNotCarded(t *testing.T) {
	vault := crashedVault(t)
	crashedKeptGoal(t, vault, "Gone Goal", "in_progress", "execution")
	row := crashedEval(t, vault, "goal", "gone-goal", "STALE", "", "ABSENT")
	if row.Card {
		t.Fatalf("expected no card, got reason %q", row.Reason)
	}
}

func TestCrashedStoppedIsNotCarded(t *testing.T) {
	vault := crashedVault(t)
	crashedKeptGoal(t, vault, "Stopped Goal", "in_progress", "execution")
	row := crashedEval(t, vault, "goal", "stopped-goal", "STOPPED", "", "LIVE")
	if row.Card || !strings.Contains(row.Reason, "STOPPED") {
		t.Fatalf("expected no card naming STOPPED, got card=%v reason=%q", row.Card, row.Reason)
	}
}

func TestCrashedTopicManagerIsCarded(t *testing.T) {
	vault := crashedVault(t)
	crashedWrite(t, filepath.Join(vault, CrashedTopicsDir, "Lapsed Topic.md"),
		"---\nclaude_session_id: cccc3333-0000-0000-0000-000000000000\n---\n\n# Goals\n")
	row := crashedEval(t, vault, "topic", "lapsed-topic", "STALE", "age=100s", "LIVE")
	if !row.Card {
		t.Fatalf("expected card, got reason %q", row.Reason)
	}
	if row.Detail != "age=100s" {
		t.Fatalf("expected detail carried, got %q", row.Detail)
	}
}

func TestCrashedFinishedOrHeldTopicIsNotCarded(t *testing.T) {
	for status, card := range map[string]bool{
		"completed": false, "aborted": false, "hold": false, "in_progress": true,
	} {
		t.Run(status, func(t *testing.T) {
			vault := crashedVault(t)
			crashedWrite(t, filepath.Join(vault, CrashedTopicsDir, "Some Topic.md"),
				"---\nclaude_session_id: cccc3333-0000-0000-0000-000000000000\nstatus: "+status+"\n---\n")
			row := crashedEval(t, vault, "topic", "some-topic", "STALE", "", "LIVE")
			if row.Card != card {
				t.Fatalf("status %s: card = %v, want %v (reason %q)", status, row.Card, card, row.Reason)
			}
			if !card && !strings.Contains(row.Reason, status) {
				t.Fatalf("expected the reason to name %s, got %q", status, row.Reason)
			}
		})
	}
}

func TestCrashedUndecidableSessionIsNotCarded(t *testing.T) {
	vault := crashedVault(t)
	crashedWrite(t, filepath.Join(vault, CrashedTopicsDir, "Undecidable.md"),
		"---\nclaude_session_id: cccc3333-0000-0000-0000-000000000000\n---\n")
	row := crashedEval(t, vault, "topic", "undecidable", "STALE", "", "UNKNOWN")
	if row.Card || !strings.Contains(row.Reason, "UNKNOWN") {
		t.Fatalf("expected no card naming UNKNOWN, got card=%v reason=%q", row.Card, row.Reason)
	}
}

func TestCrashedPageWithoutSessionIDIsUnverifiable(t *testing.T) {
	vault := crashedVault(t)
	crashedWrite(t, filepath.Join(vault, CrashedTopicsDir, "No Sid.md"), "---\npage_type: topic\n---\n")
	row := crashedEval(t, vault, "topic", "no-sid", "STALE", "", "LIVE")
	if row.Card || !strings.Contains(row.Reason, "no session id") {
		t.Fatalf("expected no card naming no session id, got card=%v reason=%q", row.Card, row.Reason)
	}
}

func TestCrashedRetiredKeyResolvesToNothing(t *testing.T) {
	vault := crashedVault(t)
	crashedWrite(t, filepath.Join(vault, CrashedTopicsDir, "Legacy.md"),
		"---\nmanager_session_id: cccc3333-0000-0000-0000-000000000000\n---\n")
	row := crashedEval(t, vault, "topic", "legacy", "STALE", "", "LIVE")
	if row.Card {
		t.Fatalf("expected no card, got reason %q", row.Reason)
	}
}

func TestCrashedRecordWithNoPageIsAbandoned(t *testing.T) {
	vault := crashedVault(t)
	row := crashedEval(t, vault, "topic", "no-such-topic", "STALE", "", "LIVE")
	if row.Card || !strings.Contains(row.Reason, "abandoned record") {
		t.Fatalf("expected abandoned record, got card=%v reason=%q", row.Card, row.Reason)
	}
}

func TestCrashedFleetNeverCards(t *testing.T) {
	vault := crashedVault(t)
	row := crashedEval(t, vault, "fleet", "fleet-manager", "STALE", "", "LIVE")
	if row.Card {
		t.Fatalf("expected no card, got reason %q", row.Reason)
	}
}

func TestCrashedProbeFailureNeverCards(t *testing.T) {
	vault := crashedVault(t)
	crashedWrite(t, filepath.Join(vault, CrashedTopicsDir, "Unreadable.md"),
		"---\nclaude_session_id: cccc3333-0000-0000-0000-000000000000\n---\n")
	row := crashedEval(t, vault, "topic", "unreadable", CrashedProbeFailed, "", "LIVE")
	if row.Card || !strings.Contains(row.Reason, "probe could not answer") {
		t.Fatalf("expected no card, got card=%v reason=%q", row.Card, row.Reason)
	}
}

func TestCrashedSubjectsCountsLegacy(t *testing.T) {
	dir := t.TempDir()
	for _, name := range []string{"goal--a-goal.cadence", "topic--a-topic.cadence", "flat-legacy.cadence"} {
		crashedWrite(t, filepath.Join(dir, name), "900\n")
	}
	pairs, legacy, err := crashedSubjects(context.Background(), dir)
	if err != nil {
		t.Fatalf("subjects: %v", err)
	}
	if legacy != 1 {
		t.Fatalf("expected 1 legacy, got %d", legacy)
	}
	if len(pairs) != 2 || pairs[0] != (crashedPair{"goal", "a-goal"}) ||
		pairs[1] != (crashedPair{"topic", "a-topic"}) {
		t.Fatalf("unexpected pairs: %+v", pairs)
	}
}

func TestCrashedSubjectsRefusesUnreadableDir(t *testing.T) {
	if _, _, err := crashedSubjects(context.Background(), filepath.Join(t.TempDir(), "missing")); err == nil {
		t.Fatal("expected refusal for an unreadable dir")
	}
}

func TestCrashedDedupKeyCarriesBranch(t *testing.T) {
	goal := crashedDedupKey(CrashedManagersRow{Branch: "goal", Base: "shared-name"})
	topic := crashedDedupKey(CrashedManagersRow{Branch: "topic", Base: "shared-name"})
	if goal == topic {
		t.Fatalf("goal and topic dedup keys collide: %q", goal)
	}
	if !strings.Contains(goal, "goal--shared-name") || !strings.Contains(topic, "topic--shared-name") {
		t.Fatalf("dedup keys missing branch--base: %q %q", goal, topic)
	}
}

func TestCrashedPayloadCarriesDetail(t *testing.T) {
	payload := crashedPayload(CrashedManagersRow{
		Branch: "goal", Base: "lonely-goal", Subject: "Lonely Goal",
		Session: "aaaa1111-0000-0000-0000-000000000000",
		Detail:  "age=78742s limit=4648s period=4468s(observed)",
	})
	if !strings.Contains(payload, "age=78742s") || !strings.Contains(payload, "limit=4648s") {
		t.Fatalf("payload missing detail: %q", payload)
	}
}

func TestCrashedSessionVerdictsMap(t *testing.T) {
	for code, want := range map[int]string{0: "LIVE", 1: "ABSENT", 2: "UNKNOWN", 3: "AMBIGUOUS", 4: "MALFORMED"} {
		if got := crashedSessionVerdicts[code]; got != want {
			t.Fatalf("exit %d: got %q want %q", code, got, want)
		}
	}
	if _, ok := crashedSessionVerdicts[99]; ok {
		t.Fatal("an undocumented exit code must not map")
	}
}

func TestCrashedPostModePostsOneCardPerSubjectWithDistinctKeys(t *testing.T) {
	vault := crashedVault(t)
	stateDir := t.TempDir()
	for _, base := range []string{"lonely-topic", "other-crash"} {
		crashedWrite(t, filepath.Join(stateDir, "topic--"+base+".cadence"), "900\n")
		name := strings.ReplaceAll(base, "-", " ")
		crashedWrite(t, filepath.Join(vault, CrashedTopicsDir, name+".md"),
			"---\nclaude_session_id: cccc3333-0000-0000-0000-000000000000\n---\n")
	}
	var keys []string
	probes := crashedStub("STALE", "", "LIVE")
	probes.Post = func(_ context.Context, row CrashedManagersRow) (string, error) {
		keys = append(keys, crashedDedupKey(row))
		return "posted", nil
	}
	var out, errOut bytes.Buffer
	code := RunCrashedManagers(context.Background(), CrashedManagersConfig{
		Vault: vault, StateDir: stateDir, Post: true, Probes: probes,
		Rows: crashedTestRows(t, vault), Vaults: crashedTestLister(vault),
	}, &out, &errOut)
	if code != 0 {
		t.Fatalf("exit %d, stderr=%q", code, errOut.String())
	}
	if len(keys) != 2 || keys[0] == keys[1] {
		t.Fatalf("expected two distinct keys, got %v", keys)
	}
	if !strings.Contains(out.String(), "2 card(s)") {
		t.Fatalf("summary missing card count: %q", out.String())
	}
}

func TestCrashedRefusedPostExitsTwo(t *testing.T) {
	vault := crashedVault(t)
	stateDir := t.TempDir()
	crashedWrite(t, filepath.Join(stateDir, "topic--lonely-topic.cadence"), "900\n")
	crashedWrite(t, filepath.Join(vault, CrashedTopicsDir, "Lonely Topic.md"),
		"---\nclaude_session_id: cccc3333-0000-0000-0000-000000000000\n---\n")
	probes := crashedStub("STALE", "", "LIVE")
	probes.Post = func(context.Context, CrashedManagersRow) (string, error) {
		return "", os.ErrPermission
	}
	var out, errOut bytes.Buffer
	code := RunCrashedManagers(context.Background(), CrashedManagersConfig{
		Vault: vault, StateDir: stateDir, Post: true, Probes: probes,
		Rows: crashedTestRows(t, vault), Vaults: crashedTestLister(vault),
	}, &out, &errOut)
	if code != 2 {
		t.Fatalf("expected exit 2, got %d", code)
	}
	if !strings.Contains(errOut.String(), "REFUSED") {
		t.Fatalf("expected REFUSED, got %q", errOut.String())
	}
	if strings.Contains(out.String(), "crashed-managers:") {
		t.Fatalf("a refused round must print no summary: %q", out.String())
	}
}

func TestCrashedBareInvocationIsDryRun(t *testing.T) {
	vault := crashedVault(t)
	stateDir := t.TempDir()
	crashedWrite(t, filepath.Join(stateDir, "topic--lonely-topic.cadence"), "900\n")
	crashedWrite(t, filepath.Join(vault, CrashedTopicsDir, "Lonely Topic.md"),
		"---\nclaude_session_id: cccc3333-0000-0000-0000-000000000000\n---\n")
	posted := 0
	probes := crashedStub("STALE", "", "LIVE")
	probes.Post = func(context.Context, CrashedManagersRow) (string, error) {
		posted++
		return "posted", nil
	}
	var out, errOut bytes.Buffer
	code := RunCrashedManagers(context.Background(), CrashedManagersConfig{
		Vault: vault, StateDir: stateDir, Post: false, Probes: probes,
		Rows: crashedTestRows(t, vault), Vaults: crashedTestLister(vault),
	}, &out, &errOut)
	if code != 0 || posted != 0 {
		t.Fatalf("a dry run posted a card (code=%d posted=%d)", code, posted)
	}
	var decoded crashedJSONOutput
	if err := json.Unmarshal(out.Bytes(), &decoded); err != nil {
		t.Fatalf("decode: %v (%q)", err, out.String())
	}
	if decoded.Cards != 1 {
		t.Fatalf("expected 1 card in json, got %d", decoded.Cards)
	}
}

func TestCrashedUnreadableStateDirExitsTwo(t *testing.T) {
	vault := crashedVault(t)
	var out, errOut bytes.Buffer
	code := RunCrashedManagers(context.Background(), CrashedManagersConfig{
		Vault: vault, StateDir: filepath.Join(t.TempDir(), "gone"), Post: false,
		Rows: crashedTestRows(t, vault), Vaults: crashedTestLister(vault),
	}, &out, &errOut)
	if code != 2 || !strings.Contains(errOut.String(), "REFUSED") {
		t.Fatalf("expected exit 2 REFUSED, got code=%d stderr=%q", code, errOut.String())
	}
	if strings.Contains(out.String(), "crashed-managers:") || strings.Contains(out.String(), `"cards"`) {
		t.Fatalf("a refused run must not read as a clean fleet: %q", out.String())
	}
}

// TestCrashedRowsDefaultIsNotNil pins the wiring the production caller relies on:
// main_crashed_managers.go passes no Rows, so a nil default reaches every subject
// lookup and refuses every run — the command would silently never card anything.
func TestCrashedRowsDefaultIsNotNil(t *testing.T) {
	if crashedRowsOrDefault(nil) == nil {
		t.Fatal("a nil Rows must default to the vault-api client")
	}
	explicit := &fakeVaultTaskRows{}
	if got := crashedRowsOrDefault(explicit); got != explicit {
		t.Fatal("an explicit Rows must be used as given")
	}
}

// TestCrashedRowCacheListsOncePerKind pins the fan-out fix: a scan over N records
// asks the index for the same vault N times without the memo.
func TestCrashedRowCacheListsOncePerKind(t *testing.T) {
	inner := &fakeVaultTaskRows{byKind: map[string]map[string][]VaultAPIRow{
		"goal":  {"test": {{Title: "A Goal", Vault: "test"}}},
		"topic": {"test": {{Title: "A Topic", Vault: "test"}}},
	}}
	cache := newCrashedRowCache(inner)
	for i := 0; i < 3; i++ {
		if _, err := cache.ListVault(context.Background(), "goal", "test"); err != nil {
			t.Fatalf("list: %v", err)
		}
		if _, err := cache.ListVault(context.Background(), "topic", "test"); err != nil {
			t.Fatalf("list: %v", err)
		}
	}
	if len(inner.calls) != 2 {
		t.Fatalf("expected one list per kind, got %d: %v", len(inner.calls), inner.calls)
	}
}
