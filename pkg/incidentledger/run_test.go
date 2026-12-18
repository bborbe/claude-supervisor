// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package incidentledger

import (
	"bytes"
	"path/filepath"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

var _ = ginkgo.Describe("incident-ledger CLI", func() {
	run := func(argv ...string) (int, string, string) {
		var stdout, stderr bytes.Buffer
		exit := Run(argv, &stdout, &stderr)
		return exit, stdout.String(), stderr.String()
	}

	ginkgo.It("runs open, answer and close through the CLI", func() {
		ginkgo.GinkgoT().Setenv("SUPERVISOR_INCIDENTS_LEDGER", filepath.Join(ginkgo.GinkgoT().TempDir(), "ledger.json"))
		exit, stdout, _ := run("open", "--session", "sid", "--kind", "question", "--owner", "mgr")
		gomega.Expect(exit).To(gomega.Equal(0))
		gomega.Expect(stdout).To(gomega.ContainSubstring("opened incident:sid:question"))
		exit, stdout, _ = run("answer", "--session=sid", "--kind=question", "--by", "manager")
		gomega.Expect(exit).To(gomega.Equal(0))
		gomega.Expect(stdout).To(gomega.Equal("answered incident:sid:question (by manager)\n"))
		exit, stdout, _ = run("close", "--session", "sid", "--kind", "question", "--resume-evidence", "tool call")
		gomega.Expect(exit).To(gomega.Equal(0))
		gomega.Expect(stdout).To(gomega.Equal("closed incident:sid:question (outcome manager)\n"))
	})

	ginkgo.It("refuses bad arguments", func() {
		exit, _, stderr := run()
		gomega.Expect(exit).To(gomega.Equal(2))
		gomega.Expect(stderr).To(gomega.BeEmpty())
		exit, _, stderr = run("open")
		gomega.Expect(exit).To(gomega.Equal(2))
		gomega.Expect(stderr).To(gomega.ContainSubstring("the following arguments are required: --session, --kind, --owner"))
		exit, _, stderr = run("open", "--session", "s", "--kind", "nope", "--owner", "o")
		gomega.Expect(exit).To(gomega.Equal(2))
		gomega.Expect(stderr).To(gomega.ContainSubstring("invalid choice: 'nope'"))
		exit, _, stderr = run("list", "--wat")
		gomega.Expect(exit).To(gomega.Equal(2))
		gomega.Expect(stderr).To(gomega.ContainSubstring("unrecognized arguments: --wat"))
		exit, _, stderr = run("share", "--days", "x")
		gomega.Expect(exit).To(gomega.Equal(2))
		gomega.Expect(stderr).To(gomega.ContainSubstring("invalid int value: 'x'"))
		exit, _, stderr = run("nope")
		gomega.Expect(exit).To(gomega.Equal(2))
		gomega.Expect(stderr).To(gomega.ContainSubstring("invalid choice: 'nope'"))
	})

	ginkgo.It("prints help", func() {
		exit, stdout, _ := run("--help")
		gomega.Expect(exit).To(gomega.Equal(0))
		gomega.Expect(stdout).To(gomega.ContainSubstring("incident-ledger"))
	})
})
