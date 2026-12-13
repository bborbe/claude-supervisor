// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package rebaseagent_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"

	"github.com/bborbe/claude-supervisor/pkg/rebaseagent"
)

func TestRebaseAgent(t *testing.T) {
	gomega.RegisterFailHandler(ginkgo.Fail)
	ginkgo.RunSpecs(t, "rebase-agent helpers")
}

var _ = ginkgo.Describe("the rebase helpers", func() {
	ginkgo.It("matches the Python on the captured cases", func() {
		data, err := os.ReadFile(filepath.Join("testdata", "pure.json"))
		gomega.Expect(err).To(gomega.BeNil())
		var fixture struct {
			NeedsRebase []struct {
				PR  map[string]any `json:"pr"`
				Out bool           `json:"out"`
			} `json:"needs_rebase"`
			ProdPinReason []struct {
				PR      map[string]any `json:"pr"`
				Changed []string       `json:"changed"`
				Out     *string        `json:"out"`
			} `json:"prod_pin_reason"`
			UnreleasedHeadingIndex []struct {
				Lines []string `json:"lines"`
				Out   *int     `json:"out"`
			} `json:"unreleased_heading_index"`
			InsertBullets []struct {
				Text    string   `json:"text"`
				Bullets []string `json:"bullets"`
				Out     string   `json:"out"`
			} `json:"insert_bullets"`
		}
		gomega.Expect(json.Unmarshal(data, &fixture)).To(gomega.BeNil())
		gomega.Expect(fixture.InsertBullets).NotTo(gomega.BeEmpty())

		for _, c := range fixture.NeedsRebase {
			gomega.Expect(rebaseagent.NeedsRebase(prOf(c.PR))).To(gomega.Equal(c.Out), "needs_rebase(%v)", c.PR)
		}
		for _, c := range fixture.ProdPinReason {
			got := rebaseagent.ProdPinReason(prOf(c.PR), c.Changed)
			if c.Out == nil {
				gomega.Expect(got).To(gomega.BeEmpty(), "prod_pin_reason(%v)", c.PR)
				continue
			}
			gomega.Expect(got).To(gomega.Equal(*c.Out), "prod_pin_reason(%v)", c.PR)
		}
		for _, c := range fixture.UnreleasedHeadingIndex {
			got := rebaseagent.UnreleasedHeadingIndex(c.Lines)
			if c.Out == nil {
				gomega.Expect(got).To(gomega.Equal(-1), "unreleased_heading_index(%v)", c.Lines)
				continue
			}
			gomega.Expect(got).To(gomega.Equal(*c.Out), "unreleased_heading_index(%v)", c.Lines)
		}
		for _, c := range fixture.InsertBullets {
			got, err := rebaseagent.InsertBullets(c.Text, c.Bullets)
			if c.Out == "ERR:Refusal" {
				gomega.Expect(err).To(gomega.HaveOccurred(), "insert_bullets(%q)", c.Text)
				continue
			}
			gomega.Expect(err).To(gomega.BeNil(), "insert_bullets(%q)", c.Text)
			gomega.Expect(got).To(gomega.Equal(c.Out), "insert_bullets(%q)", c.Text)
		}
	})

	ginkgo.It("appends into an existing Unreleased and inserts above a release", func() {
		appended, err := rebaseagent.InsertBullets("## Unreleased\n\n- old\n\n## v1\n", []string{"- new"})
		gomega.Expect(err).To(gomega.BeNil())
		gomega.Expect(appended).To(gomega.ContainSubstring("- old\n- new"))
		gomega.Expect(appended).NotTo(gomega.ContainSubstring("## Unreleased\n## v1"))

		inserted, err := rebaseagent.InsertBullets("## v1\n\n- old\n", []string{"- new"})
		gomega.Expect(err).To(gomega.BeNil())
		gomega.Expect(inserted).To(gomega.HavePrefix("## Unreleased"))
		gomega.Expect(inserted).To(gomega.ContainSubstring("- old"), "the release's bullets are preserved")
	})
})

// prOf decodes a fixture PR object into the Go shape.
func prOf(m map[string]any) rebaseagent.PullRequest {
	field := func(key string) string {
		value, _ := m[key].(string)
		return value
	}
	return rebaseagent.PullRequest{
		Title:            field("title"),
		HeadRefName:      field("headRefName"),
		MergeStateStatus: field("mergeStateStatus"),
		Mergeable:        field("mergeable"),
	}
}
