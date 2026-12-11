// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package main

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"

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

	// The negative control: the same fixture under the nil reader the wiring replaced.
	// Without it the spec above could pass on a reader that admits everything.
	ginkgo.It("resolves nothing when the goalNames reader is nil", func() {
		root, _ := resolveFixture()
		tracked, matched := roundreadings.ResolveTrackedByMember(root, []string{"Goal A"}, nil)
		gomega.Expect(tracked).To(gomega.BeEmpty())
		gomega.Expect(matched).To(gomega.BeEmpty())
	})
})
