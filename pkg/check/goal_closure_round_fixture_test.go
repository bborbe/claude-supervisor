// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package check

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

// The executable half of the goal-closure-no-abort guard: on a fixture vault where goal G has
// every SC + DoD box ticked and linked task T1 is in_progress (session id recorded) and T2 is
// next, the closure step's verb — `vault-cli goal complete` — closes G and leaves T1 and T2
// byte-identical, and the closure step text it follows carries no abort/unlink instruction.
//
// CI has no `vault-cli` on PATH, so this spec skips there; it runs on a machine that has the
// installed CLI, which is where the fixture round is replayed for the task's DoD.
var _ = ginkgo.Describe("goal round close fixture", func() {
	const (
		goalPage = `---
page_type: goal
status: in_progress
phase: execution
created: "2026-12-20"
---
Tags: [[Goal]]

---

# Success Criteria

- [x] SC1: the goal outcome is met.

# Definition of Done

- [x] DoD1: the goal deliverable shipped.
`
		taskOne = `---
page_type: task
status: in_progress
phase: execution
claude_session_id: 11111111-2222-3333-4444-555555555555
goals:
    - '[[G]]'
created: "2026-12-20"
---
Tags: [[Task]]

---

# Success Criteria

- [ ] SC1: the child outcome is still being worked.

# Definition of Done

- [ ] DoD1: the child deliverable is not shipped yet.
`
		taskTwo = `---
page_type: task
status: next
phase: todo
goals:
    - '[[G]]'
created: "2026-12-20"
---
Tags: [[Task]]

---

# Success Criteria

- [ ] SC1: the child outcome is still being worked.

# Definition of Done

- [ ] DoD1: the child deliverable is not shipped yet.
`
	)

	ginkgo.It("closes the goal and leaves the linked tasks byte-identical", func() {
		vaultCLI, err := exec.LookPath("vault-cli")
		if err != nil {
			ginkgo.Skip("vault-cli is not on PATH (CI has no vault-cli) — run locally to exercise the fixture round")
		}
		root := ginkgo.GinkgoT().TempDir()
		writeFixture(root, "24 Goals/G.md", goalPage)
		writeFixture(root, "25 Tasks/T1.md", taskOne)
		writeFixture(root, "25 Tasks/T2.md", taskTwo)
		writeFixture(root, "config.yaml", fmt.Sprintf(`current_user: bborbe
default_vault: fixture
vaults:
    fixture:
        path: %s
        name: fixture
        tasks_dir: 25 Tasks
        goals_dir: 24 Goals
        daily_dir: 60 Periodic Notes/Daily
        knowledge_dir: 50 Knowledge Base
        topics_dir: 23 Topics
`, root))

		// The closure step the round follows must carry no abort/unlink instruction, so a
		// round run through it issues no `task set … status aborted` and no `task remove`.
		repoRoot, err := RepoRoot()
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		step, err := os.ReadFile(filepath.Join(repoRoot, "commands", "steps", "goal-closure.md"))
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(string(step)).NotTo(gomega.ContainSubstring("status aborted"))
		gomega.Expect(string(step)).NotTo(gomega.ContainSubstring("task remove"))
		gomega.Expect(string(step)).NotTo(gomega.ContainSubstring("Step 0b"))

		t1Path := filepath.Join(root, "25 Tasks", "T1.md")
		t2Path := filepath.Join(root, "25 Tasks", "T2.md")
		t1Before, err := os.ReadFile(t1Path)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		t2Before, err := os.ReadFile(t2Path)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())

		cmd := exec.Command(vaultCLI, "--config", filepath.Join(root, "config.yaml"),
			"goal", "complete", "G", "--vault", "fixture")
		out, runErr := cmd.CombinedOutput()
		gomega.Expect(runErr).NotTo(gomega.HaveOccurred(), string(out))
		gomega.Expect(string(out)).To(gomega.ContainSubstring("Goal completed: G"))

		goal, err := os.ReadFile(filepath.Join(root, "24 Goals", "G.md"))
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(string(goal)).To(gomega.ContainSubstring("status: completed"))

		t1After, err := os.ReadFile(t1Path)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		t2After, err := os.ReadFile(t2Path)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(string(t1After)).To(gomega.Equal(string(t1Before)))
		gomega.Expect(string(t2After)).To(gomega.Equal(string(t2Before)))
		gomega.Expect(string(t1After)).To(gomega.ContainSubstring("status: in_progress"))
		gomega.Expect(string(t1After)).To(gomega.ContainSubstring("claude_session_id: 11111111-2222-3333-4444-555555555555"))
		gomega.Expect(string(t2After)).To(gomega.ContainSubstring("status: next"))
	})
})
