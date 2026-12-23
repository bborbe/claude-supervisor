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
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/bborbe/claude-supervisor/pkg/managerpredispatch"
)

// A cluster Job writes its task page only at start and end, so a quiet page is
// not evidence the row is stuck: crossing 30 idle minutes must not flip the
// frozen-tree predicate for a cluster-agent row, while a Claude-session row
// (mode present or a legacy no-mode row owned by a person) must still flip it.
var _ = Describe("cluster-agent rows and the frozen-tree predicate", func() {
	const goalBody = `---
page_type: goal
---
Tags: [[Goal]]

---

# Tasks

1. [[Task]]
`

	taskBody := func(extra string) string {
		return "---\nstatus: in_progress\nphase: execution\n" + extra +
			"goals:\n    - '[[AGoal]]'\n---\nTags: [[Task]]\n\n---\n\n# Tasks\n\n" +
			"- [ ] one\n- [x] two\n\n# Progress\n\n"
	}

	const table = "Subject: AGoal\n+---+\n| Task |\n+---+\n"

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

	// prime captures the stored record while the pages are under 30 idle
	// minutes (stuck=false), then ages every task page past 30 minutes with no
	// write, so the live recomputation reads stuck=true.
	primeThenAge := func(root string, rels ...string) {
		Expect(runGate(root, table, "--write-payload").exit).To(Equal(0))
		saved := runGate(root, "", "--save")
		Expect(saved.exit).To(Equal(10), saved.stdout+saved.stderr)
		aged := time.Now().Add(-40 * time.Minute)
		for _, rel := range rels {
			path := filepath.Join(root, rel)
			Expect(os.Chtimes(path, aged, aged)).To(Succeed())
		}
	}

	It("answers FROZEN when only cluster-agent rows crossed 30 idle minutes", func() {
		root := setupRoot()
		writeFile(root, "vault/25 Tasks/Cluster One.md",
			taskBody("assignee: trading-strategy-prototype-agent\n"))
		writeFile(root, "vault/25 Tasks/Cluster Two.md",
			taskBody("assignee: service-analysis-agent\n"))
		primeThenAge(root, "vault/25 Tasks/Cluster One.md", "vault/25 Tasks/Cluster Two.md")
		predicated := runGate(root, "", "--predicate")
		Expect(predicated.exit).To(Equal(0), predicated.stdout+predicated.stderr)
		Expect(predicated.stdout).To(HavePrefix("FROZEN"))
	})

	It("answers NOT-FROZEN when a headless Claude-session row crossed 30 idle minutes", func() {
		root := setupRoot()
		writeFile(root, "vault/25 Tasks/Session Row.md",
			taskBody("mode: headless\nassignee: bborbe\n"))
		primeThenAge(root, "vault/25 Tasks/Session Row.md")
		predicated := runGate(root, "", "--predicate")
		Expect(predicated.exit).To(Equal(1), predicated.stdout+predicated.stderr)
		Expect(predicated.stdout).To(ContainSubstring("NOT-FROZEN"))
		Expect(predicated.stdout).To(ContainSubstring("the stored sweep's live inputs moved"))
	})

	It("answers NOT-FROZEN when a legacy no-mode row owned by a person crossed 30 idle minutes", func() {
		root := setupRoot()
		writeFile(root, "vault/25 Tasks/Legacy Row.md", taskBody("assignee: bborbe\n"))
		primeThenAge(root, "vault/25 Tasks/Legacy Row.md")
		predicated := runGate(root, "", "--predicate")
		Expect(predicated.exit).To(Equal(1), predicated.stdout+predicated.stderr)
		Expect(predicated.stdout).To(ContainSubstring("NOT-FROZEN"))
		Expect(predicated.stdout).To(ContainSubstring("the stored sweep's live inputs moved"))
	})
})
