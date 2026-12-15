// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package contextusage_test

import (
	"encoding/json"
	"os"
	"testing"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/bborbe/claude-supervisor/pkg/contextusage"
)

type doc struct {
	Bar []struct {
		Pct      float64 `json:"pct"`
		Width    int     `json:"width"`
		Expected string  `json:"expected"`
	} `json:"bar"`
	Age []struct {
		TS       *float64 `json:"ts"`
		Expected string   `json:"expected"`
	} `json:"age"`
	PaneState []struct {
		Pane     any      `json:"pane"`
		Live     []string `json:"live"`
		Expected []any    `json:"expected"`
	} `json:"pane_state"`
	IsCandidate []struct {
		Label    string         `json:"label"`
		R        map[string]any `json:"r"`
		Expected bool           `json:"expected"`
	} `json:"is_candidate"`
	UsedTokens []struct {
		Label    string         `json:"label"`
		Rec      map[string]any `json:"rec"`
		Pct      float64        `json:"pct"`
		Expected *int           `json:"expected"`
	} `json:"used_tokens"`
	Bound []struct {
		Label     string         `json:"label"`
		Rec       map[string]any `json:"rec"`
		Pct       float64        `json:"pct"`
		Threshold float64        `json:"threshold"`
		Tokens    *float64       `json:"tokens"`
		Verdict   *bool          `json:"verdict"`
		LabelOut  string         `json:"label_out"`
	} `json:"bound"`
}

func loadDoc() doc {
	raw, err := os.ReadFile("testdata/pure.json")
	Expect(err).To(BeNil())
	var d doc
	Expect(json.Unmarshal(raw, &d)).To(BeNil())
	return d
}

func TestContextUsage(t *testing.T) {
	RegisterFailHandler(Fail)
	RunSpecs(t, "context usage")
}

var _ = Describe("context-usage pure parity", func() {
	It("agrees on bar", func() {
		cases := loadDoc().Bar
		distinct := map[string]bool{}
		for _, c := range cases {
			distinct[c.Expected] = true
			Expect(contextusage.Bar(c.Pct, c.Width)).To(Equal(c.Expected))
		}
		Expect(len(distinct)).To(BeNumerically(">=", 7), "the fixture must discriminate")
	})

	It("agrees on age", func() {
		const now = 1_800_000_000.0
		cases := loadDoc().Age
		distinct := map[string]bool{}
		for _, c := range cases {
			ts := 0.0
			if c.TS != nil {
				ts = *c.TS
			}
			distinct[c.Expected] = true
			Expect(contextusage.Age(ts, now)).To(Equal(c.Expected))
		}
		Expect(len(distinct)).To(BeNumerically(">=", 5), "the fixture must discriminate")
	})

	It("agrees on pane_state, including the unreadable live set", func() {
		cases := loadDoc().PaneState
		for _, c := range cases {
			var live map[string]bool
			if c.Live != nil {
				live = map[string]bool{}
				for _, id := range c.Live {
					live[id] = true
				}
			}
			display, addressable, phantom := contextusage.PaneState(c.Pane, live)
			Expect(display).To(Equal(c.Expected[0]))
			Expect(addressable).To(Equal(c.Expected[1]))
			Expect(phantom).To(Equal(c.Expected[2]))
		}
	})

	It("agrees on is_candidate across all six branches", func() {
		for _, c := range loadDoc().IsCandidate {
			Expect(contextusage.IsCandidate(c.R)).To(Equal(c.Expected), c.Label)
		}
	})

	It("agrees on used_tokens, keeping the no-size case nil", func() {
		cases := loadDoc().UsedTokens
		nils, values := 0, 0
		for _, c := range cases {
			got := contextusage.UsedTokens(c.Rec, c.Pct)
			if c.Expected == nil {
				nils++
				Expect(got).To(BeNil(), c.Label)
				continue
			}
			values++
			Expect(got).NotTo(BeNil(), c.Label)
			Expect(*got).To(Equal(*c.Expected), c.Label)
		}
		Expect(nils).To(BeNumerically(">=", 1))
		Expect(values).To(BeNumerically(">=", 1))
	})

	It("agrees on the bound verdict and label", func() {
		for _, c := range loadDoc().Bound {
			got := contextusage.BoundVerdict(c.Rec, c.Pct, c.Threshold, c.Tokens)
			if c.Verdict == nil {
				Expect(got).To(BeNil(), c.Label)
			} else {
				Expect(got).NotTo(BeNil(), c.Label)
				Expect(*got).To(Equal(*c.Verdict), c.Label)
			}
			Expect(contextusage.BoundLabel(c.Threshold, c.Tokens)).To(Equal(c.LabelOut), c.Label)
		}
	})
})
