// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package managerliveness_test

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"time"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"

	libtime "github.com/bborbe/time"

	"github.com/bborbe/claude-supervisor/pkg/managerliveness"
)

// pageClearCall records one ClearStanddownFields invocation.
type pageClearCall struct {
	kind    string
	vault   string
	subject string
}

// recordingPageClearer records the calls the resume and clear-standdown paths
// make, and returns whatever reasons the test injects.
type recordingPageClearer struct {
	calls   []pageClearCall
	reasons []string
}

func (c *recordingPageClearer) ClearStanddownFields(
	_ context.Context, kind, vault, subject string,
) []string {
	c.calls = append(c.calls, pageClearCall{kind: kind, vault: vault, subject: subject})
	return c.reasons
}

// writePage creates a goal page under the temp vault and returns its path.
func writePage(vault, name, body string) string {
	page := filepath.Join(vault, "24 Goals", name+".md")
	gomega.Expect(os.MkdirAll(filepath.Dir(page), 0o755)).To(gomega.Succeed())
	gomega.Expect(os.WriteFile(page, []byte(body), 0o644)).To(gomega.Succeed())
	return page
}

var _ = ginkgo.Describe("the page clear on resume and clear-standdown", func() {
	var (
		ctx    context.Context
		state  string
		vault  string
		env    map[string]string
		stdout *bytes.Buffer
		stderr *bytes.Buffer
		pages  *recordingPageClearer
		runner *managerliveness.Runner
	)
	ginkgo.BeforeEach(func() {
		ctx = context.Background()
		state = ginkgo.GinkgoT().TempDir()
		vault = ginkgo.GinkgoT().TempDir()
		env = map[string]string{"MANAGER_LIVENESS_STATE_DIR": state}
		stdout, stderr = &bytes.Buffer{}, &bytes.Buffer{}
		pages = &recordingPageClearer{}
		runner = managerliveness.NewRunner(stdout, stderr)
		runner.Config = managerliveness.ConfigFromEnv(func(name string) (string, bool) {
			value, ok := env[name]
			return value, ok
		})
		runner.Getenv = func(name string) string { return env[name] }
		runner.Now = libtime.CurrentDateTimeGetterFunc(func() libtime.DateTime {
			return libtime.DateTime(time.Unix(baseNow, 0))
		})
		runner.Workers = fakeWorkers{known: true}
		runner.Registrar = managerliveness.NewFileFleetRegistrar(filepath.Join(state, "wm"))
		runner.Pages = pages
	})

	ginkgo.It("clears the page on --arm --resume, with the branch's kind and the vault", func() {
		writePage(vault, "My Goal", "---\nrunning: false\nstopped: true\nstop_date: 2026-12-13T18:57:24+01:00\n---\n")
		code := runner.Run(ctx, []string{
			"--arm", "--resume", "--subject", "My Goal", "--branch", "goal",
			"--interval", "900", "--vault", vault,
		})
		gomega.Expect(code).To(gomega.Equal(0))
		gomega.Expect(pages.calls).To(gomega.Equal([]pageClearCall{
			{kind: "goal", vault: vault, subject: "My Goal"},
		}))
		gomega.Expect(stdout.String()).To(gomega.Equal("armed goal--my-goal interval=900s resumed\n"))
	})

	ginkgo.It("reports UNARMED and keeps the marker when the page clear is refused on resume", func() {
		pages.reasons = []string{"running: write refused"}
		writePage(vault, "My Goal", "---\nrunning: false\nstopped: true\n---\n")
		marker := filepath.Join(state, "goal--my-goal.stopped")
		reset := filepath.Join(state, "goal--my-goal.reset")
		gomega.Expect(os.WriteFile(marker, []byte("x"), 0o644)).To(gomega.Succeed())
		gomega.Expect(os.WriteFile(reset, []byte("1760000000\n"), 0o644)).To(gomega.Succeed())
		code := runner.Run(ctx, []string{
			"--arm", "--resume", "--subject", "My Goal", "--branch", "goal",
			"--interval", "900", "--vault", vault,
		})
		gomega.Expect(code).To(gomega.Equal(1))
		gomega.Expect(stdout.String()).To(gomega.BeEmpty())
		gomega.Expect(stderr.String()).To(gomega.ContainSubstring(
			"refused: page not cleared (running: write refused) — the subject would still read stopped"))
		// The page goes first, so a refused clear must leave the marker for a retry.
		gomega.Expect(marker).To(gomega.BeAnExistingFile())
		// A refused resume must not write arm state or consume the reset epoch.
		gomega.Expect(filepath.Join(state, "goal--my-goal.cadence")).ToNot(gomega.BeAnExistingFile())
		gomega.Expect(reset).To(gomega.BeAnExistingFile())
	})

	ginkgo.It("leaves an active page (running: true) untouched on --clear-standdown", func() {
		body := "---\nrunning: true\n---\n"
		page := writePage(vault, "My Goal", body)
		marker := filepath.Join(state, "goal--my-goal.stopped")
		gomega.Expect(os.WriteFile(marker, []byte("x"), 0o644)).To(gomega.Succeed())
		code := runner.Run(ctx, []string{
			"--clear-standdown", "--subject", "My Goal", "--branch", "goal", "--vault", vault,
		})
		gomega.Expect(code).To(gomega.Equal(0))
		gomega.Expect(pages.calls).To(gomega.BeEmpty())
		after, err := os.ReadFile(page)
		gomega.Expect(err).ToNot(gomega.HaveOccurred())
		gomega.Expect(string(after)).To(gomega.Equal(body))
	})

	ginkgo.It("leaves an active page (running: true) untouched on --arm --resume", func() {
		body := "---\nrunning: true\n---\n"
		page := writePage(vault, "My Goal", body)
		code := runner.Run(ctx, []string{
			"--arm", "--resume", "--subject", "My Goal", "--branch", "goal",
			"--interval", "900", "--vault", vault,
		})
		gomega.Expect(code).To(gomega.Equal(0))
		gomega.Expect(pages.calls).To(gomega.BeEmpty())
		after, err := os.ReadFile(page)
		gomega.Expect(err).ToNot(gomega.HaveOccurred())
		gomega.Expect(string(after)).To(gomega.Equal(body))
	})

	ginkgo.It("lets running: true win over a stale stopped: true", func() {
		body := "---\nrunning: true\nstopped: true\n---\n"
		page := writePage(vault, "My Goal", body)
		code := runner.Run(ctx, []string{
			"--clear-standdown", "--subject", "My Goal", "--branch", "goal", "--vault", vault,
		})
		gomega.Expect(code).To(gomega.Equal(0))
		gomega.Expect(pages.calls).To(gomega.BeEmpty())
		after, err := os.ReadFile(page)
		gomega.Expect(err).ToNot(gomega.HaveOccurred())
		gomega.Expect(string(after)).To(gomega.Equal(body))
	})

	ginkgo.It("reads STOPPED, not STALE, when the cadence is stale and the page says running: false", func() {
		writePage(vault, "Probe Goal", "---\nrunning: false\n---\n")
		cadence := filepath.Join(state, "goal--probe-goal.cadence")
		gomega.Expect(os.WriteFile(cadence, []byte("900"), 0o644)).To(gomega.Succeed())
		old := time.Unix(baseNow-100000, 0)
		gomega.Expect(os.Chtimes(cadence, old, old)).To(gomega.Succeed())
		code := runner.Run(ctx, []string{
			"--state", "--subject", "Probe Goal", "--branch", "goal", "--vault", vault,
		})
		gomega.Expect(code).To(gomega.Equal(0))
		gomega.Expect(stdout.String()).To(gomega.HavePrefix("STOPPED\tgoal--probe-goal\t"))
		gomega.Expect(stdout.String()).To(gomega.ContainSubstring("page says running: false"))
	})

	ginkgo.It("writes no page field on a plain --arm", func() {
		code := runner.Run(ctx, []string{
			"--arm", "--subject", "My Goal", "--branch", "goal",
			"--interval", "900", "--vault", vault,
		})
		gomega.Expect(code).To(gomega.Equal(0))
		gomega.Expect(pages.calls).To(gomega.BeEmpty())
	})

	ginkgo.It("clears the page on --clear-standdown", func() {
		writePage(vault, "My Goal", "---\nrunning: false\nstopped: true\nstop_date: 2026-12-13T18:57:24+01:00\n---\n")
		code := runner.Run(ctx, []string{
			"--clear-standdown", "--subject", "My Goal", "--branch", "goal", "--vault", vault,
		})
		gomega.Expect(code).To(gomega.Equal(0))
		gomega.Expect(pages.calls).To(gomega.Equal([]pageClearCall{
			{kind: "goal", vault: vault, subject: "My Goal"},
		}))
	})

	ginkgo.It("keeps the marker when --clear-standdown cannot clear the page", func() {
		pages.reasons = []string{"stopped: write refused"}
		writePage(vault, "My Goal", "---\nstopped: true\n---\n")
		marker := filepath.Join(state, "goal--my-goal.stopped")
		gomega.Expect(os.WriteFile(marker, []byte("x"), 0o644)).To(gomega.Succeed())
		code := runner.Run(ctx, []string{
			"--clear-standdown", "--subject", "My Goal", "--branch", "goal", "--vault", vault,
		})
		gomega.Expect(code).To(gomega.Equal(1))
		gomega.Expect(stdout.String()).To(gomega.BeEmpty())
		gomega.Expect(stderr.String()).To(gomega.ContainSubstring(
			"page not cleared (stopped: write refused) — the subject still reads stopped"))
		gomega.Expect(marker).To(gomega.BeAnExistingFile())
	})

	ginkgo.It("leaves a page with no stand-down fields byte-identical on --clear-standdown", func() {
		body := "---\npage_type: goal\nstatus: in_progress\n---\nTags: [[Goal]]\n\nA clean page.\n"
		page := writePage(vault, "My Goal", body)
		before, err := os.ReadFile(page)
		gomega.Expect(err).ToNot(gomega.HaveOccurred())
		marker := filepath.Join(state, "goal--my-goal.stopped")
		gomega.Expect(os.WriteFile(marker, []byte("x"), 0o644)).To(gomega.Succeed())
		code := runner.Run(ctx, []string{
			"--clear-standdown", "--subject", "My Goal", "--branch", "goal", "--vault", vault,
		})
		gomega.Expect(code).To(gomega.Equal(0))
		gomega.Expect(pages.calls).To(gomega.BeEmpty())
		after, err := os.ReadFile(page)
		gomega.Expect(err).ToNot(gomega.HaveOccurred())
		gomega.Expect(after).To(gomega.Equal(before))
		gomega.Expect(marker).ToNot(gomega.BeAnExistingFile())
	})

	ginkgo.It("does not read STOPPED from a legacy stopped field with a fresh cadence", func() {
		// The legacy page fields are no longer a stand-down signal: only `running`
		// is read, so a fresh cadence reads OK.
		writePage(vault, "Probe Goal", "---\nstopped: true\nstop_date: 2026-12-13T18:57:24+01:00\n---\n")
		gomega.Expect(os.WriteFile(filepath.Join(state, "goal--probe-goal.cadence"), []byte("900"), 0o644)).
			To(gomega.Succeed())
		code := runner.Run(ctx, []string{
			"--state", "--subject", "Probe Goal", "--branch", "goal", "--vault", vault,
		})
		gomega.Expect(code).To(gomega.Equal(0))
		gomega.Expect(stdout.String()).To(gomega.HavePrefix("OK\tgoal--probe-goal\t"))
	})

	ginkgo.It("reads STOPPED when the page says running: false and the marker is gone", func() {
		// The Go stop path writes `running: false` with no `stopped`/`stop_date`.
		writePage(vault, "Probe Goal", "---\nrunning: false\n---\n")
		gomega.Expect(os.WriteFile(filepath.Join(state, "goal--probe-goal.cadence"), []byte("900"), 0o644)).
			To(gomega.Succeed())
		code := runner.Run(ctx, []string{
			"--state", "--subject", "Probe Goal", "--branch", "goal", "--vault", vault,
		})
		gomega.Expect(code).To(gomega.Equal(0))
		gomega.Expect(stdout.String()).To(gomega.HavePrefix("STOPPED\tgoal--probe-goal\t"))
		gomega.Expect(stdout.String()).To(gomega.ContainSubstring("page says running: false"))
	})

	ginkgo.It("does not read STOPPED from a marker when the page says running: true", func() {
		writePage(vault, "Probe Goal", "---\nrunning: true\n---\n")
		gomega.Expect(os.WriteFile(filepath.Join(state, "goal--probe-goal.cadence"), []byte("900"), 0o644)).
			To(gomega.Succeed())
		gomega.Expect(os.WriteFile(filepath.Join(state, "goal--probe-goal.stopped"), []byte("x"), 0o644)).
			To(gomega.Succeed())
		code := runner.Run(ctx, []string{
			"--state", "--subject", "Probe Goal", "--branch", "goal", "--vault", vault,
		})
		gomega.Expect(code).To(gomega.Equal(0))
		gomega.Expect(stdout.String()).To(gomega.HavePrefix("OK\tgoal--probe-goal\t"))
	})

	ginkgo.It("does not read STOPPED from a marker when the page has no running field", func() {
		writePage(vault, "Probe Goal", "---\nstatus: next\n---\n")
		gomega.Expect(os.WriteFile(filepath.Join(state, "goal--probe-goal.cadence"), []byte("900"), 0o644)).
			To(gomega.Succeed())
		gomega.Expect(os.WriteFile(filepath.Join(state, "goal--probe-goal.stopped"), []byte("x"), 0o644)).
			To(gomega.Succeed())
		code := runner.Run(ctx, []string{
			"--state", "--subject", "Probe Goal", "--branch", "goal", "--vault", vault,
		})
		gomega.Expect(code).To(gomega.Equal(0))
		gomega.Expect(stdout.String()).To(gomega.HavePrefix("OK\tgoal--probe-goal\t"))
	})

	ginkgo.It("leaves --state unchanged when the page says running: false", func() {
		body := "---\nrunning: false\n---\n"
		page := writePage(vault, "Probe Goal", body)
		code := runner.Run(ctx, []string{
			"--state", "--subject", "Probe Goal", "--branch", "goal", "--vault", vault,
		})
		gomega.Expect(code).To(gomega.Equal(0))
		gomega.Expect(stdout.String()).To(gomega.HavePrefix("STOPPED\tgoal--probe-goal\t"))
		// A --state read writes nothing: the page is byte-identical and no clear runs.
		after, err := os.ReadFile(page)
		gomega.Expect(err).ToNot(gomega.HaveOccurred())
		gomega.Expect(string(after)).To(gomega.Equal(body))
		gomega.Expect(pages.calls).To(gomega.BeEmpty())
	})

	ginkgo.It("passes no --vault to vault-cli, whose flag takes a name not the root path", func() {
		dir := ginkgo.GinkgoT().TempDir()
		out := filepath.Join(dir, "argv.log")
		script := filepath.Join(dir, "vault-cli-fake")
		gomega.Expect(os.WriteFile(script, []byte(
			"#!/bin/sh\nfor a in \"$@\"; do printf '%s\\n' \"$a\"; done >> "+out+"\n"), 0o755)).
			To(gomega.Succeed())
		reasons := managerliveness.VaultCLIPageClearer{Binary: script}.
			ClearStanddownFields(ctx, "goal", "/some/vault/root", "My Goal")
		gomega.Expect(reasons).To(gomega.BeEmpty())
		raw, err := os.ReadFile(out)
		gomega.Expect(err).ToNot(gomega.HaveOccurred())
		gomega.Expect(string(raw)).To(gomega.Equal(
			"goal\nclear\nMy Goal\nrunning\n" +
				"goal\nclear\nMy Goal\nstopped\n" +
				"goal\nclear\nMy Goal\nstop_date\n"))
	})

	ginkgo.It("fails loudly when vault-cli is missing, never as a silent no-op", func() {
		reasons := managerliveness.VaultCLIPageClearer{Binary: "/nonexistent/vault-cli"}.
			ClearStanddownFields(ctx, "goal", "/some/vault/root", "My Goal")
		gomega.Expect(reasons).To(gomega.ContainElement("vault-cli not found on PATH"))
	})

	ginkgo.It("reports vault-cli's 'not found in any vault' as a failure, not an absent page", func() {
		dir := ginkgo.GinkgoT().TempDir()
		script := filepath.Join(dir, "vault-cli-missing-page")
		gomega.Expect(os.WriteFile(script, []byte(
			"#!/bin/sh\necho 'Error: not found in any vault (tried: private-personal)' >&2\nexit 1\n"),
			0o755)).To(gomega.Succeed())
		reasons := managerliveness.VaultCLIPageClearer{Binary: script}.
			ClearStanddownFields(ctx, "goal", "/some/vault/root", "Missing Goal")
		gomega.Expect(reasons).ToNot(gomega.BeEmpty())
		gomega.Expect(reasons[0]).To(gomega.ContainSubstring("not found in any vault"))
	})

	ginkgo.It("rejects a subject that starts with a dash", func() {
		reasons := managerliveness.VaultCLIPageClearer{Binary: "/nonexistent/vault-cli"}.
			ClearStanddownFields(ctx, "goal", "/some/vault/root", "--flag")
		gomega.Expect(reasons).To(gomega.ContainElement("subject must not start with '-'"))
	})

	ginkgo.It("treats a refused clear of an already-absent field as success", func() {
		dir := ginkgo.GinkgoT().TempDir()
		script := filepath.Join(dir, "vault-cli-absent-field")
		gomega.Expect(os.WriteFile(script, []byte(
			"#!/bin/sh\n"+
				"if [ \"$2\" = \"clear\" ]; then echo 'field not present' >&2; exit 1; fi\n"+
				"if [ \"$2\" = \"get\" ]; then exit 0; fi\n"+
				"exit 0\n"), 0o755)).To(gomega.Succeed())
		reasons := managerliveness.VaultCLIPageClearer{Binary: script}.
			ClearStanddownFields(ctx, "goal", "/some/vault/root", "My Goal")
		gomega.Expect(reasons).To(gomega.BeEmpty())
	})

	ginkgo.It("reports a refused clear when the field is still present afterwards", func() {
		dir := ginkgo.GinkgoT().TempDir()
		script := filepath.Join(dir, "vault-cli-field-present")
		gomega.Expect(os.WriteFile(script, []byte(
			"#!/bin/sh\n"+
				"if [ \"$2\" = \"clear\" ]; then echo 'write refused' >&2; exit 1; fi\n"+
				"if [ \"$2\" = \"get\" ]; then echo 'false'; exit 0; fi\n"+
				"exit 0\n"), 0o755)).To(gomega.Succeed())
		reasons := managerliveness.VaultCLIPageClearer{Binary: script}.
			ClearStanddownFields(ctx, "goal", "/some/vault/root", "My Goal")
		gomega.Expect(reasons).ToNot(gomega.BeEmpty())
		gomega.Expect(reasons[0]).To(gomega.ContainSubstring("write refused"))
	})

	ginkgo.It("fails closed when the page cannot be read, keeping the marker", func() {
		if os.Geteuid() == 0 {
			ginkgo.Skip("running as root: chmod 000 is still readable")
		}
		page := writePage(vault, "My Goal", "---\nstopped: true\n---\n")
		gomega.Expect(os.Chmod(page, 0o000)).To(gomega.Succeed())
		defer func() { _ = os.Chmod(page, 0o644) }()
		marker := filepath.Join(state, "goal--my-goal.stopped")
		gomega.Expect(os.WriteFile(marker, []byte("x"), 0o644)).To(gomega.Succeed())
		code := runner.Run(ctx, []string{
			"--clear-standdown", "--subject", "My Goal", "--branch", "goal", "--vault", vault,
		})
		gomega.Expect(code).To(gomega.Equal(1))
		gomega.Expect(stderr.String()).To(gomega.ContainSubstring("page unreadable"))
		gomega.Expect(marker).To(gomega.BeAnExistingFile())
	})

	ginkgo.It("reads running: no as stood down (Python truthiness spellings)", func() {
		writePage(vault, "My Goal", "---\nrunning: no\n---\n")
		code := runner.Run(ctx, []string{
			"--clear-standdown", "--subject", "My Goal", "--branch", "goal", "--vault", vault,
		})
		gomega.Expect(code).To(gomega.Equal(0))
		gomega.Expect(pages.calls).To(gomega.HaveLen(1))
	})

	ginkgo.It("clears a page left with only a stray stop_date by a partial clear", func() {
		writePage(vault, "My Goal", "---\nstop_date: 2026-12-13T18:57:24+01:00\n---\n")
		code := runner.Run(ctx, []string{
			"--clear-standdown", "--subject", "My Goal", "--branch", "goal", "--vault", vault,
		})
		gomega.Expect(code).To(gomega.Equal(0))
		gomega.Expect(pages.calls).To(gomega.HaveLen(1))
	})

	ginkgo.It("does not rewrite SLEEPING to STOPPED when the page says stopped", func() {
		writePage(vault, "Probe Goal", "---\nstopped: true\ndefer_date: 2099-01-01T00:00:00Z\n---\n")
		code := runner.Run(ctx, []string{
			"--state", "--subject", "Probe Goal", "--branch", "goal", "--vault", vault,
		})
		gomega.Expect(code).To(gomega.Equal(0))
		gomega.Expect(stdout.String()).To(gomega.HavePrefix("SLEEPING\tgoal--probe-goal\t"))
	})

	ginkgo.It("does not rewrite INVALID to STOPPED when the page says stopped", func() {
		writePage(vault, "Probe Goal", "---\nstopped: true\n---\n")
		gomega.Expect(os.WriteFile(filepath.Join(state, "goal--probe-goal.cadence"), []byte("not-an-int"), 0o644)).
			To(gomega.Succeed())
		code := runner.Run(ctx, []string{
			"--state", "--subject", "Probe Goal", "--branch", "goal", "--vault", vault,
		})
		gomega.Expect(code).To(gomega.Equal(0))
		gomega.Expect(stdout.String()).To(gomega.HavePrefix("INVALID\tgoal--probe-goal\t"))
	})
})
