// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package approvednotstarted

import (
	"os"
	"path/filepath"
	"testing"
)

// A claim leaves the task's `assignee` alone, so the cohort read must take ownership
// from the claim ledger: the same `bborbe` row counts differently by its claim alone.
func TestCohortReadTakesOwnershipFromTheClaimNotTheAssignee(t *testing.T) {
	cohortPath := filepath.Join(t.TempDir(), "cohort.json")
	cohort := `[{"task_identifier":"id-1","name":"Some Task"}]`
	if err := os.WriteFile(cohortPath, []byte(cohort), 0o600); err != nil {
		t.Fatal(err)
	}
	identifier, assignee := "id-1", "bborbe"
	for _, test := range []struct {
		name  string
		claim any
		want  cohortResult
	}{
		{
			name:  "claimed and started",
			claim: map[string]any{"manager": "Goal Manager", "worker_session_id": "aaaa-1111"},
			want:  cohortResult{Cohort: 1, Moved: 1},
		},
		{
			name:  "claimed, not started",
			claim: map[string]any{"manager": "Goal Manager", "worker_session_id": nil},
			want:  cohortResult{Cohort: 1, ClaimedNotStarted: 1},
		},
		{
			name:  "never claimed",
			claim: nil,
			want:  cohortResult{Cohort: 1, Remaining: 1},
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			rows := []Row{{
				Name:           "Some Task",
				TaskIdentifier: &identifier,
				Assignee:       &assignee,
				Claim:          test.claim,
			}}
			got, problem := cohortRead(rows, cohortPath, map[string]any{}, true, nil)
			if problem != "" {
				t.Fatal(problem)
			}
			if got != test.want {
				t.Fatalf("got %+v, want %+v", got, test.want)
			}
		})
	}
}
