// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

// Parity test for `session-ids`, asserted against the fixture captured from the
// Python (`testdata/cmdhelpers/capture_batch10.py`) before it was deleted.
//
// ⚠️ The fixture is the oracle and is never regenerated from this code — that
// would make the comparison self-referential.

// sessionIDCase is one fixture case: the task file's text, the args, and the
// expected run. `<TASK>` in an argument is substituted with that case's file path.
type sessionIDCase struct {
	Name   string   `json:"name"`
	Args   []string `json:"args"`
	Stdout string   `json:"stdout"`
	Stderr string   `json:"stderr"`
	Exit   int      `json:"exit"`
}

// loadSessionIDCases decodes the tenth-batch fixture file.
func loadSessionIDCases() []sessionIDCase {
	body, err := os.ReadFile(filepath.Join("testdata", "cmdhelpers", "session_ids.json"))
	gomega.Expect(err).NotTo(gomega.HaveOccurred())
	var cases []sessionIDCase
	gomega.Expect(json.Unmarshal(body, &cases)).To(gomega.Succeed())
	gomega.Expect(cases).NotTo(gomega.BeEmpty())
	return cases
}

// sessionIDFixtureText returns each case's task-file text, keyed by case name. The
// fixture stores the ARGS, not the file, so the texts live here — one entry per
// case, and a case with no entry means "write no file".
func sessionIDFixtureText() map[string]string {
	return map[string]string{
		"primary only": "---\nclaude_session_id: aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa\n---\n\n# Body\n",
		"metrics sessions only": "---\nmetrics_sessions:\n" +
			"  - session_id: bbbbbbbb-bbbb-4bbb-8bbb-bbbbbbbbbbbb\n" +
			"    started_at: 2026-12-10T10:00:00Z\n" +
			"  - session_id: cccccccc-cccc-4ccc-8ccc-cccccccccccc\n" +
			"    started_at: 2026-12-10T11:00:00Z\n---\n",
		"primary plus metrics, in frontmatter order": "---\n" +
			"claude_session_id: aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa\nmetrics_sessions:\n" +
			"  - session_id: bbbbbbbb-bbbb-4bbb-8bbb-bbbbbbbbbbbb\n" +
			"    started_at: 2026-12-10T10:00:00Z\n---\n",
		"a duplicate id appears once": "---\n" +
			"claude_session_id: aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa\nmetrics_sessions:\n" +
			"  - session_id: aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa\n" +
			"  - session_id: bbbbbbbb-bbbb-4bbb-8bbb-bbbbbbbbbbbb\n---\n",
		"quoted id is unquoted": "---\nclaude_session_id: 'aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa'\n---\n",
		// Python opens in TEXT mode, so universal newlines make a CRLF page read
		// exactly like an LF one. A raw Go read would not, so this case pins it.
		"crlf frontmatter": "---\r\nclaude_session_id: aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa\r\n---\r\n",
		"no ids at all":    "---\ntitle: nothing here\n---\n",
		"no frontmatter":   "just prose, no frontmatter\n",
		"shape is refused": "---\nclaude_session_id: aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa\n---\n",
		"phantom id is refused": "---\nclaude_session_id: dddddddd-dddd-4ddd-8ddd-dddddddddddd\n" +
			"task_identifier: dddddddd-dddd-4ddd-8ddd-dddddddddddd\n---\n",
		"owns matches":               "---\nclaude_session_id: aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa\n---\n",
		"owns does not match":        "---\nclaude_session_id: aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa\n---\n",
		"owns on a page with no ids": "---\ntitle: x\n---\n",
		"owns needs a task, not a frontmatter file": "---\n" +
			"claude_session_id: aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa\n---\n",
		"frontmatter mode reads the same set": "---\n" +
			"claude_session_id: aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa\n---\n",
	}
}

var _ = ginkgo.Describe("session-ids parity", func() {
	ginkgo.It("matches the captured Python output", func() {
		texts := sessionIDFixtureText()
		for _, test := range loadSessionIDCases() {
			dir := ginkgo.GinkgoT().TempDir()
			path := filepath.Join(dir, "task.md")
			if text, ok := texts[test.Name]; ok {
				gomega.Expect(os.WriteFile(path, []byte(text), 0o600)).To(gomega.Succeed())
			}
			args := make([]string, 0, len(test.Args))
			for _, arg := range test.Args {
				args = append(args, strings.ReplaceAll(arg, "<TASK>", path))
			}
			var stdout, stderr bytes.Buffer
			exit := runSessionIDs(args, &stdout, &stderr)

			gomega.Expect(exit).To(gomega.Equal(test.Exit), test.Name+": exit")
			gomega.Expect(stdout.String()).To(gomega.Equal(test.Stdout), test.Name+": stdout")
			// The Python prints the file path in its own errors, so the fixture
			// carries `<TASK>` where this run carries a temp path.
			actual := strings.ReplaceAll(stderr.String(), path, "<TASK>")
			if test.Name == "missing file" {
				// ⚠️ The one documented deviation: the Python appends the
				// interpreter's own `[Errno 2] No such file or directory: '<path>'`,
				// which Go cannot reproduce. The message SHAPE is pinned; the OS text
				// is not.
				gomega.Expect(actual).To(gomega.HavePrefix("UNREADABLE: cannot read <TASK>: "),
					test.Name+": stderr")
				continue
			}
			gomega.Expect(actual).To(gomega.Equal(test.Stderr), test.Name+": stderr")
		}
	})

	ginkgo.It("registers the helper", func() {
		gomega.Expect(subcommandNames()).To(gomega.ContainElement("session-ids"))
	})

	ginkgo.It("refuses an invocation with no source", func() {
		var stdout, stderr bytes.Buffer
		gomega.Expect(runSessionIDs(nil, &stdout, &stderr)).To(gomega.Equal(2))
		gomega.Expect(stderr.String()).To(gomega.ContainSubstring("pass --task"))
	})
})
