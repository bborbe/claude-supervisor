// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package workerquestion_test

import (
	"encoding/json"
	"os"
	"path/filepath"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"

	"github.com/bborbe/claude-supervisor/pkg/workerquestion"
)

type wantQuestion struct {
	Question string   `json:"question"`
	Options  []string `json:"options"`
	Multi    bool     `json:"multi"`
}

var _ = ginkgo.Describe("the tool-input reader", func() {
	ginkgo.It("decodes questions the way the Python did", func() {
		data, err := os.ReadFile(filepath.Join("testdata", "questions.json"))
		gomega.Expect(err).To(gomega.BeNil())
		var fixture struct {
			QuestionsOf []struct {
				In  map[string]any `json:"in"`
				Out []wantQuestion `json:"out"`
			} `json:"questions_of"`
		}
		gomega.Expect(json.Unmarshal(data, &fixture)).To(gomega.BeNil())
		gomega.Expect(fixture.QuestionsOf).NotTo(gomega.BeEmpty())

		for i, c := range fixture.QuestionsOf {
			got := workerquestion.QuestionsOf(c.In)
			if len(c.Out) == 0 {
				gomega.Expect(got).To(gomega.BeEmpty(), "case %d", i)
				continue
			}
			gomega.Expect(got).To(gomega.HaveLen(len(c.Out)), "case %d", i)
			for j, want := range c.Out {
				gomega.Expect(got[j].Question).To(gomega.Equal(want.Question), "case %d q %d", i, j)
				gomega.Expect(got[j].Multi).To(gomega.Equal(want.Multi), "case %d q %d", i, j)
				if len(want.Options) == 0 {
					gomega.Expect(got[j].Options).To(gomega.BeEmpty(), "case %d q %d", i, j)
					continue
				}
				gomega.Expect(got[j].Options).To(gomega.Equal(want.Options), "case %d q %d", i, j)
			}
		}
	})
})

var _ = ginkgo.Describe("the ownership classifier", func() {
	ginkgo.It("reads the ledger predicates the way the Python did", func() {
		data, err := os.ReadFile(filepath.Join("testdata", "ownership.json"))
		gomega.Expect(err).To(gomega.BeNil())
		type predCase struct {
			SessionID string                                 `json:"session_id"`
			Ledger    map[string]workerquestion.LedgerRecord `json:"ledger"`
			Out       bool                                   `json:"out"`
		}
		var fixture struct {
			IsManager  []predCase `json:"is_manager"`
			IsHuman    []predCase `json:"is_human"`
			IsHeadless []predCase `json:"is_headless"`
			Classify   []struct {
				SessionID  string                                 `json:"session_id"`
				Ledger     map[string]workerquestion.LedgerRecord `json:"ledger"`
				Entrypoint *string                                `json:"entrypoint"`
				Verdict    string                                 `json:"verdict"`
				Reason     string                                 `json:"reason"`
			} `json:"classify"`
		}
		gomega.Expect(json.Unmarshal(data, &fixture)).To(gomega.BeNil())

		for _, c := range fixture.IsManager {
			gomega.Expect(workerquestion.IsManager(c.SessionID, c.Ledger)).To(gomega.Equal(c.Out), "is_manager %q", c.SessionID)
		}
		for _, c := range fixture.IsHuman {
			gomega.Expect(workerquestion.IsHuman(c.SessionID, c.Ledger)).To(gomega.Equal(c.Out), "is_human %q", c.SessionID)
		}
		for _, c := range fixture.IsHeadless {
			gomega.Expect(workerquestion.IsHeadless(c.SessionID, c.Ledger)).To(gomega.Equal(c.Out), "is_headless %q", c.SessionID)
		}

		gomega.Expect(fixture.Classify).NotTo(gomega.BeEmpty())
		for _, c := range fixture.Classify {
			entrypoint := ""
			if c.Entrypoint != nil {
				entrypoint = *c.Entrypoint
			}
			verdict, reason := workerquestion.Classify(c.SessionID, c.Ledger, c.Ledger != nil, entrypoint)
			gomega.Expect(verdict).To(gomega.Equal(c.Verdict), "classify %q ep=%q", c.SessionID, entrypoint)
			gomega.Expect(reason).To(gomega.Equal(c.Reason), "classify %q ep=%q", c.SessionID, entrypoint)
		}
	})
})
