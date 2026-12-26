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

// The frozen-tree predicate's deferred set: a topic subject carrying a future
// defer_date must answer FROZEN once the stored sweep has saved the same
// deferred set, and NOT-FROZEN when a tracked file moves or a stored future
// defer crosses now.
var _ = Describe("frozen-tree predicate and deferred rows", func() {
	const topicBody = `---
page_type: topic
---
Tags: [[Topic]]

---

## Goals

- [[AGoal]]
`

	const goalBody = `---
page_type: goal
---
Tags: [[Goal]]

---

# Tasks

1. [[Deferred]]
`

	const taskBody = `---
status: in_progress
phase: execution
defer_date: "2099-01-01"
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

	const table = "Subject: Topic One\n+---+\n| Deferred |\n+---+\n"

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
		writeFile(root, "vault/23 Topics/Topic One.md", topicBody)
		writeFile(root, "vault/24 Goals/AGoal.md", goalBody)
		writeFile(root, "vault/25 Tasks/Deferred.md", taskBody)
		restoreVaultAPI := wireDiskVaultAPI(root)
		DeferCleanup(restoreVaultAPI)
		GinkgoT().Setenv("HOME", root)
		GinkgoT().Setenv("TZ", "UTC")
		GinkgoT().Setenv("CLAUDE_CODE_SESSION_ID", "test-session")
		GinkgoT().Setenv("MANAGER_PREDISPATCH_STATE_DIR", filepath.Join(root, "state"))
		GinkgoT().Setenv("SWEEP_GATE_BASE", filepath.Join(root, "sweep-gate-loop"))
		GinkgoT().Setenv("ATTENTION_STATE_DIR", filepath.Join(root, "attention"))
		GinkgoT().Setenv("SUPERVISOR_OPEN_ITEMS_DIR", filepath.Join(root, "open-items"))
		GinkgoT().Setenv("SUPERVISOR_SESSION_HOLDS", filepath.Join(root, "session-holds.json"))
		return root
	}

	runGate := func(root, stdin string, args ...string) gateResult {
		var stdout, stderr bytes.Buffer
		argv := append([]string{
			"--vault", filepath.Join(root, "vault"), "--subject", "Topic One",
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
	}

	It("answers FROZEN for an unchanged topic subject carrying a future defer_date", func() {
		root := setupRoot()
		prime(root)
		predicated := runGate(root, "", "--predicate")
		Expect(predicated.exit).To(Equal(0), predicated.stdout+predicated.stderr)
		Expect(predicated.stdout).To(HavePrefix("FROZEN"))
	})

	It("answers NOT-FROZEN when a tracked file actually moves", func() {
		root := setupRoot()
		prime(root)
		writeFile(root, "vault/25 Tasks/Deferred.md", strings.Replace(taskBody,
			"status: in_progress", "status: completed", 1))
		predicated := runGate(root, "", "--predicate")
		Expect(predicated.exit).To(Equal(1), predicated.stdout+predicated.stderr)
		Expect(predicated.stdout).To(ContainSubstring("NOT-FROZEN"))
	})

	It("answers NOT-FROZEN naming the row when a stored future defer crosses now", func() {
		root := setupRoot()
		prime(root)
		writeFile(root, "vault/25 Tasks/Deferred.md", strings.Replace(taskBody,
			`defer_date: "2099-01-01"`, `defer_date: "2020-01-01"`, 1))
		predicated := runGate(root, "", "--predicate")
		Expect(predicated.exit).To(Equal(1), predicated.stdout+predicated.stderr)
		Expect(predicated.stdout).To(ContainSubstring("NOT-FROZEN"))
		Expect(predicated.stdout).To(ContainSubstring("defer moved for 'Deferred'"))
	})
})
