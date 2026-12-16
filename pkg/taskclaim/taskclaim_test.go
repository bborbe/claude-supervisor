// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package taskclaim_test

import (
	"bytes"
	"testing"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"

	"github.com/bborbe/claude-supervisor/pkg/taskclaim"
)

func TestTaskClaim(t *testing.T) {
	gomega.RegisterFailHandler(ginkgo.Fail)
	ginkgo.RunSpecs(t, "task-claim suite")
}

// These cover the three behaviours the parity fixture CANNOT see, because every
// captured case carries its flags and injects both dependency seams: a missing
// required flag, the `--name=value` form, and the session-id fallback that keeps a
// claim's provenance from being silently null.
var _ = ginkgo.Describe("task-claim argument handling", func() {
	ginkgo.It("refuses a claim with a required flag missing", func() {
		var stdout, stderr bytes.Buffer
		exit := taskclaim.Run(
			[]string{"claim", "--vault", "v", "--task", "t", "--manager", "m"},
			&stdout, &stderr, "/tmp/unused-ledger.json",
			taskclaim.Deps{},
		)
		gomega.Expect(exit).To(gomega.Equal(taskclaim.Refused))
		gomega.Expect(stderr.String()).To(gomega.Equal("the following arguments are required: --goal\n"))
	})

	ginkgo.It("accepts the --name=value form", func() {
		// A claim missing only --goal, supplied as --goal=G, must pass the required
		// check and fail later at the ownership probe instead.
		var stdout, stderr bytes.Buffer
		exit := taskclaim.Run(
			[]string{"claim", "--vault=v", "--task=t", "--manager=m", "--goal=G", "--round=r"},
			&stdout, &stderr, "/tmp/unused-ledger.json",
			taskclaim.Deps{
				ManagerFor: func(goal, _ string) (string, bool, string) {
					return "", false, "probe said no"
				},
			},
		)
		gomega.Expect(exit).To(gomega.Equal(taskclaim.Refused))
		gomega.Expect(stderr.String()).To(gomega.ContainSubstring("probe said no"))
	})
})

var _ = ginkgo.Describe("task-claim session id", func() {
	ginkgo.It("falls back to the environment when the flag is empty", func() {
		ginkgo.GinkgoT().Setenv("CLAUDE_CODE_SESSION_ID", "env-session")
		var stdout, stderr bytes.Buffer
		ledger := ginkgo.GinkgoT().TempDir() + "/claims.json"
		exit := taskclaim.Run(
			[]string{"claim", "--vault", "v", "--task", "t", "--manager", "m",
				"--goal", "g", "--round", "r"},
			&stdout, &stderr, ledger,
			taskclaim.Deps{
				ManagerFor:  func(_, _ string) (string, bool, string) { return "m", true, "" },
				SetAssignee: func(_, _, _ string) (int, string) { return 0, "" },
				Now:         func() string { return "2026-12-13T10:00:00Z" },
			},
		)
		gomega.Expect(exit).To(gomega.Equal(0))
		loaded, err := taskclaim.Read(ledger)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(loaded.Claims["v/t"]["manager_session_id"]).To(gomega.Equal("env-session"))
	})
})
