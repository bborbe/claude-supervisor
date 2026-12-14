// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package goalsdecl_test

import (
	"encoding/json"
	"os"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/bborbe/claude-supervisor/pkg/goalsdecl"
)

type goalCase struct {
	Label       string   `json:"label"`
	Frontmatter string   `json:"frontmatter"`
	Expected    []string `json:"expected"`
}

func loadCases(path string) []goalCase {
	raw, err := os.ReadFile(path)
	Expect(err).To(BeNil())
	var cases []goalCase
	Expect(json.Unmarshal(raw, &cases)).To(BeNil())
	return cases
}

var _ = Describe("GoalNames", func() {
	It("agrees with the Python on every captured case", func() {
		cases := loadCases("testdata/goal_names.json")
		Expect(len(cases)).To(BeNumerically(">=", 13))

		// ⚠️ Assert the fixture's OWN spread before trusting the loop: a fixture whose every
		// expectation is the same constant passes against a port that returns that constant.
		distinct := map[string]bool{}
		for _, c := range cases {
			encoded, _ := json.Marshal(c.Expected)
			distinct[string(encoded)] = true
		}
		Expect(len(distinct)).To(BeNumerically(">=", 7),
			"the fixture must discriminate; 7 distinct outputs were captured")

		for _, c := range cases {
			Expect(goalsdecl.GoalNames(c.Frontmatter)).To(Equal(c.Expected), c.Label)
		}
	})

	It("agrees with the Python on the extra shapes the first fixture omitted", func() {
		// ⚠️ These are the shapes the FIRST fixture missed, which let a diverging port stay
		// green: empty spellings, dedup, the '' unescape, a per-item empty, and a key that
		// is not at line start. A review caught it; the fixture now pins it.
		cases := loadCases("testdata/goal_names_extra.json")
		Expect(len(cases)).To(BeNumerically(">=", 10))
		for _, c := range cases {
			Expect(goalsdecl.GoalNames(c.Frontmatter)).To(Equal(c.Expected), c.Label)
		}
	})
})
