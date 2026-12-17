// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package managerpredispatch

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestSessionIDSetReadsPrimaryAndMetrics(t *testing.T) {
	fm := "status: in_progress\nclaude_session_id: 'primary-id'\n" +
		"metrics_sessions:\n    - session_id: first\n      started_at: 2026-10-01\n" +
		"    - session_id: \"primary-id\"\n    - session_id: second\n"
	got := sessionIDSet(fm)
	want := []string{"primary-id", "first", "second"}
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("sessionIDSet = %v, want %v", got, want)
	}
}

func TestResolveTrackedAdmitsGoalMembersAndDirectTasks(t *testing.T) {
	vault := t.TempDir()
	tasksDir := filepath.Join(vault, "25 Tasks")
	if err := os.MkdirAll(tasksDir, 0o750); err != nil {
		t.Fatal(err)
	}
	write := func(name, content string) {
		if err := os.WriteFile(filepath.Join(tasksDir, name), []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write("Alpha Task.md", "---\nstatus: next\nphase: planning\ngoals:\n    - '[[Goal One]]'\n---\n# Tasks\n- [ ] one\n")
	write("Beta Task.md", "---\nstatus: in_progress\nphase: execution\ngoals:\n    - Goal One\n---\n# Tasks\n- [x] done\n")
	write("Gamma Task.md", "---\nstatus: next\nphase: planning\ngoals:\n    - '[[Other Goal]]'\n---\n# Tasks\n- [ ] no\n")
	write("Delta Task.md", "---\nstatus: completed\nphase: execution\n---\n# Tasks\n- [x] done\n")

	tracked, matched, err := resolveTrackedByMember(vault, []string{"Goal One", "Delta Task"})
	if err != nil {
		t.Fatal(err)
	}
	names := []string{}
	for _, item := range tracked {
		names = append(names, item.Name)
	}
	if strings.Join(names, ",") != "Alpha Task,Beta Task,Delta Task" {
		t.Fatalf("tracked = %v", names)
	}
	if strings.Join(matched, ",") != "Delta Task,Goal One" {
		t.Fatalf("matched = %v", matched)
	}
	if tracked[0].Status != "next" || tracked[0].Phase != "planning" {
		t.Fatalf("alpha = %+v", tracked[0])
	}
	if tracked[0].Met != "0/1" || tracked[1].Met != "1/1" {
		t.Fatalf("met = %q %q", tracked[0].Met, tracked[1].Met)
	}
	if len(tracked[0].Sessions) != 0 || len(tracked[0].Goals) != 1 || tracked[0].Goals[0] != "Goal One" {
		t.Fatalf("alpha fields = %+v", tracked[0])
	}
}

func TestBlockedByVerdictResolvesEveryEntry(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "Done.md"), []byte("---\nstatus: completed\n---\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "Open.md"), []byte("---\nstatus: in_progress\n---\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	index := taskIndex(dir)
	fm := "blocked_by:\n    - '[[Done]]'\n    - '[[Open]]'\n    - '[[Missing]]'\n"
	verdict := blockedByVerdict(ctx, fm, dir, index)
	if !verdict.Blocked || len(verdict.Entries) != 3 || len(verdict.Unmet) != 2 {
		t.Fatalf("verdict = %+v", verdict)
	}
	if strings.Join(verdict.Unmet, ",") != "Open,Missing" {
		t.Fatalf("unmet = %v", verdict.Unmet)
	}
	unparsed := blockedByVerdict(ctx, "blocked_by:\n    - Plain Name\n", dir, index)
	if !unparsed.Blocked || len(unparsed.Unmet) != 1 || unparsed.Unmet[0] != unparsedBlocker {
		t.Fatalf("unparsed = %+v", unparsed)
	}
	ready := blockedByVerdict(ctx, "blocked_by:\n    - '[[Done]]'\n", dir, index)
	if ready.Blocked || len(ready.Unmet) != 0 {
		t.Fatalf("ready = %+v", ready)
	}
}

func TestPayloadAndTrackedPathsUseStateDir(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("MANAGER_PREDISPATCH_STATE_DIR", dir)
	env := newGateEnv(context.Background())
	if got, want := env.payloadPath("Goal One"), filepath.Join(dir, "goal-one.table"); got != want {
		t.Fatalf("payloadPath = %q, want %q", got, want)
	}
	if got, want := env.trackedPath("Goal One"), filepath.Join(dir, "goal-one.tracked.txt"); got != want {
		t.Fatalf("trackedPath = %q, want %q", got, want)
	}
}

func TestAPIModeAnswersModuleFunctions(t *testing.T) {
	dir := t.TempDir()
	stateDir := filepath.Join(dir, "state")
	row := filepath.Join(dir, "row.md")
	if err := os.WriteFile(row, []byte("---\nstatus: next\nmode: interactive\n---\nbody\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	requests := []map[string]any{
		{"op": "session_id_set", "fm": "claude_session_id: 'a'\nmetrics_sessions:\n    - session_id: b\n"},
		{"op": "split_frontmatter", "text": "---\nstatus: next\n---\nbody"},
		{"op": "fm_scalar", "fm": "status: next\nphase: planning\n", "key": "phase"},
		{"op": "content_key", "path": row},
		{"op": "content_key_constants"},
		{"op": "payload_path", "subject": "Goal One", "state_dir": stateDir},
		{"op": "tracked_path", "subject": "Goal One", "state_dir": stateDir},
	}
	var stdin strings.Builder
	for _, request := range requests {
		encoded, err := json.Marshal(request)
		if err != nil {
			t.Fatal(err)
		}
		stdin.Write(encoded)
		stdin.WriteByte('\n')
	}
	var stdout, stderr bytes.Buffer
	code := Run(context.Background(), []string{"--api"}, strings.NewReader(stdin.String()), &stdout, &stderr)
	if code != 0 {
		t.Fatalf("exit = %d, stderr = %s", code, stderr.String())
	}
	lines := strings.Split(strings.TrimSpace(stdout.String()), "\n")
	if len(lines) != len(requests) {
		t.Fatalf("got %d responses, want %d: %s", len(lines), len(requests), stdout.String())
	}
	var ids struct {
		IDs []string `json:"ids"`
	}
	if err := json.Unmarshal([]byte(lines[0]), &ids); err != nil || strings.Join(ids.IDs, ",") != "a,b" {
		t.Fatalf("session_id_set = %s (%v)", lines[0], err)
	}
	var fm struct {
		FM string `json:"fm"`
		OK bool   `json:"ok"`
	}
	if err := json.Unmarshal([]byte(lines[1]), &fm); err != nil || !fm.OK || fm.FM != "status: next" {
		t.Fatalf("split_frontmatter = %s (%v)", lines[1], err)
	}
	var scalar struct {
		Value string `json:"value"`
	}
	if err := json.Unmarshal([]byte(lines[2]), &scalar); err != nil || scalar.Value != "planning" {
		t.Fatalf("fm_scalar = %s (%v)", lines[2], err)
	}
	var key struct {
		Key string `json:"key"`
	}
	if err := json.Unmarshal([]byte(lines[3]), &key); err != nil || len(key.Key) != 16 {
		t.Fatalf("content_key = %s (%v)", lines[3], err)
	}
	var constants struct {
		Excluded []string `json:"excluded"`
		Hex      int      `json:"hex"`
	}
	if err := json.Unmarshal([]byte(lines[4]), &constants); err != nil ||
		strings.Join(constants.Excluded, ",") != "mode,last_auto_resume,claude_session_id,metrics_sessions" ||
		constants.Hex != 16 {
		t.Fatalf("content_key_constants = %s (%v)", lines[4], err)
	}
	var path struct {
		Path string `json:"path"`
	}
	if err := json.Unmarshal([]byte(lines[5]), &path); err != nil || path.Path != filepath.Join(stateDir, "goal-one.table") {
		t.Fatalf("payload_path = %s (%v)", lines[5], err)
	}
	if err := json.Unmarshal([]byte(lines[6]), &path); err != nil || path.Path != filepath.Join(stateDir, "goal-one.tracked.txt") {
		t.Fatalf("tracked_path = %s (%v)", lines[6], err)
	}
}
