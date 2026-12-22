// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"bytes"
	"encoding/json"
	"os/exec"
	"regexp"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

// Ported from the former scripts/tests Python suite (this file pins the same contract).
//
// The endpoint migration moved the gate predicate and section renderer out of
// `scripts/who-needs-me.py` into inline `jq` programs in `commands/who-needs-me.md`,
// `commands/steps/drive.md` and `agents/fleet-sweep-reader.md`. A syntax error or a
// dropped exclusion there is invisible to the Python suite, so these tests extract
// each program from the markdown and run it against a fixture payload.

var (
	whoNeedsMeSources = []struct {
		rel      string
		expected int
	}{
		{"../commands/who-needs-me.md", 1},
		{"../commands/steps/drive.md", 2},
		{"../agents/fleet-sweep-reader.md", 1},
	}
	whoNeedsMeJQRe = regexp.MustCompile(`(?s)jq -r --arg me "\$me" '(.*?)'\s*(?:;|\nelse)`)
)

func whoNeedsMePayload(source, store string) map[string]any {
	return map[string]any{
		"source":  source,
		"sources": map[string]any{"store": store, "registry": "ok", "panes": "ok"},
		"items": []map[string]any{
			{"item_id": "a1", "dedup_key": "a1", "session_id": "s1", "kind": "question",
				"state": "open", "text": "answer me", "target": "operator",
				"age_seconds": 10, "pane": "10", "headless": false,
				"session_name": "n1", "replayed": false},
			{"item_id": "a2", "dedup_key": "a2", "session_id": "s2", "kind": "permission",
				"state": "answered", "text": "answered", "target": "operator",
				"age_seconds": 20, "pane": "11"},
			{"item_id": "a3", "dedup_key": "a3", "session_id": "me", "kind": "question",
				"state": "open", "text": "self", "target": "operator",
				"age_seconds": 30, "pane": "12"},
			{"item_id": "a4", "dedup_key": "a4", "session_id": "s4", "kind": "question",
				"state": "open", "text": "manager", "target": "goal:x",
				"age_seconds": 40, "pane": "13"},
			{"item_id": "a5", "dedup_key": "a5", "session_id": "s5", "kind": "question",
				"state": "open", "text": "later (on 2026-12-18): wait", "target": "operator",
				"age_seconds": 50, "pane": "14"},
			{"item_id": "a6", "dedup_key": "a6", "session_id": "s6", "kind": "question",
				"state": "open", "text": "rendered panel", "target": "operator",
				"age_seconds": 60, "pane": "15"},
			{"item_id": "a7", "dedup_key": "a7", "session_id": "s7", "kind": "question",
				"state": "open", "text": "reapable", "target": "operator",
				"age_seconds": 70, "pane": "16"},
			{"item_id": "a8", "dedup_key": "a8", "session_id": "s8", "kind": "question",
				"state": "open", "text": "see pane 10 for the decision", "target": "operator",
				"age_seconds": 80, "pane": "17"},
		},
		"rendered_panels": []map[string]any{
			{"item_id": "a6", "session_id": "s6", "kind": "question", "detail": "x",
				"age_seconds": 1},
		},
		"reapable": []map[string]any{
			{"item_id": "a7", "session_id": "s7", "kind": "question", "detail": "x",
				"age_seconds": 1},
		},
		"board_missing":  []any{},
		"stuck":          []any{},
		"idle_turn_ended": []any{},
		"last_closers":   []any{},
		"sessions": []map[string]any{
			{"session_id": "s1", "name": "n1", "age_state": "active",
				"classification": "active", "age_seconds": 10, "pane": "10"},
		},
	}
}

func runWhoNeedsMeJQ(program string, data map[string]any, me string) string {
	body, err := json.Marshal(data)
	gomega.Expect(err).NotTo(gomega.HaveOccurred())
	command := exec.Command("jq", "-r", "--arg", "me", me, program)
	command.Stdin = bytes.NewReader(body)
	var stdout, stderr bytes.Buffer
	command.Stdout = &stdout
	command.Stderr = &stderr
	err = command.Run()
	gomega.Expect(err).NotTo(gomega.HaveOccurred(), "jq failed: %s", stderr.String())
	return stdout.String()
}

// whoNeedsMePrograms extracts each jq program from the markdown sources.
func whoNeedsMePrograms() [][2]string {
	var programs [][2]string
	for _, source := range whoNeedsMeSources {
		matches := whoNeedsMeJQRe.FindAllStringSubmatch(readRepoFile(source.rel), -1)
		gomega.Expect(matches).To(gomega.HaveLen(source.expected),
			"%s: expected %d jq program(s), found %d", source.rel, source.expected, len(matches))
		for _, match := range matches {
			programs = append(programs, [2]string{source.rel, match[1]})
		}
	}
	return programs
}

var _ = ginkgo.Describe("who-needs-me endpoint jq programs", func() {
	ginkgo.It("exclude non-gates from the open gate", func() {
		for _, program := range whoNeedsMePrograms() {
			out := runWhoNeedsMeJQ(program[1], whoNeedsMePayload("store", "ok"), "me")
			gomega.Expect(out).To(gomega.ContainSubstring("Needs you (1)"), "file %s", program[0])
			gomega.Expect(out).To(gomega.ContainSubstring("answer me"), "file %s", program[0])
			for _, excluded := range []string{"answered", "self", "manager", "later (on",
				"rendered panel", "reapable", "see pane 10"} {
				gomega.Expect(out).NotTo(gomega.ContainSubstring(excluded),
					"file %s printed excluded %q", program[0], excluded)
			}
		}
	})

	ginkgo.It("mark a partial read when the store is unreadable", func() {
		for _, program := range whoNeedsMePrograms() {
			out := runWhoNeedsMeJQ(program[1], whoNeedsMePayload("event-log", "unreadable"), "me")
			gomega.Expect(out).To(gomega.ContainSubstring("PARTIAL READ"), "file %s", program[0])
		}
	})
})
