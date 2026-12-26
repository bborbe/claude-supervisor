// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package managerpredispatch_test

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/bborbe/claude-supervisor/pkg/managerpredispatch"
)

// DoD10: a finished row (completed or aborted) must not move the live digest
// when its session reading flips between live and absent — a finished row's
// liveness cannot change what the act leg would do. An active row keeps the
// old behaviour: its liveness flip still reads NOT-FROZEN.
var _ = Describe("live digest finished rows", func() {
	const goalBody = `---
page_type: goal
---
Tags: [[Goal]]

---

# Tasks

1. [[Finished]]
`

	const finishedTaskBody = `---
status: completed
phase: done
claude_session_id: finished-session
goals:
    - '[[AGoal]]'
---
Tags: [[Task]]

---

# Tasks

- [x] done

# Progress

`

	const activeTaskBody = `---
status: in_progress
phase: execution
claude_session_id: active-session
goals:
    - '[[AGoal]]'
---
Tags: [[Task]]

---

# Tasks

- [ ] one

# Progress

`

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

	setupRoot := func(taskBody string) string {
		root := GinkgoT().TempDir()
		realRoot, err := filepath.EvalSymlinks(root)
		Expect(err).NotTo(HaveOccurred())
		root = realRoot
		writeFile(root, "vault/24 Goals/AGoal.md", goalBody)
		writeFile(root, "vault/25 Tasks/Finished.md", taskBody)
		Expect(os.MkdirAll(filepath.Join(root, "vault", "23 Topics"), 0o755)).To(Succeed())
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
			"--vault", filepath.Join(root, "vault"), "--subject", "AGoal",
		}, args...)
		exit := managerpredispatch.Run(
			context.Background(), argv, strings.NewReader(stdin), &stdout, &stderr,
		)
		return gateResult{exit: exit, stdout: stdout.String(), stderr: stderr.String()}
	}

	// prime saves a snapshot with the row's session absent (liveness none).
	prime := func(root, name string) {
		table := fmt.Sprintf("Subject: AGoal\n+---+\n| %s |\n+---+\n", name)
		Expect(runGate(root, table, "--write-payload").exit).To(Equal(0))
		saved := runGate(root, "", "--save")
		Expect(saved.exit).To(Equal(10), saved.stdout+saved.stderr)
		checked := runGate(root, "", "--check")
		Expect(checked.exit).To(Equal(0), checked.stdout+checked.stderr)
		predicated := runGate(root, "", "--predicate")
		Expect(predicated.exit).To(Equal(0), predicated.stdout+predicated.stderr)
		Expect(predicated.stdout).To(ContainSubstring("FROZEN"))
	}

	// addLiveRegistry makes sid read live: the registry record carries this test
	// process's pid with no procStart, so identity is UNKNOWN and the row counts
	// live — the same flip that previously moved the live digest.
	addLiveRegistry := func(root, sid string) {
		body := fmt.Sprintf(
			`{"sessionId":%q,"pid":%d,"status":"idle","name":%q}`,
			sid, os.Getpid(), sid,
		)
		writeFile(root, ".claude/sessions/1.json", body)
	}

	// addClosedTranscript writes a closed-clean closer so the finished live row has
	// no reap notice due: an OPEN or UNREADABLE closer is reaped as before and
	// reads NOT-FROZEN.
	addClosedTranscript := func(root, sid string) {
		line := `{"type": "assistant", "timestamp": "2026-12-26T00:00:00.000Z", "message": {"role": "assistant", "content": [{"type": "text", "text": "👤 You: nothing — session closed"}]}}`
		writeFile(root, ".claude/projects/project-1/"+sid+".jsonl", line+"\n")
	}

	It("stays FROZEN when a completed row's liveness flips live", func() {
		root := setupRoot(finishedTaskBody)
		addClosedTranscript(root, "finished-session")
		prime(root, "Finished")
		addLiveRegistry(root, "finished-session")
		predicated := runGate(root, "", "--predicate")
		Expect(predicated.exit).To(Equal(0), predicated.stdout+predicated.stderr)
		Expect(predicated.stdout).To(ContainSubstring("FROZEN"))
	})

	It("stays FROZEN when an aborted row's liveness flips live", func() {
		root := setupRoot(strings.Replace(finishedTaskBody,
			"status: completed", "status: aborted", 1))
		prime(root, "Finished")
		addLiveRegistry(root, "finished-session")
		predicated := runGate(root, "", "--predicate")
		Expect(predicated.exit).To(Equal(0), predicated.stdout+predicated.stderr)
		Expect(predicated.stdout).To(ContainSubstring("FROZEN"))
	})

	It("reads NOT-FROZEN when an active row's liveness flips live", func() {
		// A recent last_auto_resume keeps the dead row inside the crash-loop cap,
		// so the flip to live is what moves the live digest.
		recent := time.Now().Add(-10 * time.Minute).UTC().Format(time.RFC3339)
		body := strings.Replace(activeTaskBody,
			"goals:\n", "last_auto_resume: \""+recent+"\"\ngoals:\n", 1)
		root := setupRoot(body)
		prime(root, "Finished")
		addLiveRegistry(root, "active-session")
		predicated := runGate(root, "", "--predicate")
		Expect(predicated.exit).To(Equal(1), predicated.stdout+predicated.stderr)
		Expect(predicated.stdout).To(ContainSubstring("NOT-FROZEN"))
	})
})
