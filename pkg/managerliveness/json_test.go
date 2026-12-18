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
	"time"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"

	libtime "github.com/bborbe/time"

	"github.com/bborbe/claude-supervisor/pkg/managerliveness"
)

var _ = ginkgo.Describe("--json", func() {
	var (
		ctx    context.Context
		state  string
		stdout *bytes.Buffer
		stderr *bytes.Buffer
		runner *managerliveness.Runner
	)

	ginkgo.BeforeEach(func() {
		ctx = context.Background()
		state = ginkgo.GinkgoT().TempDir()
		stdout, stderr = &bytes.Buffer{}, &bytes.Buffer{}
		runner = managerliveness.NewRunner(stdout, stderr)
		runner.Config = managerliveness.ConfigFromEnv(func(name string) (string, bool) {
			if name == "MANAGER_LIVENESS_STATE_DIR" {
				return state, true
			}
			return "", false
		})
		runner.Getenv = func(string) string { return "" }
		runner.Now = libtime.CurrentDateTimeGetterFunc(func() libtime.DateTime {
			return libtime.DateTime(time.Unix(1800000000, 0))
		})
	})

	decode := func() map[string]interface{} {
		var view map[string]interface{}
		gomega.Expect(json.Unmarshal(stdout.Bytes(), &view)).To(gomega.Succeed())
		return view
	}

	ginkgo.It("answers manager_sessions from the .session files", func() {
		gomega.Expect(os.WriteFile(filepath.Join(state, "goal--x.session"),
			[]byte("sid-1\n"), 0o600)).To(gomega.Succeed())
		gomega.Expect(runner.Run(ctx, []string{"--json", "--sessions"})).To(gomega.Equal(0))
		view := decode()
		sessions, ok := view["sessions"].(map[string]interface{})
		gomega.Expect(ok).To(gomega.BeTrue())
		gomega.Expect(sessions["sid-1"]).To(gomega.Equal("goal--x"))
	})

	ginkgo.It("classifies a raw slug and returns the ring and constants", func() {
		gomega.Expect(os.WriteFile(filepath.Join(state, "goal--x.cadence"),
			[]byte("900\n"), 0o600)).To(gomega.Succeed())
		gomega.Expect(os.WriteFile(filepath.Join(state, "goal--x.arms"),
			[]byte("1799999100 900\n1799999000 900\n"), 0o600)).To(gomega.Succeed())
		// A planted marker is not read: a raw slug has no page, so `stopped` is
		// false and `marker` is empty.
		gomega.Expect(os.WriteFile(filepath.Join(state, "goal--x.stopped"),
			[]byte(""), 0o600)).To(gomega.Succeed())
		gomega.Expect(runner.Run(ctx, []string{"--json", "--slug", "goal--x"})).To(gomega.Equal(0))
		view := decode()
		gomega.Expect(view["slug"]).To(gomega.Equal("goal--x"))
		gomega.Expect(view["state"]).NotTo(gomega.BeEmpty())
		gomega.Expect(view["stopped"]).To(gomega.Equal(false))
		gomega.Expect(view["marker"]).To(gomega.BeEmpty())
		gomega.Expect(view["slack"]).To(gomega.Equal(float64(managerliveness.Slack)))
		gomega.Expect(view["branches"]).To(gomega.HaveLen(len(managerliveness.Branches)))
		gomega.Expect(view["arms"]).To(gomega.HaveLen(2))
	})

	ginkgo.It("reads the subject's stopped state from the page's running field", func() {
		vault := ginkgo.GinkgoT().TempDir()
		page := filepath.Join(vault, "24 Goals", "My Goal.md")
		gomega.Expect(os.MkdirAll(filepath.Dir(page), 0o700)).To(gomega.Succeed())
		write := func(body string) {
			gomega.Expect(os.WriteFile(page, []byte(body), 0o600)).To(gomega.Succeed())
		}
		ask := func() map[string]interface{} {
			stdout.Reset()
			gomega.Expect(runner.Run(ctx, []string{
				"--json", "--subject", "My Goal", "--branch", "goal", "--vault", vault,
			})).To(gomega.Equal(0))
			return decode()
		}

		write("---\nrunning: false\n---\n")
		gomega.Expect(ask()["stopped"]).To(gomega.Equal(true))

		gomega.Expect(os.WriteFile(filepath.Join(state, "goal--my-goal.stopped"),
			[]byte(""), 0o600)).To(gomega.Succeed())
		write("---\nrunning: true\n---\n")
		gomega.Expect(ask()["stopped"]).To(gomega.Equal(false))

		write("---\nstatus: in_progress\n---\n")
		gomega.Expect(ask()["stopped"]).To(gomega.Equal(false))
	})

	ginkgo.It("derives the slug from subject and branch", func() {
		gomega.Expect(runner.Run(ctx, []string{
			"--json", "--subject", "My Goal", "--branch", "goal",
		})).To(gomega.Equal(0))
		view := decode()
		gomega.Expect(view["subject"]).To(gomega.Equal("My Goal"))
		gomega.Expect(view["branch"]).To(gomega.Equal("goal"))
		gomega.Expect(view["slug"]).To(gomega.Equal("goal--my-goal"))
	})
})
