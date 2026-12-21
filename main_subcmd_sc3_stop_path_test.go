// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package main

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"time"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"

	"github.com/bborbe/claude-supervisor/pkg/transportreadcheck"
)

var _ = ginkgo.Describe("SC3 stop-path Go ports", func() {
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
			var calls [][]string
			goalStanddownExec = func(
				_ context.Context, _ time.Duration, name string, args ...string,
			) (string, string, int, bool) {
				calls = append(calls, append([]string{name}, args...))
				if len(args) >= 2 && args[0] == "goal" && args[1] == "list" {
					return `[{"name":"Some Goal"}]`, "", 0, true
				}
				return "goal: Some Goal\nrunning: false\n", "", 0, true
			}
			var out, errOut bytes.Buffer
			code := runGoalStanddown([]string{"--subject", "Some Goal", "--check"}, &out, &errOut)
			gomega.Expect(code).To(gomega.Equal(0))
			gomega.Expect(out.String()).To(gomega.Equal("would-clear\tSome Goal\n"))
			gomega.Expect(calls).NotTo(gomega.ContainElement(gomega.ContainElement("set")))
		})
		ginkgo.It("requires --subject", func() {
			var out, errOut bytes.Buffer
			code := runGoalStanddown(nil, &out, &errOut)
			gomega.Expect(code).To(gomega.Equal(2))
		})

		ginkgo.It("stamps only running false, never the legacy stopped pair", func() {
			var writes [][]string
			goalStanddownExec = func(
				_ context.Context, _ time.Duration, name string, args ...string,
			) (string, string, int, bool) {
				if len(args) >= 2 && args[0] == "goal" && args[1] == "list" {
					return `[{"name":"Some Goal"}]`, "", 0, true
				}
				if len(args) >= 2 && args[0] == "goal" && (args[1] == "set" || args[1] == "clear") {
					writes = append(writes, append([]string{name}, args...))
				}
				return "", "", 0, true
			}
			var out, errOut bytes.Buffer
			code := runGoalStanddown([]string{"--subject", "Some Goal"}, &out, &errOut)
			gomega.Expect(code).To(gomega.Equal(0))
			gomega.Expect(writes).To(gomega.HaveLen(1))
			gomega.Expect(writes[0]).To(gomega.Equal(
				[]string{"vault-cli", "goal", "set", "Some Goal", "running", "false"}))
		})

		ginkgo.It("reports no-goal for an unknown name and writes nothing", func() {
			var writes [][]string
			goalStanddownExec = func(
				_ context.Context, _ time.Duration, name string, args ...string,
			) (string, string, int, bool) {
				if len(args) >= 2 && args[0] == "goal" && args[1] == "list" {
					return `[{"name":"Other Goal"}]`, "", 0, true
				}
				if len(args) >= 2 && args[0] == "goal" && args[1] == "set" {
					writes = append(writes, append([]string{name}, args...))
				}
				return "", "", 0, true
			}
			var out, errOut bytes.Buffer
			code := runGoalStanddown([]string{"--subject", "Missing Goal"}, &out, &errOut)
			gomega.Expect(code).To(gomega.Equal(1))
			gomega.Expect(out.String()).To(gomega.Equal("no-goal\t\n"))
			gomega.Expect(writes).To(gomega.BeEmpty())
		})

		ginkgo.It("reports ambiguous when the name matches more than one goal", func() {
			goalStanddownExec = func(
				_ context.Context, _ time.Duration, _ string, args ...string,
			) (string, string, int, bool) {
				if len(args) >= 2 && args[0] == "goal" && args[1] == "list" {
					return `[{"name":"Some Goal"},{"name":"Some Goal"}]`, "", 0, true
				}
				return "", "", 0, true
			}
			var out, errOut bytes.Buffer
			code := runGoalStanddown([]string{"--subject", "Some Goal"}, &out, &errOut)
			gomega.Expect(code).To(gomega.Equal(1))
			gomega.Expect(out.String()).To(gomega.Equal("ambiguous\t\n"))
		})

		ginkgo.It("resolves a case-insensitive match and an empty null list is no-goal, not cannot-tell", func() {
			goalStanddownExec = func(
				_ context.Context, _ time.Duration, _ string, args ...string,
			) (string, string, int, bool) {
				if len(args) >= 2 && args[0] == "goal" && args[1] == "list" {
					return `[{"name":"Some Goal"}]`, "", 0, true
				}
				return "", "", 0, true
			}
			var out, errOut bytes.Buffer
			code := runGoalStanddown([]string{"--subject", "some goal"}, &out, &errOut)
			gomega.Expect(code).To(gomega.Equal(0))
			gomega.Expect(out.String()).To(gomega.Equal("stopped\tSome Goal\n"))

			goalStanddownExec = func(
				_ context.Context, _ time.Duration, _ string, args ...string,
			) (string, string, int, bool) {
				if len(args) >= 2 && args[0] == "goal" && args[1] == "list" {
					return "null", "", 0, true
				}
				return "", "", 0, true
			}
			out.Reset()
			code = runGoalStanddown([]string{"--subject", "Some Goal"}, &out, &errOut)
			gomega.Expect(code).To(gomega.Equal(1))
			gomega.Expect(out.String()).To(gomega.Equal("no-goal\t\n"))
		})

		ginkgo.It("reports a failed stop write as cannot-tell, not swallowed", func() {
			goalStanddownExec = func(
				_ context.Context, _ time.Duration, _ string, args ...string,
			) (string, string, int, bool) {
				if len(args) >= 2 && args[0] == "goal" && args[1] == "list" {
					return `[{"name":"Some Goal"}]`, "", 0, true
				}
				if len(args) >= 2 && args[0] == "goal" && args[1] == "set" {
					return "", "vault is read-only", 1, true
				}
				return "", "", 0, true
			}
			var out, errOut bytes.Buffer
			code := runGoalStanddown([]string{"--subject", "Some Goal"}, &out, &errOut)
			gomega.Expect(code).To(gomega.Equal(1))
			gomega.Expect(out.String()).To(gomega.Equal("cannot-tell\tSome Goal\n"))
			gomega.Expect(errOut.String()).To(gomega.ContainSubstring("vault is read-only"))
		})

		ginkgo.It("resolves a stopped goal absent from the list through goal show", func() {
			var calls [][]string
			goalStanddownExec = func(
				_ context.Context, _ time.Duration, name string, args ...string,
			) (string, string, int, bool) {
				calls = append(calls, append([]string{name}, args...))
				if len(args) >= 2 && args[0] == "goal" && args[1] == "list" {
					return `[]`, "", 0, true
				}
				if len(args) >= 2 && args[0] == "goal" && args[1] == "show" {
					return "goal: Retired Goal\nrunning: false\n", "", 0, true
				}
				return "", "", 0, true
			}
			var out, errOut bytes.Buffer
			code := runGoalStanddown([]string{"--subject", "Retired Goal", "--check"}, &out, &errOut)
			gomega.Expect(code).To(gomega.Equal(0))
			gomega.Expect(out.String()).To(gomega.Equal("would-clear\tRetired Goal\n"))
			gomega.Expect(calls).To(gomega.ContainElement(gomega.Equal(
				[]string{"vault-cli", "goal", "show", "Retired Goal"})))
		})

		ginkgo.It("reports cannot-tell when goal show is unreadable", func() {
			goalStanddownExec = func(
				_ context.Context, _ time.Duration, _ string, args ...string,
			) (string, string, int, bool) {
				if len(args) >= 2 && args[0] == "goal" && args[1] == "list" {
					return `[]`, "", 0, true
				}
				if len(args) >= 2 && args[0] == "goal" && args[1] == "show" {
					return "", "boom", 1, false
				}
				return "", "", 0, true
			}
			var out, errOut bytes.Buffer
			code := runGoalStanddown([]string{"--subject", "Some Goal"}, &out, &errOut)
			gomega.Expect(code).To(gomega.Equal(1))
			gomega.Expect(out.String()).To(gomega.Equal("cannot-tell\t\n"))
		})

		ginkgo.It("maps a registered vault path to its name and refuses an unregistered path", func() {
			vaultDir := ginkgo.GinkgoT().TempDir()
			var calls [][]string
			goalStanddownExec = func(
				_ context.Context, _ time.Duration, name string, args ...string,
			) (string, string, int, bool) {
				calls = append(calls, append([]string{name}, args...))
				if len(args) >= 2 && args[0] == "config" && args[1] == "list" {
					return `[{"name":"private-personal","path":"` + vaultDir + `"}]`, "", 0, true
				}
				if len(args) >= 2 && args[0] == "goal" && args[1] == "list" {
					return `[{"name":"Some Goal"}]`, "", 0, true
				}
				return "", "", 0, true
			}
			var out, errOut bytes.Buffer
			code := runGoalStanddown(
				[]string{"--subject", "Some Goal", "--vault", vaultDir}, &out, &errOut)
			gomega.Expect(code).To(gomega.Equal(0))
			gomega.Expect(calls).To(gomega.ContainElement(gomega.Equal([]string{
				"vault-cli", "goal", "set", "Some Goal", "running", "false",
				"--vault", "private-personal",
			})))

			out.Reset()
			errOut.Reset()
			code = runGoalStanddown(
				[]string{"--subject", "Some Goal", "--vault", "/no/such/vault"}, &out, &errOut)
			gomega.Expect(code).To(gomega.Equal(2))
			gomega.Expect(errOut.String()).To(gomega.ContainSubstring("--vault"))
		})

		ginkgo.It("lets running true outrank a stale stopped true on --check", func() {
			goalStanddownExec = func(
				_ context.Context, _ time.Duration, _ string, args ...string,
			) (string, string, int, bool) {
				if len(args) >= 2 && args[0] == "goal" && args[1] == "list" {
					return `[{"name":"Some Goal"}]`, "", 0, true
				}
				if len(args) >= 2 && args[0] == "goal" && args[1] == "show" {
					return "goal: Some Goal\nrunning: true\nstopped: true\nstop_date: 2026-12-01\n", "", 0, true
				}
				return "", "", 0, true
			}
			var out, errOut bytes.Buffer
			code := runGoalStanddown([]string{"--subject", "Some Goal", "--check"}, &out, &errOut)
			gomega.Expect(code).To(gomega.Equal(0))
			gomega.Expect(out.String()).To(gomega.Equal("would-stamp\tSome Goal\n"))
		})

		ginkgo.It("reads the legacy stopped pair and a leftover stop_date as stopped on --check", func() {
			for _, body := range []string{
				"goal: Some Goal\nstopped: true\n",
				"goal: Some Goal\nstop_date: 2026-12-01\n",
			} {
				goalStanddownExec = func(
					_ context.Context, _ time.Duration, _ string, args ...string,
				) (string, string, int, bool) {
					if len(args) >= 2 && args[0] == "goal" && args[1] == "list" {
						return `[{"name":"Some Goal"}]`, "", 0, true
					}
					if len(args) >= 2 && args[0] == "goal" && args[1] == "show" {
						return body, "", 0, true
					}
					return "", "", 0, true
				}
				var out, errOut bytes.Buffer
				code := runGoalStanddown([]string{"--subject", "Some Goal", "--check"}, &out, &errOut)
				gomega.Expect(code).To(gomega.Equal(0), body)
				gomega.Expect(out.String()).To(gomega.Equal("would-clear\tSome Goal\n"), body)
			}
		})

		ginkgo.It("refuses --check together with --clear as usage", func() {
			var out, errOut bytes.Buffer
			code := runGoalStanddown(
				[]string{"--subject", "Some Goal", "--check", "--clear"}, &out, &errOut)
			gomega.Expect(code).To(gomega.Equal(2))
		})

		ginkgo.It("clears stopped, stop_date and running and the stand-down marker", func() {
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
			code := runGoalStanddown([]string{"--subject", "Some Goal", "--clear"}, &out, &errOut)
			gomega.Expect(code).To(gomega.Equal(0))
			gomega.Expect(out.String()).To(gomega.Equal("cleared\tSome Goal\n"))
			gomega.Expect(calls).To(gomega.ContainElement(gomega.Equal(
				[]string{"vault-cli", "goal", "clear", "Some Goal", "stopped"})))
			gomega.Expect(calls).To(gomega.ContainElement(gomega.Equal(
				[]string{"vault-cli", "goal", "clear", "Some Goal", "stop_date"})))
			gomega.Expect(calls).To(gomega.ContainElement(gomega.Equal(
				[]string{"vault-cli", "goal", "clear", "Some Goal", "running"})))
			gomega.Expect(calls).To(gomega.ContainElement(gomega.ContainElements(
				"manager-liveness", "--clear-standdown", "--subject", "Some Goal", "--branch", "goal")))
		})

		ginkgo.It("reports a clear that leaves the field present as cannot-tell", func() {
			goalStanddownExec = func(
				_ context.Context, _ time.Duration, _ string, args ...string,
			) (string, string, int, bool) {
				if len(args) >= 2 && args[0] == "goal" && args[1] == "list" {
					return `[{"name":"Some Goal"}]`, "", 0, true
				}
				if len(args) >= 2 && args[0] == "goal" && args[1] == "clear" {
					return "", "vault is read-only", 1, true
				}
				if len(args) >= 2 && args[0] == "goal" && args[1] == "get" {
					return "false", "", 0, true
				}
				return "", "", 0, true
			}
			var out, errOut bytes.Buffer
			code := runGoalStanddown([]string{"--subject", "Some Goal", "--clear"}, &out, &errOut)
			gomega.Expect(code).To(gomega.Equal(1))
			gomega.Expect(out.String()).To(gomega.Equal("cannot-tell\tSome Goal\n"))
			gomega.Expect(errOut.String()).To(gomega.ContainSubstring("could not clear stopped"))
		})

		ginkgo.It("reports a marker clear that cannot run as cannot-tell", func() {
			goalStanddownExec = func(
				_ context.Context, _ time.Duration, _ string, args ...string,
			) (string, string, int, bool) {
				if len(args) >= 2 && args[0] == "goal" && args[1] == "list" {
					return `[{"name":"Some Goal"}]`, "", 0, true
				}
				if len(args) >= 1 && args[0] == "manager-liveness" {
					return "", "marker locked", 1, true
				}
				return "", "", 0, true
			}
			var out, errOut bytes.Buffer
			code := runGoalStanddown([]string{"--subject", "Some Goal", "--clear"}, &out, &errOut)
			gomega.Expect(code).To(gomega.Equal(1))
			gomega.Expect(out.String()).To(gomega.Equal("cannot-tell\tSome Goal\n"))
			gomega.Expect(errOut.String()).To(gomega.ContainSubstring("stand-down marker"))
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
			gomega.Expect(os.Setenv("MANAGER_GATE_LOOP_STATE_DIR", state)).To(gomega.Succeed())
			defer func() { _ = os.Unsetenv("MANAGER_GATE_LOOP_STATE_DIR") }()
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
			tick := filepath.Join(state, "v", "some-subject.tick.txt")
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

		ginkgo.It("reports a timed-out command as not run", func() {
			_, _, ok := stopProbeExec(context.Background(), 50*time.Millisecond, "sleep", "5")
			gomega.Expect(ok).To(gomega.BeFalse())
		})

		ginkgo.It("warns when ps is unreadable instead of claiming no gate loop", func() {
			state := ginkgo.GinkgoT().TempDir()
			gomega.Expect(os.Setenv("STOP_PROBE_STATE_DIR", state)).To(gomega.Succeed())
			defer func() { _ = os.Unsetenv("STOP_PROBE_STATE_DIR") }()
			sid := "abcdefgh-1111-2222-3333-444455556666"
			gomega.Expect(os.MkdirAll(filepath.Join(state, "worker-manager"), 0o700)).To(gomega.Succeed())
			reg := `{"subject":"Some Subject","branch":"goal","vault":"v"}`
			gomega.Expect(os.WriteFile(
				filepath.Join(state, "worker-manager", sid+".json"), []byte(reg), 0o600)).To(gomega.Succeed())
			stopProbeExec = func(
				_ context.Context, _ time.Duration, name string, args ...string,
			) (string, int, bool) {
				if name == "ps" {
					return "", 0, false
				}
				return "", 1, true
			}
			var out, errOut bytes.Buffer
			code := runStopProbe([]string{"--session", sid}, &out, &errOut)
			gomega.Expect(code).To(gomega.Equal(0))
			gomega.Expect(out.String()).To(gomega.ContainSubstring("`ps` unreadable"))
			gomega.Expect(out.String()).NotTo(gomega.ContainSubstring("gate     NONE"))
		})

		ginkgo.It("registers the gate_processes site with the transport-read check", func() {
			var found bool
			for _, site := range transportreadcheck.Sites() {
				if site.Name == "stop-probe.gateProcesses" {
					found = true
				}
			}
			gomega.Expect(found).To(gomega.BeTrue(),
				"the stop-probe gate_processes site is not registered with transportreadcheck")
		})
	})
})
