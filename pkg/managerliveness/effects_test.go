// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package managerliveness_test

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"

	libtime "github.com/bborbe/time"

	"github.com/bborbe/claude-supervisor/pkg/managerliveness"
)

// recordingReach counts the answer-reach emissions an arm makes and reports
// whether each one wrote a reach.
type recordingReach struct {
	sessions []string
	recorded bool
}

func (r *recordingReach) Emit(_ context.Context, sessionID string, _ io.Writer) bool {
	r.sessions = append(r.sessions, sessionID)
	return r.recorded
}

var _ = ginkgo.Describe("the manager-liveness side effects", func() {
	var (
		ctx    context.Context
		state  string
		env    map[string]string
		stdout *bytes.Buffer
		stderr *bytes.Buffer
		runner *managerliveness.Runner
	)
	ginkgo.BeforeEach(func() {
		ctx = context.Background()
		state = ginkgo.GinkgoT().TempDir()
		env = map[string]string{"MANAGER_LIVENESS_STATE_DIR": state}
		stdout, stderr = &bytes.Buffer{}, &bytes.Buffer{}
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
	})

	ginkgo.Describe("--stop", func() {
		stop := []string{"--stop", "--subject", "My Goal", "--branch", "goal"}

		ginkgo.It("refuses while the caller still has live workers and writes nothing", func() {
			env["CLAUDE_CODE_SESSION_ID"] = "mgr-0001"
			runner.Workers = fakeWorkers{known: true, workers: []string{"worker-aaaa-1111", "worker-bbbb"}}
			code := runner.Run(ctx, stop)
			gomega.Expect(code).To(gomega.Equal(1))
			gomega.Expect(stdout.String()).To(gomega.BeEmpty())
			gomega.Expect(stderr.String()).To(gomega.Equal(
				"refused: live-workers worker-a, worker-b — mgr-0001 still has 2 live worker(s); " +
					"a stand-down would leave them without an answer path\n"))
			gomega.Expect(filepath.Join(state, "goal--my-goal.stopped")).ToNot(gomega.BeAnExistingFile())
		})

		ginkgo.It("falls back to CLAUDE_SESSION_ID for the caller", func() {
			env["CLAUDE_SESSION_ID"] = "mgr-0002"
			runner.Workers = fakeWorkers{known: true, workers: []string{"w1"}}
			gomega.Expect(runner.Run(ctx, stop)).To(gomega.Equal(1))
			gomega.Expect(stderr.String()).To(gomega.ContainSubstring("mgr-0002 still has 1 live worker(s)"))
		})

		ginkgo.It("writes the reset epoch and no `.stopped` marker, and warns when liveness cannot be counted", func() {
			env["CLAUDE_CODE_SESSION_ID"] = "mgr-0001"
			runner.Workers = fakeWorkers{known: false}
			gomega.Expect(runner.Run(ctx, stop)).To(gomega.Equal(0))
			gomega.Expect(stderr.String()).To(gomega.Equal(
				"warning: liveness-unknown — mgr-0001's live workers could not be counted; " +
					"recording the stop's reset epoch unverified\n"))
			gomega.Expect(filepath.Join(state, "goal--my-goal.stopped")).NotTo(gomega.BeAnExistingFile())
			gomega.Expect(filepath.Join(state, "goal--my-goal.reset")).To(gomega.BeAnExistingFile())
		})

		ginkgo.It("stands down quietly when no worker is live", func() {
			env["CLAUDE_CODE_SESSION_ID"] = "mgr-0001"
			gomega.Expect(runner.Run(ctx, stop)).To(gomega.Equal(0))
			gomega.Expect(stderr.String()).To(gomega.BeEmpty())
			gomega.Expect(stdout.String()).To(gomega.Equal("stopped goal--my-goal\n"))
			gomega.Expect(filepath.Join(state, "goal--my-goal.stopped")).NotTo(gomega.BeAnExistingFile())
			gomega.Expect(filepath.Join(state, "goal--my-goal.reset")).To(gomega.BeAnExistingFile())
		})
	})

	ginkgo.Describe("--arm", func() {
		ginkgo.It("emits the answer-reach once, only inside a session", func() {
			reach := &recordingReach{recorded: true}
			runner.Reach = reach
			arm := []string{"--arm", "--subject", "My Goal", "--branch", "goal", "--interval", "900"}
			gomega.Expect(runner.Run(ctx, arm)).To(gomega.Equal(0))
			gomega.Expect(reach.sessions).To(gomega.BeEmpty())
			env["CLAUDE_CODE_SESSION_ID"] = "sess-9"
			gomega.Expect(runner.Run(ctx, arm)).To(gomega.Equal(0))
			gomega.Expect(reach.sessions).To(gomega.Equal([]string{"sess-9"}))
			raw, err := os.ReadFile(filepath.Join(state, "goal--my-goal.session"))
			gomega.Expect(err).To(gomega.Not(gomega.HaveOccurred()))
			gomega.Expect(string(raw)).To(gomega.Equal("sess-9\n"))
		})

		ginkgo.It("registers the fleet tier at 0600 beside the arm, and only that tier", func() {
			env["CLAUDE_CODE_SESSION_ID"] = "fleet-1"
			runner.Reach = &recordingReach{recorded: true}
			gomega.Expect(runner.Run(ctx, []string{
				"--arm", "--subject", "Fleet Manager", "--branch", "fleet", "--interval", "900", "--vault", "/x/my-vault/",
			})).To(gomega.Equal(0))
			target := filepath.Join(state, "wm", "fleet-1.json")
			raw, err := os.ReadFile(target)
			gomega.Expect(err).To(gomega.Not(gomega.HaveOccurred()))
			gomega.Expect(string(raw)).To(gomega.Equal("{\n" +
				"  \"branch\": \"fleet\",\n" +
				"  \"resolved_at\": \"2025-10-09T08:53:20+00:00\",\n" +
				"  \"subject\": \"Fleet Manager\",\n" +
				"  \"vault\": \"my-vault\"\n" +
				"}\n"))
			info, err := os.Stat(target)
			gomega.Expect(err).To(gomega.Not(gomega.HaveOccurred()))
			gomega.Expect(info.Mode().Perm()).To(gomega.Equal(os.FileMode(0o600)))

			gomega.Expect(runner.Run(ctx, []string{
				"--arm", "--subject", "Plain", "--branch", "goal", "--interval", "900",
			})).To(gomega.Equal(0))
			entries, err := os.ReadDir(filepath.Join(state, "wm"))
			gomega.Expect(err).To(gomega.Not(gomega.HaveOccurred()))
			gomega.Expect(entries).To(gomega.HaveLen(1))
		})

		ginkgo.It("exits 4 when no wrapper reach was written, so a stale file cannot read as success", func() {
			env["CLAUDE_CODE_SESSION_ID"] = "sess-9"
			runner.Reach = &recordingReach{recorded: false}
			code := runner.Run(ctx, []string{
				"--arm", "--subject", "My Goal", "--branch", "goal", "--interval", "900",
			})
			gomega.Expect(code).To(gomega.Equal(4))
			// The arm's OWN write landed: this is a reach failure, not an arm
			// failure, and a caller that reads any non-zero code as "UNARMED"
			// would misreport it.
			gomega.Expect(stdout.String()).To(gomega.Equal("armed goal--my-goal interval=900s\n"))
			gomega.Expect(filepath.Join(state, "goal--my-goal.cadence")).To(gomega.BeAnExistingFile())
		})

		ginkgo.It("exits 0 when the wrapper reach landed", func() {
			env["CLAUDE_CODE_SESSION_ID"] = "sess-9"
			runner.Reach = &recordingReach{recorded: true}
			gomega.Expect(runner.Run(ctx, []string{
				"--arm", "--subject", "My Goal", "--branch", "goal", "--interval", "900",
			})).To(gomega.Equal(0))
		})

		ginkgo.It("exits 0 when there is no session, because no reach was attempted", func() {
			runner.Reach = &recordingReach{recorded: false}
			gomega.Expect(runner.Run(ctx, []string{
				"--arm", "--subject", "My Goal", "--branch", "goal", "--interval", "900",
			})).To(gomega.Equal(0))
		})
	})

	ginkgo.Describe("the wrapper answer-reach", func() {
		ginkgo.It("POSTs the sentinel to the origin only and records the reach in-process", func() {
			var gotPath, gotBody, gotType string
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				raw, _ := io.ReadAll(r.Body)
				gotPath, gotBody, gotType = r.URL.EscapedPath()+"|"+r.Method, string(raw), r.Header.Get("content-type")
				w.WriteHeader(http.StatusConflict)
			}))
			ginkgo.DeferCleanup(server.Close)
			reachDir := ginkgo.GinkgoT().TempDir()

			getenv := func(name string) string {
				switch name {
				case "SUPERVISOR_WRAPPER_URL":
					return server.URL + "/some/path?x=1"
				case "SUPERVISOR_ANSWER_REACH_DIR":
					return reachDir
				}
				return ""
			}
			var out bytes.Buffer
			managerliveness.NewHTTPReachEmitter("", getenv).Emit(ctx, "sess-1", &out)

			gomega.Expect(out.String()).To(gomega.BeEmpty())
			gomega.Expect(gotPath).To(gomega.Equal("/api/1.0/sessions/sess-1/answer|POST"))
			gomega.Expect(gotType).To(gomega.Equal("application/json"))
			gomega.Expect(gotBody).To(gomega.Equal(`{"request_id": "answer-path-reach-sentinel", "behavior": "allow"}`))
			raw, err := os.ReadFile(filepath.Join(reachDir, "sess-1.wrapper.json"))
			gomega.Expect(err).To(gomega.Not(gomega.HaveOccurred()))
			gomega.Expect(string(raw)).To(gomega.ContainSubstring(`"leg":"wrapper"`))
			gomega.Expect(string(raw)).To(gomega.ContainSubstring(`"outcome":"http-409"`))
		})

		// The bare-filename guard moved from the deleted script into the emitter, so an
		// id that cannot be joined into a path now writes nothing HERE rather than
		// after a doomed exec. The POST still happens — the reach is about the route.
		ginkgo.It("refuses an id that is not a bare filename and writes no reach", func() {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(http.StatusConflict)
			}))
			ginkgo.DeferCleanup(server.Close)
			reachDir := ginkgo.GinkgoT().TempDir()

			getenv := func(name string) string {
				switch name {
				case "SUPERVISOR_WRAPPER_URL":
					return server.URL
				case "SUPERVISOR_ANSWER_REACH_DIR":
					return reachDir
				}
				return ""
			}
			var out bytes.Buffer
			managerliveness.NewHTTPReachEmitter("", getenv).Emit(ctx, "sess a/b", &out)

			gomega.Expect(out.String()).To(gomega.ContainSubstring("not a bare filename"))
			entries, err := os.ReadDir(reachDir)
			gomega.Expect(err).To(gomega.BeNil())
			gomega.Expect(entries).To(gomega.BeEmpty())
		})

		ginkgo.It("reports an unreachable wrapper and writes no reach", func() {
			scripts := ginkgo.GinkgoT().TempDir()
			getenv := func(string) string { return "http://127.0.0.1:1" }
			var out bytes.Buffer
			managerliveness.NewHTTPReachEmitter(scripts, getenv).Emit(ctx, "s", &out)
			gomega.Expect(out.String()).To(gomega.HavePrefix("reach: wrapper call failed ("))
			gomega.Expect(strings.TrimSpace(out.String())).To(gomega.HaveSuffix("— no wrapper reach written"))
		})
	})
})
