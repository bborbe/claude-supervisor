// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package sweepgate

import (
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"strings"
	"time"
	"unsafe"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

func readFixture(name string) string {
	raw, err := os.ReadFile(filepath.Join("testdata", name))
	gomega.Expect(err).NotTo(gomega.HaveOccurred())
	return string(raw)
}

func fmOf(text string) string {
	fm, ok := SplitFrontmatter(text)
	gomega.Expect(ok).To(gomega.BeTrue())
	return fm
}

var _ = ginkgo.Describe("parses every frontmatter shape", func() {
	ginkgo.It("reads the block-list goals shape", func() {
		fm := fmOf("---\ngoals:\n  - '[[Goal One]]'\n  - '[[Goal Two]]'\n---\n")
		gomega.Expect(FMWikilinks(fm, "goals")).
			To(gomega.Equal([]string{"Goal One", "Goal Two"}))
	})

	ginkgo.It("reads the inline flow-list goals shape", func() {
		fm := fmOf("---\ngoals: ['[[Goal One]]', '[[Goal Two]]']\n---\n")
		gomega.Expect(FMWikilinks(fm, "goals")).
			To(gomega.Equal([]string{"Goal One", "Goal Two"}))
	})

	ginkgo.It("reads the quoted-wikilink scalar goals shape", func() {
		fm := fmOf("---\ngoals: '[[Goal One]]'\n---\n")
		gomega.Expect(FMWikilinks(fm, "goals")).To(gomega.Equal([]string{"Goal One"}))
	})

	ginkgo.It("reads the bare-name scalar goals shape", func() {
		fm := fmOf("---\ngoals: Goal One\n---\n")
		gomega.Expect(FMWikilinks(fm, "goals")).To(gomega.Equal([]string{"Goal One"}))
	})

	ginkgo.It("reads a bare block item without brackets", func() {
		fm := fmOf("---\ngoals:\n  - Goal One\n---\n")
		gomega.Expect(FMWikilinks(fm, "goals")).To(gomega.Equal([]string{"Goal One"}))
	})

	ginkgo.It("keeps goals: [] empty", func() {
		fm := fmOf("---\ngoals: []\n---\n")
		gomega.Expect(FMWikilinks(fm, "goals")).To(gomega.BeEmpty())
	})

	ginkgo.It("reads a null claude_session_id as no id", func() {
		fm := fmOf("---\nclaude_session_id: null\n---\n")
		gomega.Expect(FMSessionID(fm, "claude_session_id")).To(gomega.BeEmpty())
	})

	ginkgo.It("reads metrics_sessions ids", func() {
		fm := fmOf("---\nmetrics_sessions:\n  - session_id: abc123\n" +
			"    started_at: 2026-01-01T00:00:00Z\n  - session_id: def456\n---\n")
		gomega.Expect(FMMetricsSessionIDs(fm, "metrics_sessions")).
			To(gomega.Equal([]string{"abc123", "def456"}))
	})

	ginkgo.It("puts the current session first in the id set and de-duplicates", func() {
		fm := fmOf("---\nclaude_session_id: own1\nmetrics_sessions:\n" +
			"  - session_id: own1\n  - session_id: extra2\n---\n")
		gomega.Expect(SessionIDSet(fm)).To(gomega.Equal([]string{"own1", "extra2"}))
	})

	ginkgo.It("reads blocked_by in both shapes", func() {
		fm := fmOf("---\nblocked_by:\n  - '[[Blocked One]]'\n  - Blocked Two\n---\n")
		gomega.Expect(FMList(fm, "blocked_by")).
			To(gomega.Equal([]string{"Blocked One", "Blocked Two"}))

		scalar := fmOf("---\nblocked_by: Blocked One, Blocked Two\n---\n")
		gomega.Expect(FMList(scalar, "blocked_by")).
			To(gomega.Equal([]string{"Blocked One", "Blocked Two"}))
	})

	ginkgo.It("reads the operator flag only for an operator or legacy setter", func() {
		task, ok := ParseTask("T", "---\nflag: true\nflag_set_by: operator\n---\n", time.Time{})
		gomega.Expect(ok).To(gomega.BeTrue())
		gomega.Expect(task.OperatorFlagged).To(gomega.BeTrue())
		agentTask, ok := ParseTask("T", "---\nflag: true\nflag_set_by: agent\n---\n", time.Time{})
		gomega.Expect(ok).To(gomega.BeTrue())
		gomega.Expect(agentTask.OperatorFlagged).To(gomega.BeFalse())
	})

	ginkgo.It("returns false when there is no frontmatter", func() {
		_, ok := ParseTask("T", "# No frontmatter\n", time.Time{})
		gomega.Expect(ok).To(gomega.BeFalse())
	})
})

var _ = ginkgo.Describe("hashes progress and counts checkboxes", func() {
	ginkgo.It("hashes the empty string when there is no Progress section", func() {
		sum := sha256.Sum256([]byte(""))
		gomega.Expect(ProgressHash("# Task\n")).To(gomega.Equal(hex.EncodeToString(sum[:])[:16]))
	})

	ginkgo.It("moves when a Progress entry is added", func() {
		before := ProgressHash("# Progress\n\n- 2026-01-01: start\n")
		after := ProgressHash("# Progress\n\n- 2026-01-01: start\n- 2026-01-02: more\n")
		gomega.Expect(before).NotTo(gomega.Equal(after))
	})

	ginkgo.It("ends the Progress section at the next H1", func() {
		a := ProgressHash("# Progress\n\n- one\n\n# Other\nignored\n")
		b := ProgressHash("# Progress\n\n- one\n")
		gomega.Expect(a).To(gomega.Equal(b))
	})

	ginkgo.It("keeps a ## sub-heading inside the Progress section", func() {
		before := ProgressHash("# Progress\n\n## one\n\n- a\n\n## two\n\n- b\n")
		after := ProgressHash("# Progress\n\n## one\n\n- a\n\n## two\n\n- b\n- appended\n")
		gomega.Expect(before).NotTo(gomega.Equal(after))
	})

	ginkgo.It("hashes an entry appended after two ## sub-headings on a fixture page", func() {
		page := readFixture("progress_two_subheadings.md")
		before := ProgressHash(page)
		after := ProgressHash(page + "- 2026-12-09 — appended after the second sub-heading\n")
		gomega.Expect(before).NotTo(gomega.Equal(after))
	})

	ginkgo.It("does not end the Progress section at a # line inside a fenced block", func() {
		before := "# Progress\n\n```\n# shell comment\n```\n\n- tail one\n"
		after := before + "- tail two\n"
		gomega.Expect(ProgressHash(before)).NotTo(gomega.Equal(ProgressHash(after)))
	})

	ginkgo.It("reads ProgressTail past a fenced # line and a sub-heading", func() {
		gomega.Expect(ProgressTail(readFixture("progress_two_subheadings.md"))).
			To(gomega.Equal("- entry one"))
	})

	// The returned tail must not share the page body's backing array: a substring
	// would pin the whole page body in the flagged-tick row snapshot (measured
	// 29.93 MiB of retained task page bodies on v0.499.0, profile 11:52:25).
	ginkgo.It("clones ProgressTail out of the page body so the body is not pinned", func() {
		body := "# Progress\n\n" + strings.Repeat("x", 1<<20) + "\n- last line\n"
		tail := ProgressTail(body)
		gomega.Expect(tail).To(gomega.Equal("- last line"))
		lo := uintptr(unsafe.Pointer(unsafe.StringData(body)))
		hi := lo + uintptr(len(body))
		ptr := uintptr(unsafe.Pointer(unsafe.StringData(tail)))
		gomega.Expect(ptr >= lo && ptr < hi).To(gomega.BeFalse(),
			"the tail must not point into the page body's backing array")
	})

	ginkgo.It("hashes every change inside the Progress section, and only there", func() {
		cases := []struct {
			name   string
			before string
			after  string
			moved  bool
		}{
			{
				name:   "flat bullets",
				before: "# Progress\n\n- one\n",
				after:  "# Progress\n\n- one\n- two\n",
				moved:  true,
			},
			{
				name:   "## sub-headings",
				before: "# Progress\n\n## a\n\n- one\n",
				after:  "# Progress\n\n## a\n\n- one\n- two\n",
				moved:  true,
			},
			{
				name:   "a # line inside a fenced block",
				before: "# Progress\n\n```\n# shell\n```\n\n- one\n",
				after:  "# Progress\n\n```\n# shell\n```\n\n- one\n- two\n",
				moved:  true,
			},
			{
				name:   "stops at the next # Results section",
				before: "# Progress\n\n- one\n\n# Results\nbody\n",
				after:  "# Progress\n\n- one\n\n# Results\nbody\nmore\n",
				moved:  false,
			},
			{
				name:   "absent Progress section",
				before: "# Task\n\n- one\n",
				after:  "# Task\n\n- one\n- two\n",
				moved:  false,
			},
		}
		for _, tc := range cases {
			before := ProgressHash(tc.before)
			after := ProgressHash(tc.after)
			if tc.moved {
				gomega.Expect(before).NotTo(gomega.Equal(after), tc.name)
				continue
			}
			gomega.Expect(before).To(gomega.Equal(after), tc.name)
		}
	})

	ginkgo.It("excludes a struck row with trailing prose", func() {
		text := "# Success Criteria\n\n- [x] met\n- [ ] ~~[[Removed]]~~ — reason\n- [ ] open\n"
		gomega.Expect(CheckboxCount(text, "Success Criteria")).To(gomega.Equal("1/2"))
	})

	ginkgo.It("counts a ticked struck row", func() {
		text := "# Success Criteria\n\n- [x] ~~[[Done]]~~ — reason\n- [ ] open\n"
		gomega.Expect(CheckboxCount(text, "Success Criteria")).To(gomega.Equal("1/2"))
	})

	ginkgo.It("returns — for an absent section", func() {
		gomega.Expect(CheckboxCount("# Task\n", "Success Criteria")).To(gomega.Equal("—"))
	})
})

var _ = ginkgo.Describe("spawnMode", func() {
	ginkgo.It("reads the two values the spawn layer accepts", func() {
		gomega.Expect(spawnMode("mode: headless\n")).To(gomega.Equal("headless"))
		gomega.Expect(spawnMode("mode: interactive\n")).To(gomega.Equal("interactive"))
	})

	ginkgo.It("normalises an absent mode to the fleet default", func() {
		gomega.Expect(spawnMode("status: in_progress\n")).To(gomega.Equal("interactive"))
	})

	ginkgo.It("normalises a value the spawn layer would refuse", func() {
		// `non_interactive` was live on eight pages. Copying it through would turn
		// a page typo into a failed spawn, because the spawn layer accepts exactly
		// two values.
		gomega.Expect(spawnMode("mode: non_interactive\n")).To(gomega.Equal("interactive"))
	})

	ginkgo.It("strips quotes around the value", func() {
		gomega.Expect(spawnMode("mode: \"headless\"\n")).To(gomega.Equal("headless"))
	})
})

// A name carrying an apostrophe is written by the vault as a YAML single-quoted
// scalar with the apostrophe doubled (`”`). Read verbatim, the target matches no
// page and the row is silently dropped — so every shape must be unescaped.
var _ = ginkgo.Describe("unescapes YAML's doubled apostrophe in every shape", func() {
	ginkgo.It("reads a block-list item", func() {
		fm := fmOf("---\ngoals:\n  - '[[The Fleet''s Jobs]]'\n---\n")
		gomega.Expect(FMWikilinks(fm, "goals")).To(gomega.Equal([]string{"The Fleet's Jobs"}))
	})

	ginkgo.It("reads a quoted-wikilink scalar", func() {
		fm := fmOf("---\ngoals: '[[The Fleet''s Jobs]]'\n---\n")
		gomega.Expect(FMWikilinks(fm, "goals")).To(gomega.Equal([]string{"The Fleet's Jobs"}))
	})

	ginkgo.It("reads a flow list", func() {
		fm := fmOf("---\ngoals: ['[[The Fleet''s Jobs]]', '[[Other Goal]]']\n---\n")
		gomega.Expect(FMWikilinks(fm, "goals")).
			To(gomega.Equal([]string{"The Fleet's Jobs", "Other Goal"}))
	})

	ginkgo.It("reads a bare quoted item", func() {
		fm := fmOf("---\ngoals:\n  - 'The Fleet''s Jobs'\n---\n")
		gomega.Expect(FMWikilinks(fm, "goals")).To(gomega.Equal([]string{"The Fleet's Jobs"}))
	})

	ginkgo.It("unescapes blocked_by through FMList", func() {
		fm := fmOf("---\nblocked_by:\n  - '[[The Fleet''s Jobs]]'\n---\n")
		gomega.Expect(FMList(fm, "blocked_by")).To(gomega.Equal([]string{"The Fleet's Jobs"}))
	})

	ginkgo.It("leaves a name carrying no doubled apostrophe untouched", func() {
		fm := fmOf("---\ngoals:\n  - '[[Goal One]]'\n---\n")
		gomega.Expect(FMWikilinks(fm, "goals")).To(gomega.Equal([]string{"Goal One"}))
	})
})
