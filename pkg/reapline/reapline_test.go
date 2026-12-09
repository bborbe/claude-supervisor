// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package reapline

import (
	"bytes"
	"os"
	"path/filepath"
	"time"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

const (
	testSession = "12345678-1234-1234-1234-123456789abc"
	testRoot    = "/opt/plugin"
)

// pinnedNow is the stamp every fixture was captured with.
func pinnedNow() time.Time {
	return time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
}

var _ = ginkgo.Describe("reap line", func() {
	ginkgo.DescribeTable("matches the Python on a captured fixture",
		func(fixture string, args []string) {
			want, err := os.ReadFile(filepath.Join("testdata", fixture+".out"))
			gomega.Expect(err).To(gomega.BeNil())

			var stdout, stderr bytes.Buffer
			code := RunCLI(&stdout, &stderr, args, pinnedNow)

			gomega.Expect(code).To(gomega.Equal(ExitOK), stderr.String())
			gomega.Expect(stdout.String()).To(gomega.Equal(string(want)))
		},
		ginkgo.Entry("a live task delivers", "task_live", []string{
			"--task", "Some Task", "--session", testSession,
			"--liveness", "live", "--now", "2026-01-02T03:04:05Z", "--plugin-root", testRoot,
		}),
		ginkgo.Entry("an absent task is moot", "task_absent", []string{
			"--task", "Some Task", "--session", testSession,
			"--liveness", "absent", "--now", "2026-01-02T03:04:05Z", "--plugin-root", testRoot,
		}),
		ginkgo.Entry("a parked task is moot", "task_parked", []string{
			"--task", "Some Task", "--session", testSession,
			"--liveness", "parked", "--now", "2026-01-02T03:04:05Z", "--plugin-root", testRoot,
		}),
		ginkgo.Entry("a live subject delivers", "subject_live", []string{
			"--subject", "Big Goal", "--subject-kind", "goal", "--subject-status", "completed",
			"--session", testSession, "--liveness", "live",
			"--now", "2026-01-02T03:04:05Z", "--plugin-root", testRoot,
		}),
	)

	ginkgo.DescribeTable("refuses a bad invocation with exit 2",
		func(args []string) {
			var stdout, stderr bytes.Buffer
			gomega.Expect(RunCLI(&stdout, &stderr, args, pinnedNow)).To(gomega.Equal(ExitUsage))
			gomega.Expect(stdout.String()).To(gomega.BeEmpty())
		},
		ginkgo.Entry("neither --task nor --subject", []string{
			"--session", testSession, "--liveness", "live",
		}),
		ginkgo.Entry("both --task and --subject", []string{
			"--task", "t", "--subject", "s", "--session", testSession, "--liveness", "live",
		}),
		ginkgo.Entry("no --session", []string{"--task", "t", "--liveness", "live"}),
		ginkgo.Entry("an unknown liveness", []string{
			"--task", "t", "--session", testSession, "--liveness", "gone",
		}),
		ginkgo.Entry("--subject without its kind", []string{
			"--subject", "s", "--session", testSession, "--liveness", "live",
		}),
		ginkgo.Entry("a --now that is not ISO-8601", []string{
			"--task", "t", "--session", testSession, "--liveness", "live", "--now", "yesterday",
		}),
		// argparse refuses an unrecognised positional; Go's flag would silently
		// drop it, so an unquoted `--task My Task` must not pass as `My`.
		ginkgo.Entry("a stray positional argument", []string{
			"--task", "t", "--session", testSession, "--liveness", "live", "extra",
		}),
	)

	ginkgo.It("resolves the plugin root from the environment when no flag is given", func() {
		ginkgo.GinkgoT().Setenv(PluginRootEnv, "/env/plugin")
		gomega.Expect(PluginRoot("")).To(gomega.Equal("/env/plugin"))
	})

	ginkgo.It("falls back to the documented default plugin root", func() {
		ginkgo.GinkgoT().Setenv(PluginRootEnv, "")
		gomega.Expect(PluginRoot("")).To(gomega.HaveSuffix("/.claude/plugins/marketplaces/claude-supervisor"))
	})

	ginkgo.It("truncates the display handle to eight characters", func() {
		gomega.Expect(sid8("12345678-aaaa")).To(gomega.Equal("12345678"))
		gomega.Expect(sid8("short")).To(gomega.Equal("short"))
	})
})
