// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package workerquestion_test

import (
	"encoding/json"
	"os"
	"path/filepath"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"

	"github.com/bborbe/claude-supervisor/pkg/workerquestion"
)

var _ = ginkgo.Describe("the answer matcher", func() {
	ginkgo.It("strips prefixes and picks option labels the way the Python did", func() {
		data, err := os.ReadFile(filepath.Join("testdata", "answers.json"))
		gomega.Expect(err).To(gomega.BeNil())
		var fixture struct {
			AnswerText []struct {
				In  *string `json:"in"`
				Out string  `json:"out"`
			} `json:"answer_text"`
			PickOptions []struct {
				Answer  string   `json:"answer"`
				Options []string `json:"options"`
				Multi   bool     `json:"multi"`
				Out     []string `json:"out"`
			} `json:"pick_options"`
		}
		gomega.Expect(json.Unmarshal(data, &fixture)).To(gomega.BeNil())
		gomega.Expect(fixture.AnswerText).NotTo(gomega.BeEmpty())
		gomega.Expect(fixture.PickOptions).NotTo(gomega.BeEmpty())

		for _, c := range fixture.AnswerText {
			in := ""
			if c.In != nil {
				in = *c.In
			}
			gomega.Expect(workerquestion.AnswerText(in)).To(
				gomega.Equal(c.Out),
				"answer_text(%q)", in,
			)
		}

		for _, c := range fixture.PickOptions {
			got := workerquestion.PickOptions(c.Answer, c.Options, c.Multi)
			want := c.Out
			if len(want) == 0 {
				gomega.Expect(got).To(gomega.BeEmpty(), "pick_options(%q, %v, %v)", c.Answer, c.Options, c.Multi)
				continue
			}
			gomega.Expect(got).To(
				gomega.Equal(want),
				"pick_options(%q, %v, %v)", c.Answer, c.Options, c.Multi,
			)
		}
	})

	ginkgo.It("treats a comma as the end of a negation's scope", func() {
		options := []string{"feat/a", "feat/b"}
		gomega.Expect(workerquestion.PickOptions("do not use feat/b", options, false)).To(gomega.BeEmpty())
		gomega.Expect(workerquestion.PickOptions("not sure, feat/b", options, false)).To(
			gomega.Equal([]string{"feat/b"}),
		)
	})

	ginkgo.It("never matches a label inside a longer word", func() {
		options := []string{"feat/a"}
		gomega.Expect(workerquestion.PickOptions("option: xfeat/a", options, false)).To(gomega.BeEmpty())
		gomega.Expect(workerquestion.PickOptions("option: feat/a-extra", options, false)).To(gomega.BeEmpty())
	})
})
