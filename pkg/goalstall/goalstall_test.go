// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package goalstall_test

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"

	"github.com/bborbe/claude-supervisor/pkg/goalstall"
)

func TestGoalStall(t *testing.T) {
	gomega.RegisterFailHandler(ginkgo.Fail)
	ginkgo.RunSpecs(t, "goal-stall suite")
}

const goalPageFixture = `---
page_type: goal
status: in_progress
---

# Impact

Intent sentence: a stalled goal is adjudicated instead of grinding.

# Success Criteria

- [ ] **SC1 — the detector records a digest.** Outcome: recorded so that it can be read.
- [x] **SC2 — closed box.** Outcome: already met.
- [ ] **SC3 — second open box.** Outcome: still open.

# Definition of Done

- [ ] DoD1: merged and released.
`

const rowsFixture = "SC1 — the detector records a digest. | task | measured(progress 2026-12-20: digest abc) | —\n" +
	"SC3 — second open box. | task | asserted | —\n" +
	"DoD1: merged and released. | task | none | create\n"

type runResult struct {
	exit   int
	stdout string
	stderr string
}

func runGoalStall(argv ...string) runResult {
	var out, errOut bytes.Buffer
	exit := goalstall.Run(context.Background(), argv, &out, &errOut)
	return runResult{exit: exit, stdout: out.String(), stderr: errOut.String()}
}

func writeFixture(dir, name, body string) string {
	path := filepath.Join(dir, name)
	gomega.Expect(os.WriteFile(path, []byte(body), 0o600)).To(gomega.Succeed())
	return path
}

type verdictJSON struct {
	Goal      string `json:"goal"`
	Trigger   bool   `json:"trigger"`
	Reason    string `json:"reason"`
	Unchanged int    `json:"unchanged"`
	Threshold int    `json:"threshold"`
	Digest    string `json:"digest"`
	Round     string `json:"round"`
	Criteria  []struct {
		ID     string `json:"id"`
		Label  string `json:"label"`
		Rating string `json:"rating"`
		Value  string `json:"value"`
	} `json:"criteria"`
	ProbeInvalid []struct {
		ID    string `json:"id"`
		Error string `json:"error"`
	} `json:"probe_invalid"`
}

func decodeVerdict(stdout string) verdictJSON {
	var verdict verdictJSON
	gomega.Expect(json.Unmarshal([]byte(stdout), &verdict)).To(gomega.Succeed(), stdout)
	return verdict
}

var _ = ginkgo.Describe("goal-stall record mode", func() {
	ginkgo.It("triggers on three identical readings with the goal and the unchanged count", func() {
		dir := ginkgo.GinkgoT().TempDir()
		goalFile := writeFixture(dir, "goal.md", goalPageFixture)
		rows := writeFixture(dir, "rows.txt", rowsFixture)
		stateDir := filepath.Join(dir, "state")
		var result runResult
		for _, round := range []string{"r1", "r2", "r3"} {
			result = runGoalStall("--goal-file", goalFile, "--coverage", rows,
				"--subject", "Stalled Goal", "--round", round, "--state-dir", stateDir, "--json")
		}
		gomega.Expect(result.exit).To(gomega.Equal(goalstall.ExitTrigger), result.stderr)
		verdict := decodeVerdict(result.stdout)
		gomega.Expect(verdict.Goal).To(gomega.Equal("Stalled Goal"))
		gomega.Expect(verdict.Trigger).To(gomega.BeTrue())
		gomega.Expect(verdict.Reason).To(gomega.Equal("unchanged"))
		gomega.Expect(verdict.Unchanged).To(gomega.Equal(3))
		gomega.Expect(verdict.Threshold).To(gomega.Equal(3))
		gomega.Expect(verdict.Criteria).To(gomega.HaveLen(3))
	})

	ginkgo.It("does not trigger when the last reading differs", func() {
		dir := ginkgo.GinkgoT().TempDir()
		goalFile := writeFixture(dir, "goal.md", goalPageFixture)
		rows := writeFixture(dir, "rows.txt", rowsFixture)
		changed := writeFixture(dir, "changed.txt",
			strings.Replace(rowsFixture, "digest abc", "digest def", 1))
		stateDir := filepath.Join(dir, "state")
		for _, round := range []string{"r1", "r2"} {
			result := runGoalStall("--goal-file", goalFile, "--coverage", rows,
				"--subject", "Stalled Goal", "--round", round, "--state-dir", stateDir)
			gomega.Expect(result.exit).To(gomega.Equal(goalstall.ExitOK))
		}
		result := runGoalStall("--goal-file", goalFile, "--coverage", changed,
			"--subject", "Stalled Goal", "--round", "r3", "--state-dir", stateDir, "--json")
		gomega.Expect(result.exit).To(gomega.Equal(goalstall.ExitOK), result.stdout)
		verdict := decodeVerdict(result.stdout)
		gomega.Expect(verdict.Trigger).To(gomega.BeFalse())
		gomega.Expect(verdict.Unchanged).To(gomega.Equal(1))
	})

	ginkgo.It("triggers on two identical readings when --unchanged-rounds 2", func() {
		dir := ginkgo.GinkgoT().TempDir()
		goalFile := writeFixture(dir, "goal.md", goalPageFixture)
		rows := writeFixture(dir, "rows.txt", rowsFixture)
		stateDir := filepath.Join(dir, "state")
		first := runGoalStall("--goal-file", goalFile, "--coverage", rows,
			"--subject", "Stalled Goal", "--round", "r1", "--unchanged-rounds", "2",
			"--state-dir", stateDir)
		gomega.Expect(first.exit).To(gomega.Equal(goalstall.ExitOK))
		second := runGoalStall("--goal-file", goalFile, "--coverage", rows,
			"--subject", "Stalled Goal", "--round", "r2", "--unchanged-rounds", "2",
			"--state-dir", stateDir, "--json")
		gomega.Expect(second.exit).To(gomega.Equal(goalstall.ExitTrigger), second.stderr)
		verdict := decodeVerdict(second.stdout)
		gomega.Expect(verdict.Trigger).To(gomega.BeTrue())
		gomega.Expect(verdict.Unchanged).To(gomega.Equal(2))
		gomega.Expect(verdict.Threshold).To(gomega.Equal(2))
	})

	ginkgo.It("resets the counter for a new goal and keeps the state outside the vault", func() {
		dir := ginkgo.GinkgoT().TempDir()
		goalFile := writeFixture(dir, "goal.md", goalPageFixture)
		rows := writeFixture(dir, "rows.txt", rowsFixture)
		stateDir := filepath.Join(dir, "state")
		for _, round := range []string{"r1", "r2", "r3"} {
			runGoalStall("--goal-file", goalFile, "--coverage", rows,
				"--subject", "Stalled Goal", "--round", round, "--state-dir", stateDir)
		}
		statePath := filepath.Join(stateDir, "stalled-goal.json")
		body, err := os.ReadFile(statePath)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		var state goalstall.State
		gomega.Expect(json.Unmarshal(body, &state)).To(gomega.Succeed())
		gomega.Expect(state.Subject).To(gomega.Equal("Stalled Goal"))
		gomega.Expect(state.Rounds).To(gomega.HaveLen(3))
		gomega.Expect(state.Rounds[2].Unchanged).To(gomega.Equal(3))
		gomega.Expect(filepath.Dir(statePath)).To(gomega.Equal(stateDir))
		page, err := os.ReadFile(goalFile)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(string(page)).To(gomega.Equal(goalPageFixture))

		fresh := runGoalStall("--goal-file", goalFile, "--coverage", rows,
			"--subject", "New Goal", "--round", "r1", "--state-dir", stateDir, "--json")
		gomega.Expect(fresh.exit).To(gomega.Equal(goalstall.ExitOK))
		gomega.Expect(decodeVerdict(fresh.stdout).Unchanged).To(gomega.Equal(1))
	})

	ginkgo.It("keeps one entry per round, replacing a re-run of the same round id", func() {
		dir := ginkgo.GinkgoT().TempDir()
		goalFile := writeFixture(dir, "goal.md", goalPageFixture)
		rows := writeFixture(dir, "rows.txt", rowsFixture)
		stateDir := filepath.Join(dir, "state")
		for i := 0; i < 2; i++ {
			runGoalStall("--goal-file", goalFile, "--coverage", rows,
				"--subject", "Stalled Goal", "--round", "r1", "--state-dir", stateDir)
		}
		body, err := os.ReadFile(filepath.Join(stateDir, "stalled-goal.json"))
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		var state goalstall.State
		gomega.Expect(json.Unmarshal(body, &state)).To(gomega.Succeed())
		gomega.Expect(state.Rounds).To(gomega.HaveLen(1))
	})

	ginkgo.It("refuses an open criterion with no coverage row", func() {
		dir := ginkgo.GinkgoT().TempDir()
		goalFile := writeFixture(dir, "goal.md", goalPageFixture)
		rows := writeFixture(dir, "rows.txt",
			"SC1 — the detector records a digest. | task | measured(progress) | —\n")
		result := runGoalStall("--goal-file", goalFile, "--coverage", rows,
			"--subject", "Stalled Goal", "--state-dir", filepath.Join(dir, "state"))
		gomega.Expect(result.exit).To(gomega.Equal(goalstall.ExitUsage))
		gomega.Expect(result.stderr).To(gomega.ContainSubstring(
			"incomplete coverage: open criterion SC3 has no coverage row"))
	})
})

var _ = ginkgo.Describe("goal-stall probe-invalid", func() {
	ginkgo.It("triggers on the first round with the probe's own error quoted", func() {
		dir := ginkgo.GinkgoT().TempDir()
		goalFile := writeFixture(dir, "goal.md", goalPageFixture)
		rows := writeFixture(dir, "rows.txt",
			"SC1 — the detector records a digest. | task | probe-invalid(probe exited 1: target missing) | —\n"+
				"SC3 — second open box. | task | asserted | —\n"+
				"DoD1: merged and released. | task | none | create\n")
		result := runGoalStall("--goal-file", goalFile, "--coverage", rows,
			"--subject", "Stalled Goal", "--round", "r1",
			"--state-dir", filepath.Join(dir, "state"), "--json")
		gomega.Expect(result.exit).To(gomega.Equal(goalstall.ExitTrigger), result.stderr)
		verdict := decodeVerdict(result.stdout)
		gomega.Expect(verdict.Trigger).To(gomega.BeTrue())
		gomega.Expect(verdict.Reason).To(gomega.Equal("probe-invalid"))
		gomega.Expect(verdict.ProbeInvalid).To(gomega.HaveLen(1))
		gomega.Expect(verdict.ProbeInvalid[0].ID).To(gomega.Equal("SC1"))
		gomega.Expect(verdict.ProbeInvalid[0].Error).To(gomega.Equal("probe exited 1: target missing"))
	})

	ginkgo.It("prints the quoted error on the text line", func() {
		dir := ginkgo.GinkgoT().TempDir()
		goalFile := writeFixture(dir, "goal.md", goalPageFixture)
		rows := writeFixture(dir, "rows.txt",
			"SC1 — the detector records a digest. | task | probe-invalid(probe exited 1: target missing) | —\n"+
				"SC3 — second open box. | task | asserted | —\n"+
				"DoD1: merged and released. | task | none | create\n")
		result := runGoalStall("--goal-file", goalFile, "--coverage", rows,
			"--subject", "Stalled Goal", "--round", "r1",
			"--state-dir", filepath.Join(dir, "state"))
		gomega.Expect(result.exit).To(gomega.Equal(goalstall.ExitTrigger))
		gomega.Expect(result.stdout).To(gomega.ContainSubstring(
			"trigger: Stalled Goal — probe-invalid SC1: probe exited 1: target missing"))
	})

	ginkgo.It("does not treat a valid failing probe as probe-invalid", func() {
		dir := ginkgo.GinkgoT().TempDir()
		goalFile := writeFixture(dir, "goal.md", goalPageFixture)
		rows := writeFixture(dir, "rows.txt",
			"SC1 — the detector records a digest. | task | measured(probe exit 1: 0 of 3 matched) | —\n"+
				"SC3 — second open box. | task | asserted | —\n"+
				"DoD1: merged and released. | task | none | create\n")
		result := runGoalStall("--goal-file", goalFile, "--coverage", rows,
			"--subject", "Stalled Goal", "--round", "r1",
			"--state-dir", filepath.Join(dir, "state"), "--json")
		gomega.Expect(result.exit).To(gomega.Equal(goalstall.ExitOK), result.stderr)
		verdict := decodeVerdict(result.stdout)
		gomega.Expect(verdict.Trigger).To(gomega.BeFalse())
		gomega.Expect(verdict.ProbeInvalid).To(gomega.BeEmpty())
		gomega.Expect(verdict.Unchanged).To(gomega.Equal(1))
	})
})

var _ = ginkgo.Describe("goal-stall digest", func() {
	ginkgo.It("is the open criteria's labels, ratings and quoted values", func() {
		criteria, err := goalstall.BuildCriteria(context.Background(), goalPageFixture, rowsFixture)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(criteria).To(gomega.HaveLen(3))
		gomega.Expect(criteria[0].ID).To(gomega.Equal("SC1"))
		gomega.Expect(criteria[0].Rating).To(gomega.Equal("measured"))
		gomega.Expect(criteria[0].Value).To(gomega.Equal("progress 2026-12-20: digest abc"))
		gomega.Expect(criteria[1].ID).To(gomega.Equal("SC3"))
		gomega.Expect(criteria[1].Rating).To(gomega.Equal("asserted"))
		gomega.Expect(criteria[2].ID).To(gomega.Equal("DoD1"))
		gomega.Expect(criteria[2].Rating).To(gomega.Equal("none"))
		gomega.Expect(goalstall.Digest(criteria)).NotTo(gomega.BeEmpty())
	})
})

type fakeStore struct {
	items []map[string]any
	posts int
}

func newFakeStore() (*fakeStore, *httptest.Server) {
	store := &fakeStore{}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/api/1.0/attention":
			gomega.Expect(json.NewEncoder(w).Encode(store.items)).To(gomega.Succeed())
		case r.Method == http.MethodPost && r.URL.Path == "/api/1.0/attention":
			var body map[string]any
			gomega.Expect(json.NewDecoder(r.Body).Decode(&body)).To(gomega.Succeed())
			store.posts++
			id := "item-" + string(rune('0'+store.posts))
			store.items = append(store.items, map[string]any{
				"item_id": id, "dedup_key": body["dedup_key"], "state": "open",
			})
			gomega.Expect(json.NewEncoder(w).Encode(map[string]any{"item_id": id})).
				To(gomega.Succeed())
		default:
			http.NotFound(w, r)
		}
	}))
	return store, server
}

var _ = ginkgo.Describe("goal-stall card", func() {
	ginkgo.It("derives the dedup key from goal slug and criterion", func() {
		gomega.Expect(goalstall.DedupKey("Stalled Goal", "SC2")).To(gomega.Equal(
			"goal-recheck-stalled-goal-sc2"))
	})

	ginkgo.It("posts one card and does not re-post while it is open", func() {
		store, server := newFakeStore()
		defer server.Close()
		args := []string{"card", "--subject", "Stalled Goal", "--criterion", "SC2",
			"--payload", "RELAX SC2: lower the threshold from 10 to 3",
			"--context", "goal recheck: RELAX", "--option", "adopt the wording",
			"--option", "keep as written", "--recommend", "adopt the wording",
			"--producer-id", "sess-1", "--store-url", server.URL}
		first := runGoalStall(args...)
		gomega.Expect(first.exit).To(gomega.Equal(goalstall.ExitOK), first.stderr)
		gomega.Expect(first.stdout).To(gomega.ContainSubstring(
			"card: goal-recheck-stalled-goal-sc2 — posted item-1"))
		second := runGoalStall(args...)
		gomega.Expect(second.exit).To(gomega.Equal(goalstall.ExitOK), second.stderr)
		gomega.Expect(second.stdout).To(gomega.ContainSubstring(
			"card: goal-recheck-stalled-goal-sc2 — open item-1"))
		gomega.Expect(store.posts).To(gomega.Equal(1))
		count := 0
		for _, item := range store.items {
			if item["dedup_key"] == "goal-recheck-stalled-goal-sc2" {
				count++
			}
		}
		gomega.Expect(count).To(gomega.Equal(1))
	})

	ginkgo.It("posts a separate card for a different criterion", func() {
		store, server := newFakeStore()
		defer server.Close()
		base := []string{"card", "--subject", "Stalled Goal", "--payload", "proposed wording",
			"--producer-id", "sess-1", "--store-url", server.URL}
		first := runGoalStall(append(append([]string{}, base...), "--criterion", "SC2")...)
		gomega.Expect(first.exit).To(gomega.Equal(goalstall.ExitOK), first.stderr)
		second := runGoalStall(append(append([]string{}, base...), "--criterion", "SC3")...)
		gomega.Expect(second.exit).To(gomega.Equal(goalstall.ExitOK), second.stderr)
		gomega.Expect(store.posts).To(gomega.Equal(2))
		gomega.Expect(store.items).To(gomega.HaveLen(2))
	})

	ginkgo.It("refuses an unreadable store and posts nothing", func() {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
		url := server.URL
		server.Close()
		result := runGoalStall("card", "--subject", "Stalled Goal", "--criterion", "SC2",
			"--payload", "proposed wording", "--producer-id", "sess-1", "--store-url", url)
		gomega.Expect(result.exit).To(gomega.Equal(goalstall.ExitError))
		gomega.Expect(result.stderr).To(gomega.ContainSubstring("attention store unreadable"))
	})

	ginkgo.It("refuses a recommendation that is not one of the options", func() {
		result := runGoalStall("card", "--subject", "Stalled Goal", "--criterion", "SC2",
			"--payload", "wording", "--option", "adopt", "--recommend", "other",
			"--producer-id", "sess-1", "--store-url", "http://127.0.0.1:1")
		gomega.Expect(result.exit).To(gomega.Equal(goalstall.ExitUsage))
		gomega.Expect(result.stderr).To(gomega.ContainSubstring("is not one of the --option labels"))
	})
})
