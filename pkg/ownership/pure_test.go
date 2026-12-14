// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package ownership_test

import (
	"bufio"
	"encoding/json"
	"os"
	"testing"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"

	"github.com/bborbe/claude-supervisor/pkg/ownership"
)

// goldenCase is one row of testdata/owner_pure_golden.jsonl, captured from
// scripts/owner.py before the script is deleted.
type goldenCase struct {
	Fn   string `json:"fn"`
	Name string `json:"name"`
	In   string `json:"in"`
	Key  string `json:"key"`
	Want string `json:"want"`
}

func TestOwnership(t *testing.T) {
	gomega.RegisterFailHandler(ginkgo.Fail)
	ginkgo.RunSpecs(t, "Ownership Suite")
}

func readGolden() []goldenCase {
	f, err := os.Open("testdata/owner_pure_golden.jsonl")
	gomega.Expect(err).NotTo(gomega.HaveOccurred())
	defer f.Close()

	var cases []goldenCase
	scanner := bufio.NewScanner(f)
	scanner.Buffer(make([]byte, 0, 64*1024), 1024*1024)
	for scanner.Scan() {
		var c goldenCase
		gomega.Expect(json.Unmarshal(scanner.Bytes(), &c)).To(gomega.Succeed())
		cases = append(cases, c)
	}
	gomega.Expect(scanner.Err()).NotTo(gomega.HaveOccurred())
	gomega.Expect(cases).NotTo(gomega.BeEmpty(), "the golden file must not be empty")
	return cases
}

var _ = ginkgo.Describe("parity with scripts/owner.py", func() {
	for _, c := range readGolden() {
		c := c
		ginkgo.It(c.Fn+": "+c.Name, func() {
			switch c.Fn {
			case "frontmatter":
				gomega.Expect(ownership.Frontmatter(c.In)).To(gomega.Equal(c.Want))
			case "scalar":
				gomega.Expect(ownership.Scalar(c.In, c.Key)).To(gomega.Equal(c.Want))
			case "page_session_id":
				gomega.Expect(ownership.PageSessionID(c.In)).To(gomega.Equal(c.Want))
			default:
				ginkgo.Fail("unknown golden function: " + c.Fn)
			}
		})
	}
})
