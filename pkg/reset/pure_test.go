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

var _ = ginkgo.Describe("the reset I/O helpers", func() {
	ginkgo.It("reads JSON as an empty object on every failure", func() {
		dir := ginkgo.GinkgoT().TempDir()
		gomega.Expect(reset.ReadJSON(filepath.Join(dir, "absent.json"))).To(gomega.BeEmpty())

		bad := filepath.Join(dir, "bad.json")
		gomega.Expect(os.WriteFile(bad, []byte("not json"), 0o644)).To(gomega.BeNil())
		gomega.Expect(reset.ReadJSON(bad)).To(gomega.BeEmpty())

		arr := filepath.Join(dir, "arr.json")
		gomega.Expect(os.WriteFile(arr, []byte("[1,2]"), 0o644)).To(gomega.BeNil())
		gomega.Expect(reset.ReadJSON(arr)).To(gomega.BeEmpty())

		good := filepath.Join(dir, "good.json")
		gomega.Expect(os.WriteFile(good, []byte(`{"digest":"x"}`), 0o644)).To(gomega.BeNil())
		gomega.Expect(reset.ReadJSON(good)["digest"]).To(gomega.Equal("x"))
	})

	ginkgo.It("writes JSON atomically and round-trips it", func() {
		dir := ginkgo.GinkgoT().TempDir()
		path := filepath.Join(dir, "nested", "state.json")
		gomega.Expect(reset.WriteJSON(path, map[string]any{"digest": "reset-1"})).To(gomega.BeNil())
		gomega.Expect(reset.ReadJSON(path)["digest"]).To(gomega.Equal("reset-1"))
		_, err := os.Stat(path + ".tmp")
		gomega.Expect(os.IsNotExist(err)).To(gomega.BeTrue(), "the tmp file must not survive")
	})

	ginkgo.It("resolves a topic page before a goal page", func() {
		dir := ginkgo.GinkgoT().TempDir()
		gomega.Expect(os.MkdirAll(filepath.Join(dir, "23 Topics"), 0o755)).To(gomega.BeNil())
		gomega.Expect(os.MkdirAll(filepath.Join(dir, "24 Goals"), 0o755)).To(gomega.BeNil())
		gomega.Expect(os.WriteFile(filepath.Join(dir, "23 Topics", "Both.md"), []byte("x"), 0o644)).To(gomega.BeNil())
		gomega.Expect(os.WriteFile(filepath.Join(dir, "24 Goals", "Both.md"), []byte("x"), 0o644)).To(gomega.BeNil())
		gomega.Expect(os.WriteFile(filepath.Join(dir, "24 Goals", "Only Goal.md"), []byte("x"), 0o644)).To(gomega.BeNil())

		cfg := reset.VaultConfig{Path: dir, TopicsDir: "23 Topics", GoalsDir: "24 Goals"}
		branch, _ := reset.PageFor("Both", cfg)
		gomega.Expect(branch).To(gomega.Equal("topic"), "a name in both resolves to the topic")
		branch, _ = reset.PageFor("Only Goal", cfg)
		gomega.Expect(branch).To(gomega.Equal("goal"))
		branch, path := reset.PageFor("Absent", cfg)
		gomega.Expect(branch).To(gomega.BeEmpty())
		gomega.Expect(path).To(gomega.BeEmpty())
	})

	ginkgo.It("reads the task status from the frontmatter only", func() {
		dir := ginkgo.GinkgoT().TempDir()
		page := filepath.Join(dir, "t.md")
		gomega.Expect(os.WriteFile(page, []byte("---\nstatus: in_progress\nphase: execution\n---\nbody\n"), 0o644)).To(gomega.BeNil())
		gomega.Expect(reset.TaskStatus(page)).To(gomega.Equal("in_progress"))

		quoted := filepath.Join(dir, "q.md")
		gomega.Expect(os.WriteFile(quoted, []byte("---\ntitle: x\n---\n# Progress\nstatus: completed\n"), 0o644)).To(gomega.BeNil())
		gomega.Expect(reset.TaskStatus(quoted)).To(gomega.BeEmpty(), "a status in Progress is not the task's state")
	})
})
