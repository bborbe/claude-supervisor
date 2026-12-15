// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package a2alocalcontrol_test

import (
	"bytes"
	"testing"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"

	"github.com/bborbe/claude-supervisor/pkg/a2alocalcontrol"
)

func TestA2ALocalControl(t *testing.T) {
	gomega.RegisterFailHandler(ginkgo.Fail)
	ginkgo.RunSpecs(t, "a2a-local-control suite")
}

// These cover the argument surface, which the parity fixture cannot see: it always passes
// well-formed flags (except the captured CLI-error cases).
var _ = ginkgo.Describe("a2a-local-control argument handling", func() {
	run := func(argv ...string) (int, string, string) {
		var stdout, stderr bytes.Buffer
		exit := a2alocalcontrol.Run(argv, &stdout, &stderr)
		return exit, stdout.String(), stderr.String()
	}
	refuses := func(want string, argv ...string) {
		exit, stdout, stderr := run(argv...)
		gomega.Expect(exit).To(gomega.Equal(2))
		gomega.Expect(stderr).To(gomega.ContainSubstring(want))
		gomega.Expect(stdout).To(gomega.BeEmpty())
	}

	ginkgo.It("refuses bad argument shapes", func() {
		refuses("the following arguments are required: command")
		refuses("invalid choice: 'nope'", "nope")
		refuses("the following arguments are required: --task", "create")
		refuses("`create` requires a non-empty --task", "create", "--task", "")
		refuses("the following arguments are required: --worker-id", "stop")
		refuses("`stop` requires a non-empty --worker-id", "stop", "--worker-id", "")
		refuses("unrecognized arguments: --wat", "list", "--wat")
		refuses("unrecognized arguments: --task", "list", "--task", "x")
		refuses("argument --task: expected one argument", "create", "--task")
	})

	ginkgo.It("accepts the --task=value form and the endpoint before the subcommand", func() {
		ginkgo.GinkgoT().Setenv("A2A_AUTH_TOKEN", "t")
		ginkgo.GinkgoT().Setenv("SUPERVISOR_A2A_URL_LOCAL", "http://127.0.0.1:1/a2a")
		exit, _, stderr := run("--endpoint", "http://127.0.0.1:1/a2a", "create", "--task=My Task", "--vault=v")
		gomega.Expect(exit).To(gomega.Equal(a2alocalcontrol.TRANSPORT))
		gomega.Expect(stderr).To(gomega.ContainSubstring("the controller could not be reached"))
	})

	ginkgo.It("accepts --endpoint=value after the subcommand", func() {
		ginkgo.GinkgoT().Setenv("A2A_AUTH_TOKEN", "t")
		exit, _, stderr := run("list", "--endpoint=http://127.0.0.1:1/a2a")
		gomega.Expect(exit).To(gomega.Equal(a2alocalcontrol.TRANSPORT))
		gomega.Expect(stderr).To(gomega.ContainSubstring("the controller could not be reached"))
	})

	ginkgo.It("reads the endpoint from SUPERVISOR_A2A_URL_LOCAL when no flag is given", func() {
		ginkgo.GinkgoT().Setenv("A2A_AUTH_TOKEN", "t")
		ginkgo.GinkgoT().Setenv("SUPERVISOR_A2A_URL_LOCAL", "http://127.0.0.1:1/a2a")
		exit, _, stderr := run("list")
		gomega.Expect(exit).To(gomega.Equal(a2alocalcontrol.TRANSPORT))
		gomega.Expect(stderr).To(gomega.ContainSubstring("the controller could not be reached"))
	})

	ginkgo.It("prints help and exits 0", func() {
		exit, stdout, stderr := run("--help")
		gomega.Expect(exit).To(gomega.Equal(0))
		gomega.Expect(stdout).To(gomega.ContainSubstring("usage: a2a-local-control"))
		gomega.Expect(stderr).To(gomega.BeEmpty())
	})
})
