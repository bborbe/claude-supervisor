// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package goalsdeclaration_test

import (
	"encoding/json"
	"os"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"

	"github.com/bborbe/claude-supervisor/pkg/goalsdeclaration"
)

// portedCase is one row of testdata/goal_names_ported*.json — the fixture set captured
// from scripts/goals-declaration.py while porting `reset.py`.
//
// ⚠️ These files exist because the port briefly grew a SECOND package (`pkg/goalsdecl`)
// that re-implemented this one's six helpers. Deleting the duplicate would have silently
// dropped the 23 shapes it pinned, so they are folded in here instead: one package, and
// every captured case still asserted against it.
type portedCase struct {
	Label       string   `json:"label"`
	Frontmatter string   `json:"frontmatter"`
	Expected    []string `json:"expected"`
}

func readPortedCases(path string) []portedCase {
	raw, err := os.ReadFile(path)
	gomega.Expect(err).NotTo(gomega.HaveOccurred())
	var cases []portedCase
	gomega.Expect(json.Unmarshal(raw, &cases)).To(gomega.Succeed())
	return cases
}

// expectGoalNames asserts parity on one case, treating "declares nothing" as emptiness
// rather than a slice header.
//
// The Python returns `[]` and GoalNames returns nil for the same three states (absent key,
// empty value, only-phantom items) — a deliberate divergence recorded at
// goalsdeclaration.go:62 and :98, and the same normalisation parity_test.go applies. Every
// caller tests length, so the parity claim is emptiness, not the header.
func expectGoalNames(c portedCase) {
	got := goalsdeclaration.GoalNames(c.Frontmatter)
	if len(c.Expected) == 0 {
		gomega.Expect(got).To(gomega.BeEmpty(), c.Label)
		return
	}
	gomega.Expect(got).To(gomega.Equal(c.Expected), c.Label)
}

var _ = ginkgo.Describe("GoalNames parity with the ported reset.py fixture set", func() {
	ginkgo.It("agrees on every case captured before reset.py was deleted", func() {
		cases := readPortedCases("testdata/goal_names_ported.json")
		gomega.Expect(len(cases)).To(gomega.BeNumerically(">=", 13))

		// Assert the fixture's OWN spread before trusting the loop: a fixture whose every
		// expectation is the same constant passes against a port that returns that constant.
		distinct := map[string]bool{}
		for _, c := range cases {
			encoded, _ := json.Marshal(c.Expected)
			distinct[string(encoded)] = true
		}
		gomega.Expect(len(distinct)).To(gomega.BeNumerically(">=", 7),
			"the fixture must discriminate; 7 distinct outputs were captured")

		for _, c := range cases {
			expectGoalNames(c)
		}
	})

	ginkgo.It("agrees on the extra shapes the first fixture omitted", func() {
		// ⚠️ These are the shapes the FIRST fixture missed, which let a diverging port stay
		// green: empty spellings, dedup, the '' unescape, a per-item empty, and a key that
		// is not at line start.
		cases := readPortedCases("testdata/goal_names_ported_extra.json")
		gomega.Expect(len(cases)).To(gomega.BeNumerically(">=", 10))
		for _, c := range cases {
			expectGoalNames(c)
		}
	})
})
