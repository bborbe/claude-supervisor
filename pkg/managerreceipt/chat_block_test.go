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
	"strings"
	"testing"
	"time"
)

const chatBlockTestRound = "1700000000.000000"

func chatBlockTestScreen() string {
	return "Fleet round " + chatBlockTestRound +
		" · render: /tmp/handback/" + chatBlockTestRound + ".render\n" +
		"changed: (none)\n" +
		"done: sent 0\n" +
		"operator: (none)\n" +
		"debt: none\n"
}

// chatBlockTestEnv points every manager-receipt directory at a fresh temp root.
func chatBlockTestEnv(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	for key, value := range map[string]string{
		"MANAGER_RECEIPT_STATE_DIR":     filepath.Join(root, "state"),
		"MANAGER_HANDBACK_STATE_DIR":    filepath.Join(root, "handback"),
		"MANAGER_LIVENESS_STATE_DIR":    filepath.Join(root, "liveness"),
		"MANAGER_PREDISPATCH_STATE_DIR": filepath.Join(root, "predispatch"),
		"MANAGER_RECEIPT_PROJECTS_ROOT": filepath.Join(root, "projects"),
		"SUPERVISOR_SESSIONS_DIR":       filepath.Join(root, "sessions"),
		"CLAUDE_WRAPPER_BIN":            filepath.Join(root, "no-such-wrapper"),
		"CLAUDE_CODE_SESSION_ID":        "",
	} {
		t.Setenv(key, value)
	}
	return root
}

// chatBlockTestTranscript writes one transcript record per text block.
func chatBlockTestTranscript(t *testing.T, root, session string, texts []string) {
	t.Helper()
	dir := filepath.Join(root, "projects", "-tmp-project")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	var lines []string
	for i, text := range texts {
		record := map[string]any{
			"type": "assistant",
			"message": map[string]any{
				"content": []any{map[string]any{"type": "text", "text": text}},
			},
		}
		body, err := json.Marshal(record)
		if err != nil {
			t.Fatal(err)
		}
		lines = append(lines, string(body))
		if i == 0 {
			// a user record between blocks must be ignored
			user, _ := json.Marshal(map[string]any{
				"type":    "user",
				"message": map[string]any{"content": "Fleet round " + chatBlockTestRound},
			})
			lines = append(lines, string(user))
		}
	}
	path := filepath.Join(dir, session+".jsonl")
	if err := os.WriteFile(path, []byte(strings.Join(lines, "\n")+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
}

func chatBlockTestScreenFile(t *testing.T, root string) string {
	t.Helper()
	dir := filepath.Join(root, "handback")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, chatBlockTestRound+".screen")
	if err := os.WriteFile(path, []byte(chatBlockTestScreen()), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func chatBlockTestRunner(root string) *Runner {
	out := &bytes.Buffer{}
	errOut := &bytes.Buffer{}
	r := NewRunner(out, errOut)
	r.cfg = ConfigFromEnv(os.LookupEnv)
	return r
}

func TestChatBlockDebtMatches(t *testing.T) {
	root := chatBlockTestEnv(t)
	chatBlockTestScreenFile(t, root)
	chatBlockTestTranscript(t, root, "sess-1", []string{chatBlockTestScreen()})
	r := chatBlockTestRunner(root)
	d := map[string]any{"previous_round_started_at": 1700000000.0}
	if got := r.chatBlockDebt("sess-1", d); got != "" {
		t.Fatalf("matching chat block reported a debt: %q", got)
	}
}

func TestChatBlockDebtReportsSummaryInsteadOfScreen(t *testing.T) {
	root := chatBlockTestEnv(t)
	screenPath := chatBlockTestScreenFile(t, root)
	summary := "Fleet round `" + chatBlockTestRound + "` done — render: `" + screenPath + "`\n\n- Receipt: ok"
	chatBlockTestTranscript(t, root, "sess-1", []string{summary})
	r := chatBlockTestRunner(root)
	d := map[string]any{"previous_round_started_at": 1700000000.0}
	got := r.chatBlockDebt("sess-1", d)
	if got == "" {
		t.Fatal("summary chat block reported no debt")
	}
	for _, want := range []string{
		"debt: chat-block",
		"round " + chatBlockTestRound,
		"no assistant text block starts with the screen's first line",
		"print " + screenPath + " verbatim",
		"re-read the step file after a compaction or a changed plugin version",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("debt line %q lacks %q", got, want)
		}
	}
}

func TestChatBlockDebtReportsDifferentBlock(t *testing.T) {
	root := chatBlockTestEnv(t)
	chatBlockTestScreenFile(t, root)
	different := chatBlockTestScreen() + "extra line\n"
	chatBlockTestTranscript(t, root, "sess-1", []string{different})
	r := chatBlockTestRunner(root)
	d := map[string]any{"previous_round_started_at": 1700000000.0}
	got := r.chatBlockDebt("sess-1", d)
	if !strings.Contains(got, "the printed block differs from the screen") {
		t.Fatalf("different block not reported: %q", got)
	}
}

func TestChatBlockDebtUsesLastMatchingBlock(t *testing.T) {
	root := chatBlockTestEnv(t)
	chatBlockTestScreenFile(t, root)
	summary := "Fleet round `" + chatBlockTestRound + "` done — render: x"
	chatBlockTestTranscript(t, root, "sess-1", []string{summary, chatBlockTestScreen()})
	r := chatBlockTestRunner(root)
	d := map[string]any{"previous_round_started_at": 1700000000.0}
	if got := r.chatBlockDebt("sess-1", d); got != "" {
		t.Fatalf("last matching block still reported a debt: %q", got)
	}
}

func TestChatBlockDebtNoInputsIsSilent(t *testing.T) {
	root := chatBlockTestEnv(t)
	r := chatBlockTestRunner(root)
	d := map[string]any{"previous_round_started_at": 1700000000.0}
	if got := r.chatBlockDebt("sess-1", d); got != "" {
		t.Fatalf("missing screen reported a debt: %q", got)
	}
	chatBlockTestScreenFile(t, root)
	if got := r.chatBlockDebt("sess-1", d); got != "" {
		t.Fatalf("missing transcript reported a debt: %q", got)
	}
	chatBlockTestTranscript(t, root, "sess-1", []string{"Fleet round `x` done"})
	if got := r.chatBlockDebt("sess-1", map[string]any{}); got != "" {
		t.Fatalf("no previous round reported a debt: %q", got)
	}
}

func TestDebtPrintsChatBlockReportOnExitZero(t *testing.T) {
	root := chatBlockTestEnv(t)
	chatBlockTestScreenFile(t, root)
	summary := "Fleet round `" + chatBlockTestRound + "` done — render: x"
	chatBlockTestTranscript(t, root, "sess-1", []string{summary})

	now := time.Unix(1760000000, 0)
	r := NewRunner(&bytes.Buffer{}, &bytes.Buffer{})
	out := &bytes.Buffer{}
	r.Out = out
	r.cfg = ConfigFromEnv(os.LookupEnv)
	r.now = func() time.Time { return now }

	// a lapsed receipt with an open debt: `debt()` reads the file and judges the report from
	// the receipt, so no artifact has to be produced for this test.
	receipt := map[string]any{
		"topic":                     "Fleet Manager",
		"round_started_at":          1759990000.0,
		"previous_round_started_at": 1700000000.0,
		"previous_round_ended_at":   1700001000.0,
		"fields":                    map[string]any{},
	}
	body, err := json.Marshal(receipt)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(r.cfg.StateDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(r.cfg.StateDir, "fleet--fleet-manager.json"), body, 0o600); err != nil {
		t.Fatal(err)
	}

	code, err := r.debt(context.Background(), "Fleet Manager", "fleet", nil, "sess-1")
	if err != nil {
		t.Fatal(err)
	}
	if code != 0 {
		t.Fatalf("debt exit = %d, want 0 (the chat-block report must not gate)", code)
	}
	if !strings.Contains(out.String(), "debt: chat-block") {
		t.Fatalf("debt output lacks the chat-block report: %q", out.String())
	}

	// --only scopes the printed lines; the chat-block report is not one of the scoped steps.
	out.Reset()
	code, err = r.debt(context.Background(), "Fleet Manager", "fleet", []string{"re-arm"}, "sess-1")
	if err != nil {
		t.Fatal(err)
	}
	if code != 0 {
		t.Fatalf("scoped debt exit = %d, want 0", code)
	}
	if strings.Contains(out.String(), "debt: chat-block") {
		t.Fatalf("scoped --only printed the chat-block report: %q", out.String())
	}
}
