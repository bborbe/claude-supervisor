// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package managerpredispatch_test

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/bborbe/claude-supervisor/pkg/managerpredispatch"
)

// The three-class false-skip negative (DoD9): a change that moves what the act
// leg could act on must return NOT-FROZEN / CHANGE, never a replay.
var _ = Describe("actionable-set gate false-skip negatives", func() {
	const taskBody = `---
status: in_progress
phase: execution
goals:
    - '[[AGoal]]'
---
Tags: [[Task]]

---

# Tasks

- [ ] one
- [x] two

# Progress

`

	const goalBody = `---
page_type: goal
---
Tags: [[Goal]]

---

# Tasks

1. [[Blocker]]
2. [[Blocked]]
`

	const table = "Subject: AGoal\n+---+\n| Blocker |\n| Blocked |\n+---+\n"

	type gateResult struct {
		exit   int
		stdout string
		stderr string
	}

	writeFile := func(root, rel, body string) {
		path := filepath.Join(root, rel)
		Expect(os.MkdirAll(filepath.Dir(path), 0o755)).To(Succeed())
		Expect(os.WriteFile(path, []byte(body), 0o644)).To(Succeed())
	}

	setupRoot := func() string {
		root := GinkgoT().TempDir()
		realRoot, err := filepath.EvalSymlinks(root)
		Expect(err).NotTo(HaveOccurred())
		root = realRoot
		writeFile(root, "vault/24 Goals/AGoal.md", goalBody)
		writeFile(root, "vault/25 Tasks/Blocker.md", taskBody)
		blocked := strings.Replace(taskBody,
			"goals:\n    - '[[AGoal]]'",
			"goals:\n    - '[[AGoal]]'\nblocked_by:\n    - '[[Blocker]]'", 1)
		writeFile(root, "vault/25 Tasks/Blocked.md", blocked)
		Expect(os.MkdirAll(filepath.Join(root, "vault", "23 Topics"), 0o755)).To(Succeed())
		restoreVaultAPI := wireDiskVaultAPI(root)
		DeferCleanup(restoreVaultAPI)
		GinkgoT().Setenv("HOME", root)
		GinkgoT().Setenv("TZ", "UTC")
		GinkgoT().Setenv("MANAGER_PREDISPATCH_STATE_DIR", filepath.Join(root, "state"))
		GinkgoT().Setenv("SWEEP_GATE_BASE", filepath.Join(root, "sweep-gate-loop"))
		return root
	}

	runGate := func(root, stdin string, args ...string) gateResult {
		var stdout, stderr bytes.Buffer
		argv := append([]string{
			"--vault", filepath.Join(root, "vault"), "--subject", "AGoal",
		}, args...)
		exit := managerpredispatch.Run(
			context.Background(), argv, strings.NewReader(stdin), &stdout, &stderr,
		)
		return gateResult{exit: exit, stdout: stdout.String(), stderr: stderr.String()}
	}

	prime := func(root string) {
		Expect(runGate(root, table, "--write-payload").exit).To(Equal(0))
		saved := runGate(root, "", "--save")
		Expect(saved.exit).To(Equal(10), saved.stdout+saved.stderr)
		checked := runGate(root, "", "--check")
		Expect(checked.exit).To(Equal(0), checked.stdout+checked.stderr)
	}

	expectMoved := func(root string) {
		checked := runGate(root, "", "--check")
		Expect(checked.exit).To(Equal(10), checked.stdout+checked.stderr)
		Expect(checked.stdout).To(ContainSubstring("actionable set differs"))
		predicated := runGate(root, "", "--predicate")
		Expect(predicated.exit).To(Equal(1), predicated.stdout+predicated.stderr)
		Expect(predicated.stdout).To(ContainSubstring("NOT-FROZEN"))
	}

	It("returns NOT-FROZEN when a blocked_by blocker completes", func() {
		root := setupRoot()
		prime(root)
		writeFile(root, "vault/25 Tasks/Blocker.md", strings.Replace(taskBody,
			"status: in_progress", "status: completed", 1))
		expectMoved(root)
	})

	It("returns NOT-FROZEN when a new ready-to-start row appears", func() {
		root := setupRoot()
		prime(root)
		writeFile(root, "vault/25 Tasks/NewTask.md", strings.Replace(taskBody,
			"status: in_progress", "status: next", 1))
		expectMoved(root)
	})

	It("returns NOT-FROZEN when a defer_date crosses into the past", func() {
		root := setupRoot()
		writeFile(root, "vault/25 Tasks/Deferred.md", strings.Replace(taskBody,
			"phase: execution", "phase: execution\ndefer_date: \"2099-01-01\"", 1))
		prime(root)
		writeFile(root, "vault/25 Tasks/Deferred.md", strings.Replace(taskBody,
			"phase: execution", "phase: execution\ndefer_date: \"2020-01-01\"", 1))
		expectMoved(root)
	})
})
