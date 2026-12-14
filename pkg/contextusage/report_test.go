// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package contextusage_test

import (
	"bytes"
	"encoding/json"
	"os"
	"strconv"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/bborbe/claude-supervisor/pkg/contextusage"
)

const fixedNow = 1_800_000_000.0

type reportCase struct {
	Label    string                    `json:"label"`
	Argv     []string                  `json:"argv"`
	Ctx      map[string]map[string]any `json:"ctx"`
	Live     []string                  `json:"live"`
	Sessions []string                  `json:"sessions"`
	Out      string                    `json:"out"`
	Code     int                       `json:"code"`
}

func loadReportCases() []reportCase {
	raw, err := os.ReadFile("testdata/report.json")
	Expect(err).To(BeNil())
	var cases []reportCase
	Expect(json.Unmarshal(raw, &cases)).To(BeNil())
	return cases
}

func toSet(ids []string) map[string]bool {
	if ids == nil {
		return nil
	}
	set := map[string]bool{}
	for _, id := range ids {
		set[id] = true
	}
	return set
}

var _ = Describe("context-usage report parity", func() {
	It("renders every captured arm byte for byte", func() {
		cases := loadReportCases()
		Expect(cases).NotTo(BeEmpty())

		// The fixture must discriminate: the empty arm and a multi-row arm both appear.
		lines := map[int]bool{}
		for _, c := range cases {
			lines[len(c.Out)] = true
		}
		Expect(len(lines)).To(BeNumerically(">=", 4), "the arms must differ in size")

		for _, c := range cases {
			opts := contextusage.Options{Threshold: 70}
			for i := 0; i < len(c.Argv); i++ {
				switch c.Argv[i] {
				case "--compactable":
					opts.Compactable = true
				case "--threshold-tokens":
					v, err := strconv.ParseFloat(c.Argv[i+1], 64)
					Expect(err).To(BeNil())
					opts.Tokens = &v
					i++
				case "--over":
					v, err := strconv.ParseFloat(c.Argv[i+1], 64)
					Expect(err).To(BeNil())
					opts.Over = &v
					i++
				}
			}
			rows := contextusage.BuildRows(contextusage.RowDeps{
				Context: c.Ctx, Needs: map[string]map[string]any{
					"aaaa1111-0000-0000-0000-000000000001": {"kind": "permission", "detail": "needs input"},
				},
				Tools: map[string]map[string]any{},
				Live:  toSet(c.Live), Sessions: toSet(c.Sessions),
				Self: "zzzz9999-0000-0000-0000-000000000009",
			})
			var out bytes.Buffer
			Expect(contextusage.Render(&out, rows, opts, toSet(c.Live), toSet(c.Sessions), fixedNow)).
				To(Equal(c.Code), c.Label)
			Expect(out.String()).To(Equal(c.Out), c.Label)
		}
	})
})
