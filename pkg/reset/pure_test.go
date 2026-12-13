// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package reset_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"

	"github.com/bborbe/claude-supervisor/pkg/reset"
)

func TestReset(t *testing.T) {
	gomega.RegisterFailHandler(ginkgo.Fail)
	ginkgo.RunSpecs(t, "reset helpers")
}

var _ = ginkgo.Describe("the reset helpers", func() {
	ginkgo.It("slugs and reads members the way the Python did", func() {
		data, err := os.ReadFile(filepath.Join("testdata", "pure.json"))
		gomega.Expect(err).To(gomega.BeNil())
		var fixture struct {
			Slug []struct {
				In  string `json:"in"`
				Out string `json:"out"`
			} `json:"slug"`
			MembersOf []struct {
				Name string   `json:"name"`
				Page string   `json:"page"`
				Out  []string `json:"out"`
			} `json:"members_of"`
		}
		gomega.Expect(json.Unmarshal(data, &fixture)).To(gomega.BeNil())
		gomega.Expect(fixture.Slug).NotTo(gomega.BeEmpty())
		gomega.Expect(fixture.MembersOf).NotTo(gomega.BeEmpty())

		// ⚠️ Assert the spread before trusting the loop: a fixture whose every expectation is
		// the same value passes against a port that returns that constant.
		distinct := map[string]struct{}{}
		for _, c := range fixture.Slug {
			distinct[c.Out] = struct{}{}
			gomega.Expect(reset.Slug(c.In)).To(gomega.Equal(c.Out), "slug(%q)", c.In)
		}
		gomega.Expect(len(distinct)).To(gomega.BeNumerically(">", 1), "the slug fixture must not be constant")

		memberSpread := map[int]struct{}{}
		for _, c := range fixture.MembersOf {
			memberSpread[len(c.Out)] = struct{}{}
			got := reset.MembersOfText(c.Page)
			if len(c.Out) == 0 {
				gomega.Expect(got).To(gomega.BeEmpty(), "members_of(%s)", c.Name)
				continue
			}
			gomega.Expect(got).To(gomega.Equal(c.Out), "members_of(%s)", c.Name)
		}
		gomega.Expect(len(memberSpread)).To(gomega.BeNumerically(">", 1), "the members_of fixture must not be constant")
	})

	ginkgo.It("keeps ### notes inside the section but stops at ##", func() {
		text := "## Goals\n- [[A]]\n### note\n- [[B]]\n## End\n- [[C]]\n"
		gomega.Expect(reset.MembersOfText(text)).To(gomega.Equal([]string{"A", "B"}))
	})
})
