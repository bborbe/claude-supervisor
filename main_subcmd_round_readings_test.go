// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"time"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"

	"github.com/bborbe/claude-supervisor/pkg/roundreadings"
)

// These specs pin the `goalNames` seam at the composition root.
//
// `ResolveTrackedByMember` admits a task ONLY through its `goals:` declaration, so a
// nil reader leaves every task's Goals empty and no member can admit a row. Measured
// 2026-12-11 on 0.446.1: a topic round over six declared goals read `unresolved` with
// `matched_members: 0` and every tracked row unseen. The wiring spec below fails on
// exactly that nil (`unresolved`, `matched_members: 0`), so it cannot pass on a stub
// reader either — the fixture carries a non-member task that a reader returning the
// member for every file would wrongly admit.
var _ = ginkgo.Describe("round-readings goalNames wiring", func() {
	// attentionStore answers the feed probe with an empty payload, so the spec never
	// reaches the machine's real store.
	attentionStore := func() *httptest.Server {
		return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"items": []}`))
		}))
	}

	// writeTask writes one task page carrying the given `goals:` block.
	writeTask := func(directory, name, goal string) {
		body := "---\nstatus: in_progress\nphase: execution\ngoals:\n    - '[[" + goal + "]]'\n---\n\nbody\n"
		gomega.Expect(os.WriteFile(filepath.Join(directory, name+".md"), []byte(body), 0o600)).
			To(gomega.Succeed())
	}

	// resolveFixture builds a vault root holding one member task and one non-member
	// task, and returns the root plus the tracked file naming the single member.
	resolveFixture := func() (string, string) {
		root := ginkgo.GinkgoT().TempDir()
		tasks := filepath.Join(root, "25 Tasks")
		gomega.Expect(os.MkdirAll(tasks, 0o750)).To(gomega.Succeed())
		writeTask(tasks, "Member Task", "Goal A")
		writeTask(tasks, "Non-Member Task", "Goal B")

		tracked := filepath.Join(root, "tracked.txt")
		gomega.Expect(os.WriteFile(tracked, []byte("Goal A\n"), 0o600)).To(gomega.Succeed())
		return root, tracked
	}

	ginkgo.It("admits a task through its goals: declaration and refuses a non-member", func() {
		root, tracked := resolveFixture()
		server := attentionStore()
		defer server.Close()
		// The receipt dir is the readings freshness input; point it at a scratch dir so
		// the spec cannot read (or be judged by) the machine's own round receipts.
		ginkgo.GinkgoT().Setenv("MANAGER_RECEIPT_STATE_DIR", ginkgo.GinkgoT().TempDir())

		outPath := filepath.Join(root, "out.readings")
		var stdout, stderr bytes.Buffer
		code := runRoundReadings([]string{
			"--subject", "wiring-spec",
			"--tracked", tracked,
			"--vault", root,
			"--out", outPath,
			"--endpoint", server.URL,
		}, &stdout, &stderr)
		gomega.Expect(code).To(gomega.Equal(0), stderr.String())

		body, err := os.ReadFile(outPath)
		gomega.Expect(err).To(gomega.BeNil())
		var document roundreadings.Document
		gomega.Expect(json.Unmarshal(body, &document)).To(gomega.Succeed())

		gomega.Expect(document.Resolution.State).To(gomega.Equal(roundreadings.ResolutionResolved))
		gomega.Expect(document.Resolution.Tracked).To(gomega.Equal(1))
		gomega.Expect(document.Resolution.MatchedMembers).To(gomega.Equal(1))
		gomega.Expect(document.Resolution.ResolvedRows).To(gomega.Equal(1))
		gomega.Expect(document.Resolution.Unresolved).To(gomega.BeEmpty())
		gomega.Expect(document.Rows).To(gomega.HaveLen(1))
		gomega.Expect(document.Rows).To(gomega.HaveKey("Member Task"))
	})

	// The negative control: a reader that returns no rows resolves nothing. Without
	// it the spec above could pass on a reader that admits everything.
	ginkgo.It("resolves nothing when the reader returns no rows", func() {
		tracked, matched := roundreadings.ResolveTrackedByMember(
			context.Background(), emptyRoundReader{}, []string{"Goal A"})
		gomega.Expect(tracked).To(gomega.BeEmpty())
		gomega.Expect(matched).To(gomega.BeEmpty())
	})
})

// These specs pin the round's head guard: the readings leg refuses when the round's
// receipt window is not open, so a manager that never opened
// `commands/steps/round-readings.md` cannot get a readings document out of a round that
// skipped `--start`. Measured 2026-12-11 (topic manager `29eee251`, `0.445.1`): the round
// read router rows 0a and 1, reconstructed row 2 as "dispatch the readings reader", and
// skipped step 1 — this leg wrote `round_started_at: 0` without complaint and the tail
// reported `skipped: receipt` only after every leg had run.
var _ = ginkgo.Describe("round-readings head guard", func() {
	// attentionStore answers the feed probe with an empty payload, so no spec reaches the
	// machine's real store.
	attentionStore := func() *httptest.Server {
		return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"items": []}`))
		}))
	}

	// fixture builds a vault holding one task and the tracked file naming its goal.
	fixture := func() (string, string, string) {
		root := ginkgo.GinkgoT().TempDir()
		tasks := filepath.Join(root, "25 Tasks")
		gomega.Expect(os.MkdirAll(tasks, 0o750)).To(gomega.Succeed())
		body := "---\nstatus: in_progress\nphase: execution\ngoals:\n    - '[[Goal A]]'\n---\n\nbody\n"
		gomega.Expect(os.WriteFile(filepath.Join(tasks, "Member Task.md"), []byte(body), 0o600)).
			To(gomega.Succeed())
		tracked := filepath.Join(root, "tracked.txt")
		gomega.Expect(os.WriteFile(tracked, []byte("Goal A\n"), 0o600)).To(gomega.Succeed())
		return root, tracked, filepath.Join(root, "out.readings")
	}

	ginkgo.It("refuses when the round's receipt window was never opened", func() {
		root, tracked, outPath := fixture()
		ginkgo.GinkgoT().Setenv("MANAGER_RECEIPT_STATE_DIR", ginkgo.GinkgoT().TempDir())

		var stdout, stderr bytes.Buffer
		code := runRoundReadings([]string{
			"--subject", "head-guard-spec",
			"--tracked", tracked,
			"--vault", root,
			"--out", outPath,
			"--require-receipt",
		}, &stdout, &stderr)

		gomega.Expect(code).To(gomega.Equal(roundreadings.ExitRefused))
		gomega.Expect(stderr.String()).To(gomega.ContainSubstring("REFUSED: no receipt window open"))
		gomega.Expect(stderr.String()).To(gomega.ContainSubstring("manager-receipt --start"))
		// The message names the condition the guard actually checks — an open round head,
		// `round_started_at` — not a freshness claim about whether the head ran this tick.
		gomega.Expect(stderr.String()).To(gomega.ContainSubstring("round_started_at"))
		gomega.Expect(stderr.String()).To(gomega.ContainSubstring("open round head"))
		gomega.Expect(stderr.String()).NotTo(gomega.ContainSubstring("did not run this tick"))
		// The refusal must leave no document behind: a readings file the sweep reader would
		// then verify is exactly the false green this guard exists to prevent.
		_, err := os.Stat(outPath)
		gomega.Expect(os.IsNotExist(err)).To(gomega.BeTrue())
	})

	// The positive control: an open window whose `round_started_at` is 76 s old is
	// accepted — the guard tests only that the round head is open (`round_started_at > 0`),
	// with no `--start` freshness check.
	ginkgo.It("admits an open window whose round_started_at is 76 s old", func() {
		root, tracked, outPath := fixture()
		receipts := ginkgo.GinkgoT().TempDir()
		ginkgo.GinkgoT().Setenv("MANAGER_RECEIPT_STATE_DIR", receipts)
		server := attentionStore()
		defer server.Close()

		started := float64(time.Now().Unix() - 76)
		receipt := filepath.Join(receipts, roundreadings.Slug("head-guard-spec")+".json")
		gomega.Expect(os.WriteFile(receipt,
			fmt.Appendf(nil, `{"round_started_at": %.0f}`, started), 0o600)).
			To(gomega.Succeed())

		var stdout, stderr bytes.Buffer
		code := runRoundReadings([]string{
			"--subject", "head-guard-spec",
			"--tracked", tracked,
			"--vault", root,
			"--out", outPath,
			"--endpoint", server.URL,
			"--require-receipt",
		}, &stdout, &stderr)

		gomega.Expect(code).To(gomega.Equal(0), stderr.String())
		body, err := os.ReadFile(outPath)
		gomega.Expect(err).To(gomega.BeNil())
		var document roundreadings.Document
		gomega.Expect(json.Unmarshal(body, &document)).To(gomega.Succeed())
		gomega.Expect(document.RoundStartedAt).To(gomega.Equal(started))
	})

	// The defect this guard had (measured 2026-12-14): `fields` is where every SUBSEQUENT
	// step records itself — `--start` clears it to `{}`, then each `--record --step …`
	// adds a key. A round that records `needs-you` before the readings leg is dispatched
	// therefore carries a non-empty `fields` while its head HAS run; the `len(fields) > 0`
	// test refused it, reading progress as evidence of no start. The round id
	// (`round_started_at`) is the discriminator.
	ginkgo.It("admits a receipt whose round already recorded a step before the readings leg", func() {
		root, tracked, outPath := fixture()
		receipts := ginkgo.GinkgoT().TempDir()
		ginkgo.GinkgoT().Setenv("MANAGER_RECEIPT_STATE_DIR", receipts)
		server := attentionStore()
		defer server.Close()

		receipt := filepath.Join(receipts, roundreadings.Slug("head-guard-spec")+".json")
		gomega.Expect(os.WriteFile(receipt, []byte(
			`{"round_started_at": 1797104722.43, "window_started_at": 1797104000.0,`+
				` "fields": {"needs-you": "/tmp/x.needs-you"}}`), 0o600)).
			To(gomega.Succeed())

		var stdout, stderr bytes.Buffer
		code := runRoundReadings([]string{
			"--subject", "head-guard-spec",
			"--tracked", tracked,
			"--vault", root,
			"--out", outPath,
			"--endpoint", server.URL,
			"--require-receipt",
		}, &stdout, &stderr)

		gomega.Expect(code).To(gomega.Equal(0), stderr.String())
		body, err := os.ReadFile(outPath)
		gomega.Expect(err).To(gomega.BeNil())
		var document roundreadings.Document
		gomega.Expect(json.Unmarshal(body, &document)).To(gomega.Succeed())
		gomega.Expect(document.RoundStartedAt).To(gomega.Equal(1797104722.43))
	})

	// The negative probe: a receipt that carries no round_started_at has no round id and
	// cannot open a window, whatever else it holds.
	ginkgo.It("refuses a receipt carrying no round_started_at", func() {
		root, tracked, outPath := fixture()
		receipts := ginkgo.GinkgoT().TempDir()
		ginkgo.GinkgoT().Setenv("MANAGER_RECEIPT_STATE_DIR", receipts)

		receipt := filepath.Join(receipts, roundreadings.Slug("head-guard-spec")+".json")
		gomega.Expect(os.WriteFile(receipt, []byte(
			`{"fields": {"needs-you": "/tmp/x.needs-you"}}`), 0o600)).
			To(gomega.Succeed())

		var stdout, stderr bytes.Buffer
		code := runRoundReadings([]string{
			"--subject", "head-guard-spec",
			"--tracked", tracked,
			"--vault", root,
			"--out", outPath,
			"--require-receipt",
		}, &stdout, &stderr)

		gomega.Expect(code).To(gomega.Equal(roundreadings.ExitRefused))
		gomega.Expect(stderr.String()).To(gomega.ContainSubstring("REFUSED: no receipt window open"))
		_, err := os.Stat(outPath)
		gomega.Expect(os.IsNotExist(err)).To(gomega.BeTrue())
	})

	ginkgo.It("writes the document once the round's head has opened the window", func() {
		root, tracked, outPath := fixture()
		receipts := ginkgo.GinkgoT().TempDir()
		ginkgo.GinkgoT().Setenv("MANAGER_RECEIPT_STATE_DIR", receipts)
		server := attentionStore()
		defer server.Close()

		receipt := filepath.Join(receipts, roundreadings.Slug("head-guard-spec")+".json")
		gomega.Expect(os.WriteFile(receipt, []byte(`{"round_started_at": 1797104722.43}`), 0o600)).
			To(gomega.Succeed())

		var stdout, stderr bytes.Buffer
		code := runRoundReadings([]string{
			"--subject", "head-guard-spec",
			"--tracked", tracked,
			"--vault", root,
			"--out", outPath,
			"--endpoint", server.URL,
			"--require-receipt",
		}, &stdout, &stderr)

		gomega.Expect(code).To(gomega.Equal(0), stderr.String())
		body, err := os.ReadFile(outPath)
		gomega.Expect(err).To(gomega.BeNil())
		var document roundreadings.Document
		gomega.Expect(json.Unmarshal(body, &document)).To(gomega.Succeed())
		gomega.Expect(document.RoundStartedAt).To(gomega.Equal(1797104722.43))
	})

	// The negative control for the opt-in: `/supervisor:task-status` runs the same command
	// outside any round, so a caller that does not ask for the guard must still get its
	// snapshot. Without this spec a blanket refusal would look correct.
	ginkgo.It("stays permissive for a caller that does not ask for the guard", func() {
		root, tracked, outPath := fixture()
		ginkgo.GinkgoT().Setenv("MANAGER_RECEIPT_STATE_DIR", ginkgo.GinkgoT().TempDir())
		server := attentionStore()
		defer server.Close()

		var stdout, stderr bytes.Buffer
		code := runRoundReadings([]string{
			"--subject", "task-status-spec",
			"--tracked", tracked,
			"--vault", root,
			"--out", outPath,
			"--endpoint", server.URL,
		}, &stdout, &stderr)

		gomega.Expect(code).To(gomega.Equal(0), stderr.String())
	})
})
