// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package ownership_test

import (
	"bufio"
	"encoding/json"
	"os"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"

	"github.com/bborbe/claude-supervisor/pkg/ownership"
)

// goalsCase is one row of testdata/owner_goals_golden.jsonl, captured from
// scripts/owner.py (goals_section, declares) before the script is deleted.
type goalsCase struct {
	Fn   string   `json:"fn"`
	Name string   `json:"name"`
	In   string   `json:"in"`
	Goal string   `json:"goal"`
	Want []string `json:"want"`
	Yes  bool     `json:"yes"`
}

func readGoalsGolden() []goalsCase {
	f, err := os.Open("testdata/owner_goals_golden.jsonl")
	gomega.Expect(err).NotTo(gomega.HaveOccurred())
	defer f.Close()

	var cases []goalsCase
	scanner := bufio.NewScanner(f)
	scanner.Buffer(make([]byte, 0, 64*1024), 1024*1024)
	for scanner.Scan() {
		var c goalsCase
		gomega.Expect(json.Unmarshal(scanner.Bytes(), &c)).To(gomega.Succeed())
		cases = append(cases, c)
	}
	gomega.Expect(scanner.Err()).NotTo(gomega.HaveOccurred())
	gomega.Expect(cases).NotTo(gomega.BeEmpty(), "the golden file must not be empty")
	return cases
}

var _ = ginkgo.Describe("goals parity with scripts/owner.py", func() {
	for _, c := range readGoalsGolden() {
		c := c
		ginkgo.It(c.Fn+": "+c.Name, func() {
			switch c.Fn {
			case "goals_section":
				gomega.Expect(ownership.GoalsSection(c.In)).To(gomega.Equal(c.Want))
			case "declares":
				gomega.Expect(ownership.Declares(c.In, c.Goal)).To(gomega.Equal(c.Yes))
			default:
				ginkgo.Fail("unknown golden function: " + c.Fn)
			}
		})
	}
})
