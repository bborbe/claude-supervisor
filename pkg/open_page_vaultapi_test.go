// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"context"
	"os"
	"path/filepath"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

// openPageIndex is a fake VaultScopedTaskLister over in-memory rows and records.
type openPageIndex struct {
	rows      map[string][]VaultAPIRow
	record    map[string]VaultAPIPage
	err       error
	pageCalls int
}

func (f *openPageIndex) ListVault(
	_ context.Context,
	kind, _ string,
) ([]VaultAPIRow, error) {
	if f.err != nil {
		return nil, f.err
	}
	return f.rows[kind], nil
}

func (f *openPageIndex) Page(
	_ context.Context,
	kind, id, _ string,
) (VaultAPIPage, error) {
	f.pageCalls++
	if f.err != nil {
		return VaultAPIPage{}, f.err
	}
	return f.record[kind+"/"+id], nil
}

var _ = ginkgo.Describe("readOpenPage", func() {
	ctx := context.Background()

	ginkgo.It("takes a task's fields from the list projection, not from the record endpoint", func() {
		dir := ginkgo.GinkgoT().TempDir()
		index := &openPageIndex{
			rows: map[string][]VaultAPIRow{
				"task": {{
					ID:         "id-1",
					Title:      "Index Task",
					Vault:      "v1",
					Path:       "25 Tasks/Index Task.md",
					Role:       "agent",
					Mode:       "headless",
					SessionID:  "11111111-2222-3333-4444-555555555555",
					Flag:       true,
					FlagSetBy:  "operator",
					Status:     "in_progress",
					DeferDate:  "2099-01-01",
					Running:    false,
					RunningSet: true,
					GoalLoop:   true,
					Target:     "local",
					Shipping:   true,
				}},
			},
			// The record endpoint's map deliberately disagrees: the row's typed
			// values must win and the record endpoint must not be consulted at all.
			record: map[string]VaultAPIPage{
				"task/id-1": {Frontmatter: map[string]any{
					"role":     "human",
					"shipping": false,
				}},
			},
		}
		vault := Vault{Name: "v1", Path: dir}

		page := readOpenPage(ctx, index, vault, OpenKindTask, "Index Task")

		gomega.Expect(page.Found).To(gomega.BeTrue())
		gomega.Expect(page.Path).To(gomega.Equal(filepath.Join(dir, "25 Tasks", "Index Task.md")))
		gomega.Expect(page.Fields["role"]).To(gomega.Equal("agent"))
		gomega.Expect(page.Fields["mode"]).To(gomega.Equal("headless"))
		gomega.Expect(page.Fields["claude_session_id"]).To(gomega.Equal("11111111-2222-3333-4444-555555555555"))
		gomega.Expect(page.Fields["flag"]).To(gomega.Equal("true"))
		gomega.Expect(page.Fields["flag_set_by"]).To(gomega.Equal("operator"))
		gomega.Expect(page.Fields["status"]).To(gomega.Equal("in_progress"))
		gomega.Expect(page.Fields["defer_date"]).To(gomega.Equal("2099-01-01"))
		gomega.Expect(page.Fields["running"]).To(gomega.Equal("false"))
		gomega.Expect(page.Fields["goal_loop"]).To(gomega.Equal("true"))
		gomega.Expect(page.Fields["target"]).To(gomega.Equal("local"))
		gomega.Expect(page.Fields["shipping"]).To(gomega.Equal("true"))
		gomega.Expect(index.pageCalls).To(gomega.BeZero())
	})

	ginkgo.It("leaves a task's running absent when the row never carried the key", func() {
		index := &openPageIndex{
			rows: map[string][]VaultAPIRow{
				"task": {{ID: "t1", Title: "Plain Task", Vault: "v1"}},
			},
		}

		page := readOpenPage(ctx, index, Vault{Name: "v1"}, OpenKindTask, "Plain Task")

		gomega.Expect(page.Found).To(gomega.BeTrue())
		_, present := page.Fields["running"]
		gomega.Expect(present).To(gomega.BeFalse())
	})

	ginkgo.It("ignores a page the disk carries when the index does not serve it", func() {
		dir := ginkgo.GinkgoT().TempDir()
		gomega.Expect(os.MkdirAll(filepath.Join(dir, "25 Tasks"), 0o755)).To(gomega.Succeed())
		gomega.Expect(os.WriteFile(
			filepath.Join(dir, "25 Tasks", "Disk Task.md"),
			[]byte("---\nrole: agent\n---\n"), 0o600,
		)).To(gomega.Succeed())
		index := &openPageIndex{}

		page := readOpenPage(ctx, index, Vault{Name: "v1", Path: dir}, OpenKindTask, "Disk Task")

		gomega.Expect(page.Found).To(gomega.BeFalse())
	})

	ginkgo.It("takes a goal's fields from the list projection, not from the disk", func() {
		dir := ginkgo.GinkgoT().TempDir()
		gomega.Expect(os.MkdirAll(filepath.Join(dir, "24 Goals"), 0o755)).To(gomega.Succeed())
		gomega.Expect(os.WriteFile(
			filepath.Join(dir, "24 Goals", "Index Goal.md"),
			[]byte("---\nrole: human\nmode: tab\nrunning: false\n---\n"), 0o600,
		)).To(gomega.Succeed())
		index := &openPageIndex{
			rows: map[string][]VaultAPIRow{
				"goal": {{
					ID:         "g1",
					Title:      "Index Goal",
					Vault:      "v1",
					Path:       "24 Goals/Index Goal.md",
					Role:       "agent",
					Mode:       "headless",
					Flag:       true,
					FlagSetBy:  "operator",
					Running:    true,
					RunningSet: true,
					DeferDate:  "2099-01-01",
				}},
			},
		}

		page := readOpenPage(ctx, index, Vault{Name: "v1", Path: dir}, OpenKindGoal, "Index Goal")

		gomega.Expect(page.Found).To(gomega.BeTrue())
		gomega.Expect(page.Fields["role"]).To(gomega.Equal("agent"))
		gomega.Expect(page.Fields["mode"]).To(gomega.Equal("headless"))
		gomega.Expect(page.Fields["flag"]).To(gomega.Equal("true"))
		gomega.Expect(page.Fields["flag_set_by"]).To(gomega.Equal("operator"))
		gomega.Expect(page.Fields["running"]).To(gomega.Equal("true"))
		gomega.Expect(page.Fields["defer_date"]).To(gomega.Equal("2099-01-01"))
	})

	ginkgo.It("leaves running absent when the page never carried the key", func() {
		index := &openPageIndex{
			rows: map[string][]VaultAPIRow{
				"goal": {{ID: "g2", Title: "Legacy Goal", Vault: "v1"}},
			},
		}

		page := readOpenPage(ctx, index, Vault{Name: "v1"}, OpenKindGoal, "Legacy Goal")

		gomega.Expect(page.Found).To(gomega.BeTrue())
		_, present := page.Fields["running"]
		gomega.Expect(present).To(gomega.BeFalse())
	})
})
