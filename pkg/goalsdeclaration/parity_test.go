// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package goalsdeclaration_test

import (
	"bufio"
	"encoding/json"
	"os"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"

	"github.com/bborbe/claude-supervisor/pkg/goalsdeclaration"
)

// goalNamesCase is one row of testdata/goal_names_golden.tsv. The file is captured from
// scripts/goals-declaration.py (goal_names) before the script is deleted, so the Go port is
// asserted against the Python's own output rather than a hand-written expectation.
type goalNamesCase struct {
	Name        string   `json:"name"`
	Frontmatter string   `json:"frontmatter"`
	Want        []string `json:"want"`
}

func readGoalNamesGolden() []goalNamesCase {
	f, err := os.Open("testdata/goal_names_golden.tsv")
	gomega.Expect(err).NotTo(gomega.HaveOccurred())
	defer f.Close()

	var cases []goalNamesCase
	scanner := bufio.NewScanner(f)
	scanner.Buffer(make([]byte, 0, 64*1024), 1024*1024)
	for scanner.Scan() {
		var c goalNamesCase
		gomega.Expect(json.Unmarshal(scanner.Bytes(), &c)).To(gomega.Succeed())
		cases = append(cases, c)
	}
	gomega.Expect(scanner.Err()).NotTo(gomega.HaveOccurred())
	gomega.Expect(cases).NotTo(gomega.BeEmpty(), "the golden file must not be empty")
	return cases
}

var _ = ginkgo.Describe("GoalNames parity with scripts/goals-declaration.py", func() {
	for _, c := range readGoalNamesGolden() {
		c := c
		ginkgo.It(c.Name, func() {
			got := goalsdeclaration.GoalNames(c.Frontmatter)
			if len(c.Want) == 0 {
				// The Python returns `[]`; GoalNames deliberately returns nil for
				// "declares nothing" (goalsdeclaration.go:62, :98). Both are len 0 and
				// every caller tests length, so the parity claim is emptiness, not the
				// slice header.
				gomega.Expect(got).To(gomega.BeEmpty())
				return
			}
			gomega.Expect(got).To(gomega.Equal(c.Want))
		})
	}
})
