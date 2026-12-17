// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package progresswindow_test

import (
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"time"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"

	"github.com/bborbe/claude-supervisor/pkg/progresswindow"
)

var _ = ginkgo.Describe("progress-window observations", func() {
	ginkgo.It("loads coverage ratings and the digest", func() {
		dir := ginkgo.GinkgoT().TempDir()
		path := filepath.Join(dir, "coverage.txt")
		rows := "SC1: first criterion | do the work | measured(progress 2026-10-18) | —\n" +
			"SC2: second criterion | do the work | asserted | —\n" +
			"make precommit green | none | none | create\n"
		gomega.Expect(os.WriteFile(path, []byte(rows), 0o644)).To(gomega.Succeed())
		anchor := anchorText(
			[]string{"[ ] SC1: first criterion", "[ ] SC2: second criterion"},
			[]string{"[ ] make precommit green"}, nil, nil, nil)
		ratings, digest, err := progresswindow.LoadCoverage(path, progresswindow.Boxes(anchor))
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(ratings).To(gomega.Equal(map[string]string{"SC1": "measured", "SC2": "asserted", "DoD1": "none"}))
		sum := sha256.Sum256([]byte(rows))
		gomega.Expect(digest).To(gomega.Equal(hex.EncodeToString(sum[:])))
	})

	ginkgo.It("grades anchor observations", func() {
		before := anchorText([]string{"[ ] SC1: first criterion", "[ ] SC2: second criterion"},
			[]string{"[ ] make precommit green"}, nil, nil, nil)
		after := anchorText([]string{"[x] SC1: first criterion", "[ ] SC2: second criterion"},
			[]string{"[ ] make precommit green"}, []string{"- 2026-10-18: note"}, nil, nil)
		when := time.Date(2026, 10, 18, 11, 50, 0, 0, time.UTC)
		obs := progresswindow.AnchorObservations(&before, &after, "abc1234", when,
			map[string]string{"SC1": "measured"}, nil, nil)
		gomega.Expect(obs).To(gomega.HaveLen(2))
		gomega.Expect(obs[0].Grade).To(gomega.Equal("A"))
		gomega.Expect(obs[0].Boxes).To(gomega.Equal([]string{"SC1"}))
		gomega.Expect(obs[0].Text).To(gomega.Equal("SC1 ticked — coverage measured"))
		gomega.Expect(obs[1].Kind).To(gomega.Equal("progress-entry"))
		gomega.Expect(obs[1].Grade).To(gomega.Equal("C"))
		taskEdit := progresswindow.AnchorObservations(&before, &after, "abc1234", when, nil, nil, nil)
		gomega.Expect(taskEdit).NotTo(gomega.BeEmpty())
		unrated := progresswindow.AnchorObservations(&before, &after, "abc1234", when, nil, nil, nil)
		gomega.Expect(unrated[0].Text).To(gomega.Equal("SC1 ticked — rating unavailable"))
	})

	ginkgo.It("grades code commits and the worktree", func() {
		repo := initRepo()
		when := time.Date(2026, 10, 18, 11, 50, 0, 0, time.UTC)
		path := filepath.Join(repo, "src.txt")
		sha := commitFile(repo, "src.txt", "hello\nworld\n", when, "change SC1")
		resolved, err := filepath.EvalSymlinks(path)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		written := map[string]bool{resolved: true}
		obs, err := progresswindow.CodeObservations(repo, when.Add(-time.Minute), when.Add(time.Minute), written)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(obs).To(gomega.HaveLen(1))
		gomega.Expect(obs[0].Grade).To(gomega.Equal("B"))
		gomega.Expect(obs[0].Ref).To(gomega.Equal(sha))
		gomega.Expect(obs[0].Boxes).To(gomega.Equal([]string{"SC1"}))
		gomega.Expect(obs[0].Text).To(gomega.ContainSubstring("+2 −0"))
		gomega.Expect(os.WriteFile(path, []byte("hello\nworld\nmore\n"), 0o644)).To(gomega.Succeed())
		diff := progresswindow.WorktreeObservation(repo, written, when)
		gomega.Expect(diff).NotTo(gomega.BeNil())
		gomega.Expect(diff.Kind).To(gomega.Equal("diff"))
		gomega.Expect(diff.Text).To(gomega.ContainSubstring("uncommitted +1 −0 across 1 file(s)"))
	})

	ginkgo.It("evaluates claims", func() {
		when := time.Date(2026, 10, 18, 11, 50, 0, 0, time.UTC)
		startBoxes := progresswindow.Boxes(anchorText(
			[]string{"[ ] SC1: first criterion", "[ ] SC2: second criterion"},
			[]string{"[ ] make precommit green"}, nil, nil, nil))
		known := map[string]bool{"SC1": true, "SC2": true, "DoD1": true}
		obs := []progresswindow.Observation{{
			Grade: "A", Kind: "tick", Ref: "abc1234", TS: "2026-10-18T11:50:00Z",
			Boxes: []string{"SC1"}, Text: "SC1 ticked — coverage measured",
		}}
		none := progresswindow.EvaluateClaim(nil, obs, startBoxes, known, nil, nil, "/vault", when, nil)
		gomega.Expect(none.Result).To(gomega.Equal("none filed"))
		invalid := "not json"
		bad := progresswindow.EvaluateClaim(&invalid, obs, startBoxes, known, nil, nil, "/vault", when, nil)
		gomega.Expect(bad.Result).To(gomega.Equal("rejected:narrative"))
		asserted := `{"box":"SC1","kind":"test","ref":"x"}`
		gomega.Expect(progresswindow.EvaluateClaim(&asserted, obs, startBoxes, known, nil, nil, "/vault", when, nil).Result).
			To(gomega.Equal("rejected:asserted"))
		backed := `{"box":"SC1","kind":"tick","ref":"abc1234"}`
		result := progresswindow.EvaluateClaim(&backed, obs, startBoxes, known, nil, nil, "/vault", when, nil)
		gomega.Expect(result.Result).To(gomega.Equal("backed"))
		gomega.Expect(*result.Grade).To(gomega.Equal("A"))
		wrongBox := `{"box":"SC2","kind":"tick","ref":"abc1234"}`
		gomega.Expect(progresswindow.EvaluateClaim(&wrongBox, obs, startBoxes, known, nil, nil, "/vault", when, nil).Result).
			To(gomega.Equal("rejected:asserted"))
		outOfScope := `{"box":"SC1","kind":"tick","ref":"abc1234","repo":"/elsewhere"}`
		gomega.Expect(progresswindow.EvaluateClaim(&outOfScope, obs, startBoxes, known, nil, nil, "/vault", when, nil).Result).
			To(gomega.Equal("rejected:out-of-scope"))
		predates := `{"box":"SC1","kind":"progress-entry","ref":"did the thing"}`
		gomega.Expect(progresswindow.EvaluateClaim(&predates, obs, startBoxes, known, nil, nil, "/vault", when,
			[]string{"- 2026-10-18: did the thing"}).Result).To(gomega.Equal("rejected:predates-window"))
	})
})
