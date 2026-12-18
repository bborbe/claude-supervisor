// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package progresswindow_test

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"

	"github.com/bborbe/claude-supervisor/pkg/progresswindow"
)

func TestProgressWindow(t *testing.T) {
	gomega.RegisterFailHandler(ginkgo.Fail)
	ginkgo.RunSpecs(t, "progress-window suite")
}

func anchorText(sc, dod, progress, outOfScope, tasks []string) string {
	lines := make([]string, 0, 16+len(sc)+len(dod)+len(progress)+len(outOfScope)+len(tasks))
	lines = append(lines,
		"---", "goals:", "    - '[[The Goal]]'", "---", "Tags: [[Task]]", "", "---", "",
		"Summary line.", "", "# Success Criteria", "",
	)
	for _, line := range sc {
		lines = append(lines, "- "+line)
	}
	lines = append(lines, "", "# Definition of Done", "")
	for _, line := range dod {
		lines = append(lines, "- "+line)
	}
	lines = append(lines, "", "# Tasks", "")
	lines = append(lines, tasks...)
	lines = append(lines, "", "# Out of Scope", "")
	for _, line := range outOfScope {
		lines = append(lines, "- "+line)
	}
	lines = append(lines, "", "# Progress", "")
	lines = append(lines, progress...)
	lines = append(lines, "")
	return joinLines(lines)
}

func joinLines(lines []string) string {
	out := ""
	for i, line := range lines {
		if i > 0 {
			out += "\n"
		}
		out += line
	}
	return out
}

var _ = ginkgo.Describe("progress-window helpers", func() {
	ginkgo.It("parses and formats timestamps", func() {
		stamp, err := progresswindow.ParseTS("2026-10-18T12:00:00Z")
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(progresswindow.ISO(*stamp)).To(gomega.Equal("2026-10-18T12:00:00Z"))
		ms, err := progresswindow.ParseTS(float64(time.Date(2026, 10, 18, 12, 0, 0, 0, time.UTC).UnixMilli()))
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(progresswindow.ISO(*ms)).To(gomega.Equal("2026-10-18T12:00:00Z"))
		none, err := progresswindow.ParseTS(nil)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(none).To(gomega.BeNil())
		_, err = progresswindow.ParseTS("not a time")
		gomega.Expect(err).To(gomega.HaveOccurred())
	})

	ginkgo.It("reads sections and boxes", func() {
		text := anchorText(
			[]string{"[ ] SC1: first criterion", "[ ] SC2: second criterion"},
			[]string{"[ ] make precommit green"},
			nil, nil, []string{"- [ ] do the work"})
		boxes := progresswindow.Boxes(text)
		gomega.Expect(boxes.Order).To(gomega.Equal([]string{"SC1", "SC2", "DoD1"}))
		box, ok := boxes.Get("SC1")
		gomega.Expect(ok).To(gomega.BeTrue())
		gomega.Expect(box.Checked).To(gomega.BeFalse())
		gomega.Expect(box.Text).To(gomega.Equal("SC1: first criterion"))
		checked := progresswindow.Boxes(anchorText(
			[]string{"[x] SC1: first criterion"}, []string{"[X] done"}, nil, nil, nil))
		first, _ := checked.Get("SC1")
		gomega.Expect(first.Checked).To(gomega.BeTrue())
		dod, _ := checked.Get("DoD1")
		gomega.Expect(dod.Checked).To(gomega.BeTrue())
	})

	ginkgo.It("groups added progress entries", func() {
		before := []string{"- old line", "- old line"}
		after := []string{"- old line", "- new one", "  continuation", "- old line", "- second entry"}
		entries := progresswindow.AddedEntries(before, after)
		gomega.Expect(entries).To(gomega.Equal([]string{
			"- new one\n  continuation", "- second entry"}))
	})

	ginkgo.It("reads frontmatter goals and goal links", func() {
		vault := ginkgo.GinkgoT().TempDir()
		goalDir := filepath.Join(vault, "24 Goals")
		gomega.Expect(os.MkdirAll(goalDir, 0o755)).To(gomega.Succeed())
		gomega.Expect(os.WriteFile(filepath.Join(goalDir, "The Goal.md"),
			[]byte("# Tasks\n\n- [ ] [[T]] — closes SC2: worker tier\n"), 0o644)).To(gomega.Succeed())
		text := anchorText(nil, nil, nil, nil, nil)
		gomega.Expect(progresswindow.FrontmatterGoals(text)).To(gomega.Equal([]string{"The Goal"}))
		gomega.Expect(progresswindow.GoalLinks(vault, "T", text)).To(gomega.Equal([]string{"SC2"}))
	})

	ginkgo.It("reads scope paths and rules out movement under them", func() {
		text := anchorText(nil, nil, nil,
			[]string{"- `src/legacy/` — not this task"}, nil)
		ruled := progresswindow.ScopePaths(text)
		gomega.Expect(ruled).To(gomega.Equal([]string{"src/legacy/"}))
		gomega.Expect(progresswindow.RuledOut([]string{"src/legacy/old.py"}, ruled)).To(gomega.BeTrue())
		gomega.Expect(progresswindow.RuledOut([]string{"src/new/old.py"}, ruled)).To(gomega.BeFalse())
		gomega.Expect(progresswindow.RuledOut([]string{"src/legacy/old.py"}, nil)).To(gomega.BeFalse())
		noPaths := anchorText(nil, nil, nil, nil, nil)
		gomega.Expect(progresswindow.ScopePaths(noPaths)).To(gomega.BeEmpty())
	})

	ginkgo.It("detects operator-gate markers", func() {
		prod := progresswindow.BlockedState(anchorText(nil, nil, nil, nil,
			[]string{"- [ ] ⚠️ production-touching — `launchctl kickstart -k gui/$UID/x`"}))
		gomega.Expect(prod).NotTo(gomega.BeNil())
		gomega.Expect(prod.Class).To(gomega.Equal("D"))

		pick := progresswindow.BlockedState(anchorText(nil, nil,
			[]string{"- 2026-10-18: awaiting pick — 1. ship it 2. leave it"}, nil, nil))
		gomega.Expect(pick).NotTo(gomega.BeNil())
		gomega.Expect(pick.Class).To(gomega.Equal("C"))

		ticked := progresswindow.BlockedState(anchorText(nil, nil, nil, nil,
			[]string{"- [x] ⚠️ production-touching — done"}))
		gomega.Expect(ticked).To(gomega.BeNil())

		prose := progresswindow.BlockedState(anchorText(nil, nil,
			[]string{"- 2026-10-18: shipped the pick-up flow and the auto-approve: path"}, nil, nil))
		gomega.Expect(prose).To(gomega.BeNil())
	})

	ginkgo.It("orders the stuck list by the spec's ordered key", func() {
		rows := []map[string]any{
			{"name": "blocked-most", "gate_class": "C", "open_boxes": 2, "blocks": 5, "minutes_since_ab": 90},
			{"name": "prod-gate", "gate_class": "D", "open_boxes": 4, "blocks": 0, "minutes_since_ab": 10},
			{"name": "closest", "gate_class": "C", "open_boxes": 1, "blocks": 0, "minutes_since_ab": 30},
			{"name": "oldest", "gate_class": "C", "open_boxes": 2, "blocks": 5, "minutes_since_ab": 120},
		}
		ordered := progresswindow.DriveStuckOrder(rows)
		names := make([]any, 0, len(ordered))
		for _, row := range ordered {
			names = append(names, row["name"])
		}
		gomega.Expect(names).To(gomega.Equal([]any{"prod-gate", "closest", "oldest", "blocked-most"}))
	})

	ginkgo.It("resolves a unique anchor basename under OBSIDIAN_ROOT", func() {
		root := ginkgo.GinkgoT().TempDir()
		taskDir := filepath.Join(root, "25 Tasks")
		gomega.Expect(os.MkdirAll(taskDir, 0o755)).To(gomega.Succeed())
		task := filepath.Join(taskDir, "T.md")
		gomega.Expect(os.WriteFile(task, []byte("# Task\n"), 0o644)).To(gomega.Succeed())
		ginkgo.GinkgoT().Setenv("OBSIDIAN_ROOT", root)
		resolved, err := filepath.EvalSymlinks(task)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(progresswindow.ResolveAnchor("T.md")).To(gomega.Equal(resolved))
		gomega.Expect(progresswindow.LocalHM("2026-10-18T12:00:00Z")).To(gomega.HaveLen(5))
	})
})
