// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package managerliveness_test

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"time"

	libtime "github.com/bborbe/time"
	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"

	"github.com/bborbe/claude-supervisor/pkg/managerliveness"
)

var _ = ginkgo.Describe("--check", func() {
	var (
		ctx      context.Context
		root     string
		state    string
		projects string
		gate     string
		stdout   *bytes.Buffer
		stderr   *bytes.Buffer
		runner   *managerliveness.Runner
	)

	ginkgo.BeforeEach(func() {
		ctx = context.Background()
		root = ginkgo.GinkgoT().TempDir()
		state = filepath.Join(root, "state")
		projects = filepath.Join(root, "projects")
		gate = filepath.Join(root, "gate")
		gomega.Expect(os.MkdirAll(state, 0o755)).To(gomega.Succeed())
		gomega.Expect(os.MkdirAll(filepath.Join(projects, "-proj"), 0o755)).To(gomega.Succeed())
		gomega.Expect(os.MkdirAll(filepath.Join(gate, "vault"), 0o755)).To(gomega.Succeed())
		env := map[string]string{
			"MANAGER_LIVENESS_STATE_DIR":      state,
			"MANAGER_TRANSCRIPT_PROJECTS_DIR": projects,
			"MANAGER_GATE_LOOP_STATE_DIR":     gate,
		}
		stdout, stderr = &bytes.Buffer{}, &bytes.Buffer{}
		runner = managerliveness.NewRunner(stdout, stderr)
		runner.Config = managerliveness.ConfigFromEnv(func(name string) (string, bool) {
			value, ok := env[name]
			return value, ok
		})
		runner.Getenv = func(string) string { return "" }
		runner.Now = libtime.CurrentDateTimeGetterFunc(func() libtime.DateTime {
			return libtime.DateTime(time.Unix(baseNow, 0))
		})
		runner.Workers = fakeWorkers{known: true}
	})

	write := func(rel, content string, age float64) {
		target := filepath.Join(root, rel)
		gomega.Expect(os.MkdirAll(filepath.Dir(target), 0o755)).To(gomega.Succeed())
		gomega.Expect(os.WriteFile(target, []byte(content), 0o644)).To(gomega.Succeed())
		setMtime(target, baseNow-age)
	}

	// lapsed seeds a goal record that classifies LAPSED: a 60s cadence 400s old
	// (past the 5x declared cap of 300s) while the session transcript moved 60s ago.
	seedLapsed := func(slug, sessionID string) {
		write("state/"+slug+".cadence", "60\n", 400)
		write("state/"+slug+".session", sessionID+"\n", 400)
		write("projects/-proj/"+sessionID+".jsonl", "{}\n", 60)
	}

	readPending := func() map[string]map[string]any {
		raw, err := os.ReadFile(filepath.Join(state, "liveness-pending.json"))
		if os.IsNotExist(err) {
			return map[string]map[string]any{}
		}
		gomega.Expect(err).ToNot(gomega.HaveOccurred())
		var pending map[string]map[string]any
		gomega.Expect(json.Unmarshal(raw, &pending)).To(gomega.Succeed())
		return pending
	}

	ginkgo.It("creates the pending escalation and emits LAPSED for a lapsed fixture", func() {
		seedLapsed("goal--lapsed-goal", "sess-lapsed")
		code := runner.Run(ctx, []string{"--check"})
		gomega.Expect(code).To(gomega.Equal(managerliveness.ExitStale))
		gomega.Expect(stdout.String()).To(gomega.ContainSubstring("LAPSED goal--lapsed-goal "))
		gomega.Expect(stdout.String()).To(gomega.ContainSubstring("age=400s"))
		pending := readPending()
		gomega.Expect(pending).To(gomega.HaveKey("goal--lapsed-goal"))
		gomega.Expect(pending["goal--lapsed-goal"]["detail"]).To(gomega.ContainSubstring("lapsed"))
	})

	ginkgo.It("raises nothing for WORKING, IDLE, OK, SLEEPING and a stale-inside-one-period reading", func() {
		// OK: 60s cadence 60s old.
		write("state/goal--ok-goal.cadence", "60\n", 60)
		// WORKING: past the limit (240s) but inside the hard cap (300s), work fresh.
		write("state/goal--working-goal.cadence", "60\n", 260)
		write("state/goal--working-goal.session", "sess-working\n", 260)
		write("projects/-proj/sess-working.jsonl", "{}\n", 60)
		// IDLE: past the hard cap, no work, gate watched.
		write("state/goal--idle-goal.cadence", "60\n", 400)
		write("gate/vault/idle-goal.heartbeat", "", 100)
		// SLEEPING: future sleep marker outranks the stale cadence.
		write("state/goal--sleeping-goal.cadence", "60\n", 400)
		write("state/goal--sleeping-goal.sleeping", isoAt(3600), 400)
		// A STALE reading inside one observed period: the age is inside the limit,
		// so it classifies OK.
		write("state/goal--fresh-goal.cadence", "60\n", 30)

		code := runner.Run(ctx, []string{"--check"})
		gomega.Expect(code).To(gomega.Equal(0))
		gomega.Expect(strings.TrimSpace(stdout.String())).To(gomega.BeEmpty())
		gomega.Expect(readPending()).To(gomega.BeEmpty())
	})

	ginkgo.It("treats an idle topic-tier manager as IDLE while the sweep gate watches it", func() {
		// The topic tier's model timer is gone: an idle topic manager produces no
		// rounds between changes, so the gate-driven exemption covers topic-- too.
		write("state/topic--idle-topic.cadence", "60\n", 400)
		write("gate/vault/idle-topic.heartbeat", "", 100)

		code := runner.Run(ctx, []string{"--check"})
		gomega.Expect(code).To(gomega.Equal(0))
		gomega.Expect(stdout.String()).ToNot(gomega.ContainSubstring("STALE"))
		gomega.Expect(readPending()).To(gomega.BeEmpty())
	})

	ginkgo.It("still reads STALE for an idle topic manager the gate does not watch", func() {
		write("state/topic--unwatched-topic.cadence", "60\n", 400)

		code := runner.Run(ctx, []string{"--check"})
		gomega.Expect(code).To(gomega.Equal(managerliveness.ExitStale))
		gomega.Expect(stdout.String()).To(gomega.ContainSubstring("STALE topic--unwatched-topic "))
	})

	ginkgo.It("raises no lapse for a stood-down manager or a terminal subject", func() {
		// Stood down: a stale cadence plus the .reset record --stop writes.
		write("state/goal--stood-down-goal.cadence", "60\n", 400)
		write("state/goal--stood-down-goal.reset", "1760000000\n", 60)
		// Terminal: a closed subject that never armed has no cadence record and
		// reads UNARMED — the default branch, not a lapse.
		write("state/goal--terminal-goal.reset", "1760000000\n", 60)

		code := runner.Run(ctx, []string{"--check"})
		gomega.Expect(code).To(gomega.Equal(0))
		gomega.Expect(stdout.String()).ToNot(gomega.ContainSubstring("LAPSED"))
		gomega.Expect(stdout.String()).ToNot(gomega.ContainSubstring("STALE"))
		gomega.Expect(readPending()).To(gomega.BeEmpty())
	})

	ginkgo.It("keeps the existing STALE escalation and never words it LAPSED", func() {
		// STALE: past the limit and past the hard cap, with no moving transcript.
		write("state/goal--stale-goal.cadence", "60\n", 400)
		code := runner.Run(ctx, []string{"--check"})
		gomega.Expect(code).To(gomega.Equal(managerliveness.ExitStale))
		gomega.Expect(stdout.String()).To(gomega.ContainSubstring("STALE goal--stale-goal "))
		gomega.Expect(stdout.String()).ToNot(gomega.ContainSubstring("LAPSED"))
		gomega.Expect(readPending()).To(gomega.HaveKey("goal--stale-goal"))
	})

	ginkgo.It("reads STALE again after --clear-standdown marks the reset record cleared", func() {
		write("state/goal--cleared-goal.cadence", "60\n", 400)
		write("state/goal--cleared-goal.reset", "1760000000\n", 60)
		gomega.Expect(runner.Run(ctx, []string{"--check"})).To(gomega.Equal(0))

		clearCode := runner.Run(ctx, []string{
			"--clear-standdown", "--subject", "Cleared Goal", "--branch", "goal", "--vault", filepath.Join(root, "vault"),
		})
		gomega.Expect(clearCode).To(gomega.Equal(0))
		// The reset file stays — the next --arm consumes its presence to rebuild
		// the cadence ring — but it no longer reads as a stand-down.
		gomega.Expect(filepath.Join(state, "goal--cleared-goal.reset")).To(gomega.BeAnExistingFile())

		stdout.Reset()
		code := runner.Run(ctx, []string{"--check"})
		gomega.Expect(code).To(gomega.Equal(managerliveness.ExitStale))
		gomega.Expect(stdout.String()).To(gomega.ContainSubstring("STALE goal--cleared-goal "))
	})
})
