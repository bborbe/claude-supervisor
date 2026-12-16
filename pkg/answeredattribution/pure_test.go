// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package answeredattribution_test

import (
	"encoding/json"
	"os"
	"testing"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/bborbe/claude-supervisor/pkg/answeredattribution"
)

// attrDoc is testdata/attribution.json — captured by importing
// scripts/answered-attribution.py directly and running its five functions over 17 items.
type attrDoc struct {
	Constants map[string]string `json:"constants"`
	Items     []struct {
		Label    string         `json:"label"`
		Item     map[string]any `json:"item"`
		Classify struct {
			OK    bool     `json:"ok"`
			Value []string `json:"value"`
		} `json:"classify"`
		WasActedOn struct {
			Value bool `json:"value"`
		} `json:"was_acted_on"`
		AnswerKind struct {
			Value string `json:"value"`
		} `json:"answer_kind"`
		OperatorAnswered struct {
			Value bool `json:"value"`
		} `json:"operator_answered"`
		AnsweredClient struct {
			OK    bool           `json:"ok"`
			Value map[string]any `json:"value"`
		} `json:"answered_client"`
	} `json:"items"`
}

func loadAttrDoc() attrDoc {
	raw, err := os.ReadFile("testdata/attribution.json")
	Expect(err).To(BeNil())
	var doc attrDoc
	Expect(json.Unmarshal(raw, &doc)).To(BeNil())
	return doc
}

func TestAnsweredAttribution(t *testing.T) {
	RegisterFailHandler(Fail)
	RunSpecs(t, "answered attribution")
}

var _ = Describe("answered-attribution parity", func() {
	It("carries the Python's constants", func() {
		c := loadAttrDoc().Constants
		Expect(answeredattribution.Open).To(Equal(c["OPEN"]))
		Expect(answeredattribution.Answered).To(Equal(c["ANSWERED"]))
		Expect(answeredattribution.Closed).To(Equal(c["CLOSED"]))
		Expect(answeredattribution.Attributed).To(Equal(c["ATTRIBUTED"]))
		Expect(answeredattribution.Unattributed).To(Equal(c["UNATTRIBUTED"]))
		Expect(answeredattribution.Automated).To(Equal(c["AUTOMATED"]))
		Expect(answeredattribution.Nothing).To(Equal(c["NOTHING"]))
		Expect(answeredattribution.Declined).To(Equal(c["DECLINED"]))
		Expect(answeredattribution.Hidden).To(Equal(c["HIDDEN"]))
	})

	It("agrees on every function for every captured item", func() {
		items := loadAttrDoc().Items
		Expect(items).NotTo(BeEmpty())

		// ⚠️ Assert the fixture's OWN spread before trusting the loop. My first capture
		// covered three verdicts because every item lacked `answered_client`, so a port
		// returning `nothing` for everything would have passed 14 of 17 cases.
		verdicts := map[string]bool{}
		for _, it := range items {
			Expect(it.Classify.OK).To(BeTrue(), it.Label)
			Expect(len(it.Classify.Value)).To(Equal(2), it.Label)
			verdicts[it.Classify.Value[0]] = true
		}
		Expect(len(verdicts)).To(BeNumerically(">=", 6),
			"all six verdicts must appear, or the fixture cannot discriminate")

		for _, it := range items {
			got := answeredattribution.Classify(it.Item)
			Expect(got.Verdict).To(Equal(it.Classify.Value[0]), it.Label)
			Expect(got.Reason).To(Equal(it.Classify.Value[1]), it.Label)
			Expect(answeredattribution.WasActedOn(it.Item)).To(Equal(it.WasActedOn.Value), it.Label)
			Expect(answeredattribution.AnswerKind(it.Item)).To(Equal(it.AnswerKind.Value), it.Label)
			Expect(answeredattribution.OperatorAnswered(it.Item)).To(Equal(it.OperatorAnswered.Value), it.Label)
			Expect(answeredattribution.AnsweredClient(it.Item)).To(Equal(it.AnsweredClient.Value), it.Label)
		}
	})
})
