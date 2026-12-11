// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package decisionresolve_test

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"

	"github.com/bborbe/claude-supervisor/pkg/decisionresolve"
)

func TestDecisionResolve(t *testing.T) {
	gomega.RegisterFailHandler(ginkgo.Fail)
	ginkgo.RunSpecs(t, "decision-resolve suite")
}

// The cases were captured from `scripts/task-decision-resolver.py` before this port: each
// status, both refusal arms and the two CLI usage arms, over the same fixture tree.
type parityCase struct {
	Name         string   `json:"name"`
	Task         string   `json:"task"`
	Argv         []string `json:"argv"`
	WantLine     string   `json:"want_line"`
	WantStatus   string   `json:"want_status"`
	WantReasonPF string   `json:"want_reason_prefix"`
	WantStderr   string   `json:"want_stderr"`
	WantExit     int      `json:"want_exit"`
}

// buildTree writes the fixture tree the Python was run against.
func buildTree(root string) {
	write := func(rel, content string) {
		path := filepath.Join(root, rel)
		gomega.Expect(os.MkdirAll(filepath.Dir(path), 0o750)).To(gomega.Succeed())
		gomega.Expect(os.WriteFile(path, []byte(content), 0o600)).To(gomega.Succeed())
	}
	write("vaultA/25 Tasks/Task None.md", `---
task_identifier: 11111111-1111-4111-8111-111111111111
status: in_progress
---
# Impact
nothing marked.
`)
	write("vaultA/25 Tasks/Task Flagged.md", `---
task_identifier: 22222222-2222-4222-8222-222222222222
wide_reach_decision: pending
---
body
`)
	write("vaultA/25 Tasks/Task Heading.md", `---
task_identifier: 33333333-3333-4333-8333-333333333333
---
# Decision
`)
	write("vaultA/25 Tasks/Task Accepted.md", `---
task_identifier: 44444444-4444-4444-8444-444444444444
required_decision: TDR Foo
---
body of the task
`)
	// The ack binds to the record's own body hash, which is what makes it evidence.
	recordText := "---\ntype: Trading Decision Record\nrelated_task: \"44444444-4444-4444-8444-444444444444\"\n---\nthe decision text\n"
	acked := decisionresolve.BodyHash(recordText)
	write("vaultA/40 Decisions/TDR Foo.md",
		"---\ntype: Trading Decision Record\nrelated_task: \"44444444-4444-4444-8444-444444444444\"\nacked_revision: "+acked+"\n---\nthe decision text\n")
	write("vaultA/25 Tasks/Task PendingRecord.md", `---
task_identifier: 55555555-5555-4555-8555-555555555555
required_decision: TDR Bar
---
body
`)
	write("vaultA/40 Decisions/TDR Bar.md", `---
related_task: "55555555-5555-4555-8555-555555555555"
---
bar text
`)
	write("vaultA/25 Tasks/Task MissingRecord.md", `---
task_identifier: 66666666-6666-4666-8666-666666666666
required_decision: TDR Nope
---
body
`)
	write("vaultC/25 Tasks/Bad.md", `---
status: in_progress
---
body
`)
	// The unreadable arm: chmod after writing, so the file exists and cannot be read.
	gomega.Expect(os.Chmod(filepath.Join(root, "vaultC/25 Tasks/Bad.md"), 0o000)).To(gomega.Succeed())
}

func loadCases() []parityCase {
	data, err := os.ReadFile("testdata/parity.json")
	if err != nil {
		ginkgo.Fail("read fixture: " + err.Error())
	}
	var cases []parityCase
	if err := json.Unmarshal(data, &cases); err != nil {
		ginkgo.Fail("parse fixture: " + err.Error())
	}
	return cases
}

// fixtureRoot is the root the Python was run against when the cases were captured.
const fixtureRoot = "/tmp/tdr-root"

var _ = ginkgo.Describe("task-decision-resolver", func() {
	var root string

	ginkgo.BeforeEach(func() {
		root = ginkgo.GinkgoT().TempDir()
		buildTree(root)
	})

	ginkgo.It("resolves every captured case to the Python's own answer", func() {
		cases := loadCases()
		gomega.Expect(cases).NotTo(gomega.BeEmpty())
		for _, tc := range cases {
			ginkgo.By(tc.Name)
			if tc.Argv != nil {
				stdout, stderr := &bytes.Buffer{}, &bytes.Buffer{}
				argv := append([]string{}, tc.Argv...)
				for i, arg := range argv {
					if arg == "--root" {
						argv[i+1] = root
					}
				}
				gomega.Expect(decisionresolve.Run(context.Background(), argv, stdout, stderr)).
					To(gomega.Equal(tc.WantExit), tc.Name)
				gomega.Expect(stderr.String()).To(gomega.Equal(tc.WantStderr), tc.Name)
				continue
			}
			result := decisionresolve.Resolve(filepath.Join(root, tc.Task), root)
			if tc.WantLine != "" {
				line, err := decisionresolve.MarshalJSONLine(result)
				gomega.Expect(err).To(gomega.BeNil())
				gomega.Expect(line).To(gomega.Equal(replaceRoot(tc.WantLine, root)), tc.Name)
			}
			if tc.WantStatus != "" {
				gomega.Expect(result.Status).To(gomega.Equal(tc.WantStatus), tc.Name)
			}
			if tc.WantReasonPF != "" {
				gomega.Expect(result.Reason).To(gomega.HavePrefix(tc.WantReasonPF), tc.Name)
			}
			allowed := result.Status == decisionresolve.StatusAccepted || result.Status == decisionresolve.StatusNone
			wantExit := decisionresolve.ExitRefused
			if allowed {
				wantExit = decisionresolve.ExitAllowed
			}
			gomega.Expect(wantExit).To(gomega.Equal(tc.WantExit), tc.Name)
		}
	})

	ginkgo.It("splits no-task from scan-failed on the post path", func() {
		// No vault root at all: a machine with no tasks is `no-task`, never a refusal —
		// refusing here would be a fleet-wide card outage on CI and fresh boxes.
		missing := filepath.Join(root, "not-a-vault-root")
		result := decisionresolve.ResolveForSession("any-session", missing)
		gomega.Expect(result.Status).To(gomega.Equal(decisionresolve.StatusNoTask))

		// A root that exists but holds no task directory is a failed scan, not an empty
		// one: the answer is unknown, so the caller must refuse.
		empty := ginkgo.GinkgoT().TempDir()
		gomega.Expect(os.MkdirAll(filepath.Join(empty, "vaultA"), 0o750)).To(gomega.Succeed())
		result = decisionresolve.ResolveForSession("any-session", empty)
		gomega.Expect(result.Status).To(gomega.Equal(decisionresolve.StatusScanFailed))

		// A session with no matching task is `no-task`; one that matches resolves.
		// A session with no matching task is `no-task` — over a tree whose files are all
		// readable, because one unreadable task poisons the scan into `scan-failed`.
		clean := ginkgo.GinkgoT().TempDir()
		gomega.Expect(os.MkdirAll(filepath.Join(clean, "vaultA/25 Tasks"), 0o750)).To(gomega.Succeed())
		gomega.Expect(os.WriteFile(filepath.Join(clean, "vaultA/25 Tasks/Other.md"),
			[]byte("---\nstatus: in_progress\n---\nbody\n"), 0o600)).To(gomega.Succeed())
		result = decisionresolve.ResolveForSession("no-such-session", clean)
		gomega.Expect(result.Status).To(gomega.Equal(decisionresolve.StatusNoTask))
	})

	ginkgo.It("finds the session's in-progress task and resolves through it", func() {
		// The unreadable file poisons a session scan by design (an unreadable task might
		// be the one this session owns), so this spec removes it to exercise the match.
		gomega.Expect(os.Chmod(filepath.Join(root, "vaultC/25 Tasks/Bad.md"), 0o600)).To(gomega.Succeed())
		gomega.Expect(os.Remove(filepath.Join(root, "vaultC/25 Tasks/Bad.md"))).To(gomega.Succeed())
		taskPath := filepath.Join(root, "vaultA/25 Tasks/Task Flagged.md")
		updated := "---\ntask_identifier: 22222222-2222-4222-8222-222222222222\nstatus: in_progress\nwide_reach_decision: pending\nclaude_session_id: sess-1\n---\nbody\n"
		gomega.Expect(os.WriteFile(taskPath, []byte(updated), 0o600)).To(gomega.Succeed())
		result := decisionresolve.ResolveForSession("sess-1", root)
		gomega.Expect(result.Status).To(gomega.Equal(decisionresolve.StatusPending))
	})
})

// replaceRoot substitutes the fixture's `<ROOT>` placeholder with the temp tree.
func replaceRoot(want, root string) string {
	// The cases were captured against a fixed fixture root; the spec runs them against a
	// temp tree, so that literal is what has to be substituted.
	return strings.ReplaceAll(want, fixtureRoot, root)
}
