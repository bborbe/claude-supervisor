// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package fleetreset_test

import (
	"os"
	"path/filepath"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/bborbe/claude-supervisor/pkg/fleetreset"
)

var _ = Describe("fleet-reset strip path", func() {
	var dir string

	BeforeEach(func() {
		dir = GinkgoT().TempDir()
	})

	deadState := func(dead map[string]bool) *fleetreset.LinkState {
		return &fleetreset.LinkState{
			Verdict: func(string) fleetreset.Verdict { return fleetreset.VerdictAbsent },
			Alive:   func(sid string) bool { return !dead[sid] },
		}
	}

	It("strips only when EVERY id the row carries is dead", func() {
		// ⚠️ The metrics block can name a DIFFERENT, live session; gating on
		// claude_session_id alone would unlink a resumable task.
		fm := "\nclaude_session_id: a\nmetrics_sessions:\n    - session_id: b\n"
		bothDead := deadState(map[string]bool{"a": true, "b": true})
		bothDead.Snapshot([]string{"a", "b"})
		Expect(fleetreset.Strippable(fleetreset.TaskRow{Frontmatter: fm}, bothDead)).To(BeTrue())

		oneLive := deadState(map[string]bool{"a": true, "b": false})
		oneLive.Snapshot([]string{"a", "b"})
		Expect(fleetreset.Strippable(fleetreset.TaskRow{Frontmatter: fm}, oneLive)).To(BeFalse(),
			"alive if ANY id in the set is alive")
	})

	It("keeps a row that carries no id at all", func() {
		state := deadState(map[string]bool{})
		Expect(fleetreset.Strippable(fleetreset.TaskRow{Frontmatter: "\nstatus: next\n"}, state)).To(BeFalse())
	})

	It("collects ids only from linked, non-terminal tasks", func() {
		Expect(os.WriteFile(filepath.Join(dir, "live.md"),
			[]byte("---\nstatus: next\nclaude_session_id: a\n---\nbody\n"), 0o644)).To(Succeed())
		Expect(os.WriteFile(filepath.Join(dir, "done.md"),
			[]byte("---\nstatus: completed\nclaude_session_id: b\n---\nbody\n"), 0o644)).To(Succeed())
		Expect(os.WriteFile(filepath.Join(dir, "plain.md"),
			[]byte("---\nstatus: next\n---\nbody\n"), 0o644)).To(Succeed())
		Expect(fleetreset.AllSessionIDs([]string{dir})).To(Equal([]string{"a"}),
			"a terminal task's link is history, not a resume target")
	})

	It("leaves a terminal task byte-identical and reports what it would strip", func() {
		path := filepath.Join(dir, "done.md")
		original := "---\nstatus: completed\nclaude_session_id: b\n---\nbody\n"
		Expect(os.WriteFile(path, []byte(original), 0o644)).To(Succeed())

		state := deadState(map[string]bool{"b": true})
		state.Snapshot([]string{"b"})
		candidates, stripped, kept, err := fleetreset.StripTaskLinks([]string{dir}, false, state)
		Expect(err).To(BeNil())
		Expect(candidates).To(Equal(0), "a terminal task is not a candidate")
		Expect(stripped).To(Equal(0))
		Expect(kept).To(Equal(0))
		content, err := os.ReadFile(path)
		Expect(err).To(BeNil())
		Expect(string(content)).To(Equal(original), "byte-identical")
	})

	It("strips a dead non-terminal task, and reports 0 stripped in a dry run", func() {
		path := filepath.Join(dir, "live.md")
		original := "---\nstatus: next\nclaude_session_id: a\ntags: x\n---\nbody\n"
		Expect(os.WriteFile(path, []byte(original), 0o644)).To(Succeed())

		state := deadState(map[string]bool{"a": true})
		state.Snapshot([]string{"a"})
		candidates, stripped, kept, err := fleetreset.StripTaskLinks([]string{dir}, true, state)
		Expect(err).To(BeNil())
		Expect(candidates).To(Equal(1))
		Expect(stripped).To(Equal(0), "a dry run writes nothing")
		Expect(kept).To(Equal(0))
		content, _ := os.ReadFile(path)
		Expect(string(content)).To(Equal(original))

		_, stripped, _, err = fleetreset.StripTaskLinks([]string{dir}, false, state)
		Expect(err).To(BeNil())
		Expect(stripped).To(Equal(1))
		content, _ = os.ReadFile(path)
		Expect(string(content)).To(Equal("---\nstatus: next\ntags: x\n---\nbody\n"),
			"the link keys are gone and everything else is untouched")
	})

	It("keeps a live non-terminal task and counts it as kept", func() {
		Expect(os.WriteFile(filepath.Join(dir, "live.md"),
			[]byte("---\nstatus: next\nclaude_session_id: a\n---\nbody\n"), 0o644)).To(Succeed())
		state := deadState(map[string]bool{"a": false})
		state.Snapshot([]string{"a"})
		candidates, stripped, kept, err := fleetreset.StripTaskLinks([]string{dir}, false, state)
		Expect(err).To(BeNil())
		Expect(candidates).To(Equal(0))
		Expect(stripped).To(Equal(0))
		Expect(kept).To(Equal(1))
	})

	It("returns the write error instead of reporting a partial strip as success", func() {
		path := filepath.Join(dir, "live.md")
		Expect(os.WriteFile(path,
			[]byte("---\nstatus: next\nclaude_session_id: a\n---\nbody\n"), 0o644)).To(Succeed())
		Expect(os.Chmod(dir, 0o500)).To(Succeed())
		DeferCleanup(func() { _ = os.Chmod(dir, 0o755) })
		state := deadState(map[string]bool{"a": true})
		state.Snapshot([]string{"a"})
		_, _, _, err := fleetreset.StripTaskLinks([]string{dir}, false, state)
		Expect(err).NotTo(BeNil(), "an unwritable task dir must surface, not read as complete")
	})
})
