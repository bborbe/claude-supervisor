// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package cardcensus_test

import (
	"encoding/json"
	"os"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/bborbe/claude-supervisor/pkg/cardcensus"
)

func load[T any](path string) []T {
	raw, err := os.ReadFile(path)
	Expect(err).To(BeNil())
	var out []T
	Expect(json.Unmarshal(raw, &out)).To(BeNil())
	return out
}

var _ = Describe("card census", func() {
	It("agrees with the Python on every parse_ts case", func() {
		cases := load[struct {
			In  *string `json:"in"`
			Out *string `json:"out"`
		}]("testdata/parse_ts.json")
		Expect(len(cases)).To(BeNumerically(">=", 6))
		for _, c := range cases {
			in := ""
			if c.In != nil {
				in = *c.In
			}
			got := cardcensus.ParseTS(in)
			if c.Out == nil {
				Expect(got).To(BeNil(), in)
				continue
			}
			Expect(got).NotTo(BeNil(), in)
			// ⚠️ Compare INSTANTS: the Python's `isoformat()` keeps the original offset
			// (`+01:00`) while the parse is offset-preserving, so string equality would
			// fail on a correct parse. The instant is what every consumer uses.
			want, err := time.Parse(time.RFC3339, *c.Out)
			Expect(err).To(BeNil())
			Expect(got.Equal(want)).To(BeTrue(), in)
		}
	})

	It("agrees with the Python on every payload_text case", func() {
		cases := load[struct {
			Label string         `json:"label"`
			Item  map[string]any `json:"item"`
			Out   string         `json:"out"`
		}]("testdata/payload_text.json")
		Expect(len(cases)).To(BeNumerically(">=", 5))
		for _, c := range cases {
			Expect(cardcensus.PayloadText(c.Item)).To(Equal(c.Out), c.Label)
		}
	})

	It("agrees with the Python on every percentile case, nearest-rank", func() {
		cases := load[struct {
			Label    string    `json:"label"`
			Values   []float64 `json:"values"`
			Fraction float64   `json:"fraction"`
			Out      *float64  `json:"out"`
		}]("testdata/percentile.json")
		Expect(len(cases)).To(BeNumerically(">=", 6))
		for _, c := range cases {
			got := cardcensus.Percentile(c.Values, c.Fraction)
			if c.Out == nil {
				Expect(got).To(BeNil(), c.Label)
				continue
			}
			Expect(got).NotTo(BeNil(), c.Label)
			Expect(*got).To(Equal(*c.Out), c.Label)
		}
	})

	It("takes the nearest rank, never an interpolated one", func() {
		values := []float64{1, 2, 3, 4, 5, 6, 7, 8, 9, 10}
		got := cardcensus.Percentile(values, 0.9)
		Expect(got).NotTo(BeNil())
		Expect(*got).To(Equal(float64(9)),
			"an interpolated p90 would name a latency no request had")
	})
})

var _ = Describe("the remaining pure readers", func() {
	It("agrees with the Python on every items_of case", func() {
		cases := load[struct {
			Label   string `json:"label"`
			Payload any    `json:"payload"`
			N       int    `json:"n"`
		}]("testdata/items_of.json")
		Expect(len(cases)).To(BeNumerically(">=", 6))
		for _, c := range cases {
			Expect(cardcensus.ItemsOf(c.Payload)).To(HaveLen(c.N), c.Label)
		}
	})

	It("agrees with the Python on every answerer_surface case", func() {
		cases := load[struct {
			In  *string `json:"in"`
			Out string  `json:"out"`
		}]("testdata/answerer_surface.json")
		Expect(len(cases)).To(BeNumerically(">=", 8))
		for _, c := range cases {
			item := map[string]any{}
			if c.In != nil {
				item["answered_by"] = *c.In
			}
			Expect(cardcensus.AnswererSurface(item)).To(Equal(c.Out), c.Out)
		}
	})

	It("agrees with the Python on every wait_seconds case", func() {
		cases := load[struct {
			Label string         `json:"label"`
			Item  map[string]any `json:"item"`
			Out   *float64       `json:"out"`
		}]("testdata/wait_seconds.json")
		Expect(len(cases)).To(BeNumerically(">=", 5))
		for _, c := range cases {
			got := cardcensus.WaitSeconds(c.Item)
			if c.Out == nil {
				Expect(got).To(BeNil(), c.Label)
				continue
			}
			Expect(got).NotTo(BeNil(), c.Label)
			Expect(*got).To(Equal(*c.Out), c.Label)
		}
	})

	It("clamps a negative wait at zero rather than reporting it", func() {
		got := cardcensus.WaitSeconds(map[string]any{
			"asked_at": "2026-12-13T20:01:00Z", "answered_at": "2026-12-13T20:00:00Z",
		})
		Expect(got).NotTo(BeNil())
		Expect(*got).To(Equal(0.0),
			"a negative wait would drag an average down and hide a real slow card")
	})
})
