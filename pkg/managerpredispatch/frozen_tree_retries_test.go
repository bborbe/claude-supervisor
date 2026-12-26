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
	"regexp"
	"strings"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/bborbe/claude-supervisor/pkg"
	"github.com/bborbe/claude-supervisor/pkg/managerpredispatch"
)

// The frozen-tree predicate's time-based retry inputs: the 30-minute
// crash-loop auto-resume and the repeated reap notice for a finished worker
// whose closer is still OPEN must read NOT-FROZEN; the same tree without either
// reads FROZEN. A newly dead or parked worker already moves the live digest and
// keeps reading NOT-FROZEN.
var _ = Describe("frozen-tree predicate and the time-based retries", func() {
	const goalBody = `---
page_type: goal
---
Tags: [[Goal]]

---

# Tasks

1. [[Orphan]]
`

	const orphanBody = `---
status: in_progress
phase: execution
claude_session_id: dead-session
goals:
    - '[[AGoal]]'
---
Tags: [[Task]]

---

# Tasks

- [ ] one

# Progress

`

	const finishedBody = `---
status: completed
phase: done
claude_session_id: finished-session
goals:
    - '[[AGoal]]'
---
Tags: [[Task]]

---

# Success Criteria

- [x] done

# Definition of Done

- [x] shipped

# Progress

`

	const table = "Subject: AGoal\n+---+\n| Orphan |\n+---+\n"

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

	setupRoot := func(taskName, taskBody string) string {
		root := GinkgoT().TempDir()
		realRoot, err := filepath.EvalSymlinks(root)
		Expect(err).NotTo(HaveOccurred())
		root = realRoot
		writeFile(root, "vault/24 Goals/AGoal.md", goalBody)
		writeFile(root, "vault/25 Tasks/"+taskName+".md", taskBody)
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

	prime := func(root string) {
		Expect(runGate(root, table, "--write-payload").exit).To(Equal(0))
		saved := runGate(root, "", "--save")
		Expect(saved.exit).To(Equal(10), saved.stdout+saved.stderr)
	}

	addLiveRegistry := func(root, sid string) {
		body := fmt.Sprintf(
			`{"sessionId":%q,"pid":%d,"status":"idle","name":%q}`,
			sid, os.Getpid(), sid,
		)
		writeFile(root, ".claude/sessions/1.json", body)
	}

	addTranscript := func(root, sid, closerLine string) {
		line := fmt.Sprintf(
			`{"type": "assistant", "timestamp": "2026-12-26T00:00:00.000Z", "message": {"role": "assistant", "content": [{"type": "text", "text": %q}]}}`,
			closerLine,
		)
		writeFile(root, ".claude/projects/project-1/"+sid+".jsonl", line+"\n")
	}

	// useListFieldsAPI swaps the vault-api fake for one whose task rows serve
	// ProgressHash and Met, the way vault-api's list projection does, so
	// taskFromRow reads no page body and the retry checks must fetch it lazily.
	// failPageFor makes one task's page read fail.
	useListFieldsAPI := func(root, failPageFor string) {
		previous := managerpredispatch.VaultAPIClient
		managerpredispatch.VaultAPIClient = &listFieldsVaultAPI{
			inner:       &diskVaultAPI{root: root},
			failPageFor: failPageFor,
		}
		DeferCleanup(func() { managerpredispatch.VaultAPIClient = previous })
	}

	// useProductionPageAPI serves the page the way vault-api's record endpoint
	// does: the frontmatter map plus the body after the closing fence, so the
	// body carries no frontmatter block and last_auto_resume can only come
	// from the map.
	useProductionPageAPI := func(root string) {
		previous := managerpredispatch.VaultAPIClient
		managerpredispatch.VaultAPIClient = &productionPageVaultAPI{
			inner: &diskVaultAPI{root: root},
		}
		DeferCleanup(func() { managerpredispatch.VaultAPIClient = previous })
	}

	orphanWithResume := func(resumeAgo time.Duration) string {
		stamp := time.Now().Add(-resumeAgo).UTC().Format(time.RFC3339)
		return strings.Replace(orphanBody,
			"goals:\n", "last_auto_resume: \""+stamp+"\"\ngoals:\n", 1)
	}

	It("reads NOT-FROZEN when a 30-minute crash-loop auto-resume is due", func() {
		root := setupRoot("Orphan", orphanWithResume(40*time.Minute))
		prime(root)
		predicated := runGate(root, "", "--predicate")
		Expect(predicated.exit).To(Equal(1), predicated.stdout+predicated.stderr)
		Expect(predicated.stdout).To(ContainSubstring("NOT-FROZEN"))
		Expect(predicated.stdout).To(ContainSubstring("crash-loop auto-resume due for 'Orphan'"))
	})

	It("reads FROZEN when the crash-loop cap is still inside its window", func() {
		root := setupRoot("Orphan", orphanWithResume(10*time.Minute))
		prime(root)
		predicated := runGate(root, "", "--predicate")
		Expect(predicated.exit).To(Equal(0), predicated.stdout+predicated.stderr)
		Expect(predicated.stdout).To(HavePrefix("FROZEN"))
	})

	It("reads last_auto_resume from the frontmatter map when the body has none", func() {
		root := setupRoot("Orphan", orphanWithResume(10*time.Minute))
		useProductionPageAPI(root)
		prime(root)
		predicated := runGate(root, "", "--predicate")
		Expect(predicated.exit).To(Equal(0), predicated.stdout+predicated.stderr)
		Expect(predicated.stdout).To(HavePrefix("FROZEN"))
	})

	It("reads NOT-FROZEN when the frontmatter map's stamp is past the window", func() {
		root := setupRoot("Orphan", orphanWithResume(40*time.Minute))
		useProductionPageAPI(root)
		prime(root)
		predicated := runGate(root, "", "--predicate")
		Expect(predicated.exit).To(Equal(1), predicated.stdout+predicated.stderr)
		Expect(predicated.stdout).To(ContainSubstring("crash-loop auto-resume due for 'Orphan'"))
	})

	It("reads NOT-FROZEN when a dead row has no last_auto_resume", func() {
		root := setupRoot("Orphan", orphanBody)
		prime(root)
		predicated := runGate(root, "", "--predicate")
		Expect(predicated.exit).To(Equal(1), predicated.stdout+predicated.stderr)
		Expect(predicated.stdout).To(ContainSubstring("no last_auto_resume — never auto-resumed"))
	})

	It("reads NOT-FROZEN when last_auto_resume is unparseable", func() {
		body := strings.Replace(orphanBody,
			"goals:\n", "last_auto_resume: \"not-a-date\"\ngoals:\n", 1)
		root := setupRoot("Orphan", body)
		prime(root)
		predicated := runGate(root, "", "--predicate")
		Expect(predicated.exit).To(Equal(1), predicated.stdout+predicated.stderr)
		Expect(predicated.stdout).To(ContainSubstring("unreadable last_auto_resume"))
	})

	It("reads NOT-FROZEN when a finished worker's closer is still OPEN", func() {
		root := setupRoot("Finished", finishedBody)
		addLiveRegistry(root, "finished-session")
		addTranscript(root, "finished-session", "👤 You: nothing")
		prime(root)
		predicated := runGate(root, "", "--predicate")
		Expect(predicated.exit).To(Equal(1), predicated.stdout+predicated.stderr)
		Expect(predicated.stdout).To(ContainSubstring("NOT-FROZEN"))
		Expect(predicated.stdout).To(ContainSubstring("reap notice due for 'Finished'"))
	})

	It("reads FROZEN when the finished worker's closer is CLOSED", func() {
		root := setupRoot("Finished", finishedBody)
		addLiveRegistry(root, "finished-session")
		addTranscript(root, "finished-session", "👤 You: nothing — session closed")
		prime(root)
		predicated := runGate(root, "", "--predicate")
		Expect(predicated.exit).To(Equal(0), predicated.stdout+predicated.stderr)
		Expect(predicated.stdout).To(HavePrefix("FROZEN"))
	})

	It("reads NOT-FROZEN when a finished worker's closer is UNREADABLE", func() {
		root := setupRoot("Finished", finishedBody)
		addLiveRegistry(root, "finished-session")
		prime(root)
		predicated := runGate(root, "", "--predicate")
		Expect(predicated.exit).To(Equal(1), predicated.stdout+predicated.stderr)
		Expect(predicated.stdout).To(ContainSubstring("NOT-FROZEN"))
		Expect(predicated.stdout).To(ContainSubstring("reap notice due for 'Finished'"))
	})

	It("reads the page lazily when the row serves ProgressHash and Met", func() {
		root := setupRoot("Orphan", orphanWithResume(40*time.Minute))
		useListFieldsAPI(root, "")
		prime(root)
		predicated := runGate(root, "", "--predicate")
		Expect(predicated.exit).To(Equal(1), predicated.stdout+predicated.stderr)
		Expect(predicated.stdout).To(ContainSubstring("crash-loop auto-resume due for 'Orphan'"))
	})

	It("reads FROZEN when the row serves ProgressHash and Met and no retry is due", func() {
		root := setupRoot("Orphan", orphanWithResume(10*time.Minute))
		useListFieldsAPI(root, "")
		prime(root)
		predicated := runGate(root, "", "--predicate")
		Expect(predicated.exit).To(Equal(0), predicated.stdout+predicated.stderr)
		Expect(predicated.stdout).To(HavePrefix("FROZEN"))
	})

	It("reads NOT-FROZEN when the retry page read fails", func() {
		root := setupRoot("Orphan", orphanWithResume(40*time.Minute))
		useListFieldsAPI(root, "Orphan")
		prime(root)
		predicated := runGate(root, "", "--predicate")
		Expect(predicated.exit).To(Equal(1), predicated.stdout+predicated.stderr)
		Expect(predicated.stdout).To(ContainSubstring("retry inputs unreadable for 'Orphan'"))
	})

	It("reads FROZEN when the finished worker's closer is PARKED", func() {
		root := setupRoot("Finished", finishedBody)
		addLiveRegistry(root, "finished-session")
		addTranscript(root, "finished-session", "👤 You: pick — 1. restart the daemon")
		prime(root)
		predicated := runGate(root, "", "--predicate")
		Expect(predicated.exit).To(Equal(0), predicated.stdout+predicated.stderr)
		Expect(predicated.stdout).To(HavePrefix("FROZEN"))
	})

	It("still reads NOT-FROZEN when a live worker dies", func() {
		root := setupRoot("Orphan", orphanBody)
		addLiveRegistry(root, "dead-session")
		prime(root)
		Expect(os.Remove(filepath.Join(root, ".claude/sessions/1.json"))).To(Succeed())
		predicated := runGate(root, "", "--predicate")
		Expect(predicated.exit).To(Equal(1), predicated.stdout+predicated.stderr)
		Expect(predicated.stdout).To(ContainSubstring("NOT-FROZEN"))
	})

	It("still reads NOT-FROZEN when a live worker parks on an open gate", func() {
		root := setupRoot("Orphan", orphanBody)
		addLiveRegistry(root, "dead-session")
		prime(root)
		writeFile(root, "attention/dead-session.needs.json",
			`{"session_id":"dead-session","state":"open","kind":"question","detail":"waiting on the operator"}`)
		predicated := runGate(root, "", "--predicate")
		Expect(predicated.exit).To(Equal(1), predicated.stdout+predicated.stderr)
		Expect(predicated.stdout).To(ContainSubstring("NOT-FROZEN"))
	})
})

// listFieldsVaultAPI serves the list projection's body-derived fields
// (ProgressHash, Met) the way vault-api does, so taskFromRow never reads the
// page and the retry checks must fetch it lazily through taskPage.
type listFieldsVaultAPI struct {
	inner       *diskVaultAPI
	failPageFor string
}

func (a *listFieldsVaultAPI) ListVault(
	ctx context.Context, kind, vault string,
) ([]pkg.VaultAPIRow, error) {
	rows, err := a.inner.ListVault(ctx, kind, vault)
	if err != nil {
		return nil, err
	}
	if kind == "task" {
		for i := range rows {
			hash, met := "served-hash", "—"
			rows[i].ProgressHash = &hash
			rows[i].Met = &met
		}
	}
	return rows, nil
}

func (a *listFieldsVaultAPI) Page(
	ctx context.Context, kind, id, vault string,
) (pkg.VaultAPIPage, error) {
	if a.failPageFor != "" && id == a.failPageFor {
		return pkg.VaultAPIPage{}, fmt.Errorf("vault-api page read failed")
	}
	return a.inner.Page(ctx, kind, id, vault)
}

// productionPageVaultAPI serves the page the way vault-api's record endpoint
// does: the frontmatter map plus the body AFTER the closing fence.
type productionPageVaultAPI struct {
	inner *diskVaultAPI
}

func (a *productionPageVaultAPI) ListVault(
	ctx context.Context, kind, vault string,
) ([]pkg.VaultAPIRow, error) {
	return a.inner.ListVault(ctx, kind, vault)
}

func (a *productionPageVaultAPI) Page(
	ctx context.Context, kind, id, vault string,
) (pkg.VaultAPIPage, error) {
	page, err := a.inner.Page(ctx, kind, id, vault)
	if err != nil {
		return page, err
	}
	page.Body = stripBodyFrontmatter(page.Body)
	return page, nil
}

var bodyFrontmatterRe = regexp.MustCompile(`(?s)\A---\n.*?\n---\n`)

func stripBodyFrontmatter(text string) string {
	return bodyFrontmatterRe.ReplaceAllString(text, "")
}

// The topic act leg's gate reads this marker before honouring a FROZEN verdict: a
// wrapper without the retry inputs cannot answer FROZEN for a due crash-loop
// auto-resume or reap notice, so an older binary must keep dispatching.
var _ = Describe("retry-inputs capability marker", func() {
	It("answers the marker without a vault", func() {
		var stdout, stderr bytes.Buffer
		exit := managerpredispatch.Run(
			context.Background(), []string{"--retry-inputs"},
			strings.NewReader(""), &stdout, &stderr,
		)
		Expect(exit).To(Equal(0), stderr.String())
		Expect(stdout.String()).To(ContainSubstring("retry-inputs: crash-loop-auto-resume,reap-notice-open"))
	})
})
