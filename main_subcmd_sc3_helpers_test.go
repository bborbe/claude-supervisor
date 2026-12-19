// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package main

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

var _ = ginkgo.Describe("SC3 cleanup Go helpers", func() {
	ginkgo.Describe("session-identity --json", func() {
		ginkgo.It("answers ok false for a missing directory", func() {
			var out, errOut bytes.Buffer
			missing := filepath.Join(ginkgo.GinkgoT().TempDir(), "nope")
			code := runSessionIdentity([]string{"--dir", missing, "--json"}, &out, &errOut)
			gomega.Expect(code).To(gomega.Equal(0))
			var payload map[string]any
			gomega.Expect(json.Unmarshal(out.Bytes(), &payload)).To(gomega.Succeed())
			gomega.Expect(payload["ok"]).To(gomega.BeFalse())
		})
		ginkgo.It("answers the session-id dict for a registry record", func() {
			dir := ginkgo.GinkgoT().TempDir()
			record := `{"sessionId":"abc","pid":999999,"status":"idle","name":"n"}`
			gomega.Expect(os.WriteFile(filepath.Join(dir, "1.json"), []byte(record), 0o600)).To(gomega.Succeed())
			var out, errOut bytes.Buffer
			code := runSessionIdentity([]string{"--dir", dir, "--json"}, &out, &errOut)
			gomega.Expect(code).To(gomega.Equal(0))
			var payload struct {
				OK       bool                        `json:"ok"`
				Registry map[string]json.RawMessage `json:"registry"`
			}
			gomega.Expect(json.Unmarshal(out.Bytes(), &payload)).To(gomega.Succeed())
			gomega.Expect(payload.OK).To(gomega.BeTrue())
			gomega.Expect(payload.Registry).To(gomega.HaveKey("abc"))
		})
		ginkgo.It("preserves two records claiming one session id in --entries", func() {
			dir := ginkgo.GinkgoT().TempDir()
			record := `{"sessionId":"abc","pid":999999,"status":"idle","name":"n"}`
			gomega.Expect(os.WriteFile(filepath.Join(dir, "1.json"), []byte(record), 0o600)).To(gomega.Succeed())
			gomega.Expect(os.WriteFile(filepath.Join(dir, "2.json"), []byte(record), 0o600)).To(gomega.Succeed())
			var out, errOut bytes.Buffer
			code := runSessionIdentity([]string{"--dir", dir, "--entries", "--json"}, &out, &errOut)
			gomega.Expect(code).To(gomega.Equal(0))
			var payload struct {
				OK      bool                     `json:"ok"`
				Entries []sessionIdentityRecord  `json:"entries"`
			}
			gomega.Expect(json.Unmarshal(out.Bytes(), &payload)).To(gomega.Succeed())
			gomega.Expect(payload.OK).To(gomega.BeTrue())
			gomega.Expect(payload.Entries).To(gomega.HaveLen(2))
		})
	})

	ginkgo.Describe("live-workers --json", func() {
		ginkgo.It("emits ok true with the store path", func() {
			dir := ginkgo.GinkgoT().TempDir()
			var out, errOut bytes.Buffer
			code := runLiveWorkers([]string{"--dir", dir, "--json"}, &out, &errOut)
			gomega.Expect(code).To(gomega.Equal(0))
			var payload map[string]any
			gomega.Expect(json.Unmarshal(out.Bytes(), &payload)).To(gomega.Succeed())
			gomega.Expect(payload["ok"]).To(gomega.BeTrue())
			gomega.Expect(payload["dir"]).To(gomega.Equal(dir))
		})
	})

	ginkgo.Describe("goals-declaration --batch", func() {
		ginkgo.It("answers each request in order", func() {
			in := strings.NewReader(
				`{"frontmatter":"goals:\n    - Some Goal\n"}` + "\n" +
					`{"frontmatter":"status: next\n"}` + "\n")
			var out, errOut bytes.Buffer
			code := runGoalsDeclaration([]string{"--batch"}, in, &out, &errOut)
			gomega.Expect(code).To(gomega.Equal(0))
			lines := strings.Split(strings.TrimSpace(out.String()), "\n")
			gomega.Expect(lines).To(gomega.HaveLen(2))
			gomega.Expect(lines[0]).To(gomega.ContainSubstring(`"Some Goal"`))
			gomega.Expect(lines[1]).To(gomega.Equal(`{"goals":[]}`))
		})
	})

	ginkgo.Describe("flagged-eligible --batch", func() {
		ginkgo.It("answers eligible with an empty reason", func() {
			in := strings.NewReader(
				`{"block":"flag: true\nstatus: in_progress","kind":"goal","now":"2026-12-19T12:00:00+01:00"}` + "\n")
			var out, errOut bytes.Buffer
			code := runFlaggedEligible([]string{"--batch"}, in, &out, &errOut)
			gomega.Expect(code).To(gomega.Equal(0))
			gomega.Expect(strings.TrimSpace(out.String())).To(gomega.Equal(`{"reason":""}`))
		})
		ginkgo.It("answers ineligible with the gate reason", func() {
			in := strings.NewReader(`{"block":"status: in_progress","kind":"goal"}` + "\n")
			var out, errOut bytes.Buffer
			code := runFlaggedEligible([]string{"--batch"}, in, &out, &errOut)
			gomega.Expect(code).To(gomega.Equal(0))
			gomega.Expect(strings.TrimSpace(out.String())).To(gomega.ContainSubstring(`"not flagged"`))
		})
	})

	ginkgo.Describe("goal-standdown", func() {
		var original func(context.Context, time.Duration, string, ...string) (string, string, int, bool)
		ginkgo.BeforeEach(func() { original = goalStanddownExec })
		ginkgo.AfterEach(func() { goalStanddownExec = original })

		ginkgo.It("stamps running false on the resolved goal", func() {
			var calls [][]string
			goalStanddownExec = func(
				_ context.Context, _ time.Duration, name string, args ...string,
			) (string, string, int, bool) {
				calls = append(calls, append([]string{name}, args...))
				if len(args) >= 2 && args[0] == "goal" && args[1] == "list" {
					return `[{"name":"Some Goal"}]`, "", 0, true
				}
				return "", "", 0, true
			}
			var out, errOut bytes.Buffer
			code := runGoalStanddown(
				[]string{"--subject", "Some Goal", "--vault", "private-personal"}, &out, &errOut)
			gomega.Expect(code).To(gomega.Equal(0))
			gomega.Expect(out.String()).To(gomega.Equal("stopped\tSome Goal\n"))
			gomega.Expect(calls).To(gomega.ContainElement(gomega.Equal(
				[]string{"vault-cli", "goal", "set", "Some Goal", "running", "false", "--vault", "private-personal"})))
		})
		ginkgo.It("reports cannot-tell when the goal list is unreadable", func() {
			goalStanddownExec = func(
				_ context.Context, _ time.Duration, _ string, _ ...string,
			) (string, string, int, bool) {
				return "", "boom", 1, true
			}
			var out, errOut bytes.Buffer
			code := runGoalStanddown([]string{"--subject", "Some Goal"}, &out, &errOut)
			gomega.Expect(code).To(gomega.Equal(1))
			gomega.Expect(out.String()).To(gomega.Equal("cannot-tell\t\n"))
		})
		ginkgo.It("checks without writing", func() {
			goalStanddownExec = func(
				_ context.Context, _ time.Duration, _ string, args ...string,
			) (string, string, int, bool) {
				if len(args) >= 2 && args[0] == "goal" && args[1] == "list" {
					return `[{"name":"Some Goal"}]`, "", 0, true
				}
				return "goal: Some Goal\nrunning: false\n", "", 0, true
			}
			var out, errOut bytes.Buffer
			code := runGoalStanddown([]string{"--subject", "Some Goal", "--check"}, &out, &errOut)
			gomega.Expect(code).To(gomega.Equal(0))
			gomega.Expect(out.String()).To(gomega.Equal("would-clear\tSome Goal\n"))
		})
		ginkgo.It("requires --subject", func() {
			var out, errOut bytes.Buffer
			code := runGoalStanddown(nil, &out, &errOut)
			gomega.Expect(code).To(gomega.Equal(2))
		})
	})

	ginkgo.Describe("stop-probe", func() {
		var originalExec func(context.Context, time.Duration, string, ...string) (string, int, bool)
		var originalNow func() time.Time
		ginkgo.BeforeEach(func() {
			originalExec, originalNow = stopProbeExec, stopProbeNow
		})
		ginkgo.AfterEach(func() {
			stopProbeExec, stopProbeNow = originalExec, originalNow
		})

		ginkgo.It("renders the session, gate, tick and ledger lines", func() {
			state := ginkgo.GinkgoT().TempDir()
			gomega.Expect(os.Setenv("STOP_PROBE_STATE_DIR", state)).To(gomega.Succeed())
			defer func() { _ = os.Unsetenv("STOP_PROBE_STATE_DIR") }()
			gomega.Expect(os.MkdirAll(filepath.Join(state, "worker-manager"), 0o700)).To(gomega.Succeed())
			sid := "abcdefgh-1111-2222-3333-444455556666"
			reg := `{"subject":"Some Subject","branch":"goal","vault":"v"}`
			gomega.Expect(os.WriteFile(
				filepath.Join(state, "worker-manager", sid+".json"), []byte(reg), 0o600)).To(gomega.Succeed())
			now := time.Date(2026, 12, 19, 12, 0, 0, 0, time.Local)
			stopProbeNow = func() time.Time { return now }
			stopProbeExec = func(
				_ context.Context, _ time.Duration, name string, args ...string,
			) (string, int, bool) {
				if name == "launchctl" {
					return "", 1, true
				}
				return "", 0, true
			}
			tick := filepath.Join(state, "sweep-gate-loop", "v", "some-subject.tick.txt")
			gomega.Expect(os.MkdirAll(filepath.Dir(tick), 0o700)).To(gomega.Succeed())
			gomega.Expect(os.WriteFile(tick, []byte("tick"), 0o600)).To(gomega.Succeed())
			gomega.Expect(os.Chtimes(tick, now.Add(-42*time.Second), now.Add(-42*time.Second))).To(gomega.Succeed())
			var out, errOut bytes.Buffer
			code := runStopProbe([]string{"--session", sid}, &out, &errOut)
			gomega.Expect(code).To(gomega.Equal(0))
			text := out.String()
			gomega.Expect(text).To(gomega.ContainSubstring("session  abcdefgh"))
			gomega.Expect(text).To(gomega.ContainSubstring("subject  Some Subject (goal, v)"))
			gomega.Expect(text).To(gomega.ContainSubstring("launchd com.bborbe.sweep-gate-notify not loaded"))
			gomega.Expect(text).To(gomega.ContainSubstring("gate     NONE — no sweep-gate loop found"))
			gomega.Expect(text).To(gomega.ContainSubstring("tick     " + tick))
			gomega.Expect(text).To(gomega.ContainSubstring("(42s ago)"))
			gomega.Expect(text).To(gomega.ContainSubstring("open 0 of 0"))
		})
	})

	ginkgo.Describe("manager-launcher", func() {
		ginkgo.It("refuses a missing launcher with exit 1", func() {
			var out, errOut bytes.Buffer
			code := runManagerLauncher(
				[]string{"--default-source", "vault", filepath.Join(ginkgo.GinkgoT().TempDir(), "nope")},
				&out, &errOut)
			gomega.Expect(code).To(gomega.Equal(1))
			gomega.Expect(errOut.String()).To(gomega.ContainSubstring("does not exist"))
		})
		ginkgo.It("prints path and source for an existing launcher", func() {
			dir := ginkgo.GinkgoT().TempDir()
			launcher := filepath.Join(dir, "cc-x")
			gomega.Expect(os.WriteFile(launcher, []byte("#!/bin/sh\n"), 0o700)).To(gomega.Succeed())
			var out, errOut bytes.Buffer
			code := runManagerLauncher(
				[]string{"--default-source", "manager-default", launcher}, &out, &errOut)
			gomega.Expect(code).To(gomega.Equal(0))
			gomega.Expect(out.String()).To(gomega.Equal(launcher + "\tmanager-default\n"))
		})
	})

	ginkgo.Describe("fleet-sessions helper modes", func() {
		ginkgo.It("formats the human age", func() {
			var out, errOut bytes.Buffer
			code := runFleetSessions([]string{"--human-age", "30"}, &out, &errOut)
			gomega.Expect(code).To(gomega.Equal(0))
			gomega.Expect(out.String()).To(gomega.Equal("30s ago\n"))
		})
	})
})
