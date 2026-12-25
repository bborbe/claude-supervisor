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
	"time"

	"github.com/bborbe/claude-supervisor/pkg"
)

func writeFixtureFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func writeFixtureDir(t *testing.T, path string) {
	t.Helper()
	if err := os.MkdirAll(path, 0o755); err != nil {
		t.Fatal(err)
	}
}

type storeStamp struct {
	RecordedAt string `json:"recorded_at"`
	Digest     string `json:"digest"`
}

func readStoreStamp(t *testing.T, stateDir string) storeStamp {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(stateDir, "goal-one.json"))
	if err != nil {
		t.Fatal(err)
	}
	var parsed storeStamp
	if err := json.Unmarshal(data, &parsed); err != nil {
		t.Fatal(err)
	}
	return parsed
}

func runSaveAt(t *testing.T, vault, stateDir string, tick time.Time, wantExit int) storeStamp {
	t.Helper()
	payload := filepath.Join(stateDir, "goal-one.table")
	if err := os.Chtimes(payload, tick, tick); err != nil {
		t.Fatal(err)
	}
	var stdout, stderr bytes.Buffer
	code := Run(context.Background(),
		[]string{"--vault", vault, "--subject", "Goal One", "--save"},
		strings.NewReader(""), &stdout, &stderr)
	if code != wantExit {
		t.Fatalf("save at %s: exit = %d, want %d; stdout=%q stderr=%q",
			tick.Format(time.RFC3339), code, wantExit, stdout.String(), stderr.String())
	}
	return readStoreStamp(t, stateDir)
}

// TestNoChangeSaveAdvancesRecordedAt is the regression test for a no-change
// `--save` leaving the store's recorded_at at the prior tick: clause (0)(b) of
// agents/goal-drive.md compares a handed recorded_at with the store's own, so a
// stale stamp holds a correct row on a mismatch.
func TestNoChangeSaveAdvancesRecordedAt(t *testing.T) {
	root := t.TempDir()
	vault := filepath.Join(root, "vault")
	stateDir := filepath.Join(root, "state")
	writeFixtureDir(t, filepath.Join(vault, "24 Goals"))
	writeFixtureDir(t, filepath.Join(vault, "25 Tasks"))
	writeFixtureDir(t, stateDir)
	writeFixtureFile(t, filepath.Join(vault, "24 Goals", "Goal One.md"), "---\npage_type: goal\n---\n\n## Tasks\n\n- [[Alpha Task]]\n")
	writeFixtureFile(t, filepath.Join(vault, "25 Tasks", "Alpha Task.md"), "---\nstatus: next\nphase: planning\ngoals:\n    - '[[Goal One]]'\n---\n\n# Tasks\n\n- [ ] one\n")
	writeFixtureFile(t, filepath.Join(vault, "25 Tasks", "Beta Task.md"), "---\nstatus: completed\nphase: execution\ngoals:\n    - '[[Goal One]]'\n---\n\n# Tasks\n\n- [ ] one\n")
	writeFixtureFile(t, filepath.Join(stateDir, "goal-one.table"), "│ Alpha Task │ next │ planning │\n")

	t.Setenv("MANAGER_PREDISPATCH_STATE_DIR", stateDir)
	t.Setenv("SWEEP_GATE_BASE", filepath.Join(root, "sweep-gate-loop"))
	wireVaultAPI(t, &staticVaultAPI{
		rows: map[string][]pkg.VaultAPIRow{
			"goal": {{ID: "Goal One", Title: "Goal One", Path: "24 Goals/Goal One.md"}},
			"task": {
				{ID: "Alpha Task", Title: "Alpha Task", Path: "25 Tasks/Alpha Task.md", Status: "next", Phase: "planning", Goals: []string{"[[Goal One]]"}},
				{ID: "Beta Task", Title: "Beta Task", Path: "25 Tasks/Beta Task.md", Status: "completed", Phase: "execution", Goals: []string{"[[Goal One]]"}},
			},
		},
		pages: map[string]pkg.VaultAPIPage{
			"Alpha Task": {Body: "# Tasks\n- [ ] one\n"},
			"Beta Task":  {Body: "# Tasks\n- [ ] one\n"},
		},
	})

	firstTick := time.Date(2026, 12, 25, 10, 0, 0, 0, time.UTC)
	secondTick := time.Date(2026, 12, 25, 10, 15, 0, 0, time.UTC)
	first := runSaveAt(t, vault, stateDir, firstTick, exitChange)
	second := runSaveAt(t, vault, stateDir, secondTick, exitNoChange)

	if first.Digest != second.Digest {
		t.Fatalf("digest moved across an unchanged subject: %q vs %q", first.Digest, second.Digest)
	}
	firstAt, err := time.Parse(time.RFC3339, first.RecordedAt)
	if err != nil {
		t.Fatalf("first recorded_at %q: %v", first.RecordedAt, err)
	}
	secondAt, err := time.Parse(time.RFC3339, second.RecordedAt)
	if err != nil {
		t.Fatalf("second recorded_at %q: %v", second.RecordedAt, err)
	}
	if !firstAt.Equal(firstTick) {
		t.Fatalf("first recorded_at = %s, want %s", first.RecordedAt, firstTick.Format(time.RFC3339))
	}
	if !secondAt.Equal(secondTick) {
		t.Fatalf("no-change save left recorded_at at %s, want the second tick %s",
			second.RecordedAt, secondTick.Format(time.RFC3339))
	}
}
