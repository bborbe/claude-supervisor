// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package podattention_test

import (
	"encoding/json"
	"os"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/bborbe/claude-supervisor/pkg/podattention"
)

// parityDoc is testdata/answer_verdict.json — captured by running the Python's own
// `describe_one`, `describe_answer` and `verdict` before any Go form existed, so the
// assertions below are against the Python's output rather than a hand-written guess.
type parityDoc struct {
	Decisions   []string `json:"decisions"`
	DescribeOne []struct {
		Label    string         `json:"label"`
		Answer   map[string]any `json:"answer"`
		Expected *string        `json:"expected"`
	} `json:"describe_one"`
	DescribeAnswer []struct {
		Label    string         `json:"label"`
		Item     map[string]any `json:"item"`
		Expected *string        `json:"expected"`
	} `json:"describe_answer"`
	Verdict []struct {
		Label    string `json:"label"`
		Item     any    `json:"item"`
		Expected struct {
			OK       bool    `json:"ok"`
			Decision *string `json:"decision"`
			Reason   string  `json:"reason"`
		} `json:"expected"`
	} `json:"verdict"`
}

func loadParity() parityDoc {
	raw, err := os.ReadFile("testdata/answer_verdict.json")
	Expect(err).To(BeNil())
	var doc parityDoc
	Expect(json.Unmarshal(raw, &doc)).To(BeNil())
	return doc
}

var _ = Describe("pod-attention parity", func() {
	It("carries the Python's decision set", func() {
		Expect(podattention.Decisions).To(Equal(loadParity().Decisions))
	})

	It("agrees on describe_one for every captured case", func() {
		cases := loadParity().DescribeOne
		Expect(cases).NotTo(BeEmpty())
		// Assert the fixture's OWN spread before trusting the loop: a fixture whose every
		// expectation is nil passes against a port that always returns nil.
		distinct := map[string]bool{}
		for _, c := range cases {
			encoded, _ := json.Marshal(c.Expected)
			distinct[string(encoded)] = true
		}
		Expect(len(distinct)).To(BeNumerically(">=", 7), "the fixture must discriminate")
		for _, c := range cases {
			Expect(podattention.DescribeOne(c.Answer)).To(Equal(c.Expected), c.Label)
		}
	})

	It("agrees on describe_answer for every captured case", func() {
		cases := loadParity().DescribeAnswer
		Expect(cases).NotTo(BeEmpty())
		for _, c := range cases {
			Expect(podattention.DescribeAnswer(c.Item)).To(Equal(c.Expected), c.Label)
		}
	})

	It("agrees on verdict for every captured case", func() {
		cases := loadParity().Verdict
		Expect(cases).NotTo(BeEmpty())
		// The reason strings are compared verbatim, so `!r` quoting is pinned: a port
		// using %q would pass every ok/decision assertion and fail here.
		for _, c := range cases {
			got := podattention.Judge(c.Item)
			Expect(got.OK).To(Equal(c.Expected.OK), c.Label)
			Expect(got.Reason).To(Equal(c.Expected.Reason), c.Label)
			if c.Expected.Decision == nil {
				Expect(got.Decision).To(BeEmpty(), c.Label)
			} else {
				Expect(got.Decision).To(Equal(*c.Expected.Decision), c.Label)
			}
		}
	})
})
