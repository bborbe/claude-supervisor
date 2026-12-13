// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package notifygate_test

import (
	"context"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"

	"github.com/bborbe/claude-supervisor/pkg/notifygate"
)

var _ = ginkgo.Describe("the production runner", func() {
	ginkgo.It("captures stdout, stderr and the exit code separately", func() {
		result, err := notifygate.ExecRunner(context.Background(), "/bin/sh", []string{"-c", "echo out; echo err >&2; exit 3"}, "")
		gomega.Expect(err).To(gomega.BeNil())
		gomega.Expect(result.Stdout).To(gomega.Equal("out\n"))
		gomega.Expect(result.Stderr).To(gomega.Equal("err\n"))
		gomega.Expect(result.ExitCode).To(gomega.Equal(3))
	})

	ginkgo.It("feeds stdin and reports a zero exit", func() {
		result, err := notifygate.ExecRunner(context.Background(), "/bin/cat", nil, "piped")
		gomega.Expect(err).To(gomega.BeNil())
		gomega.Expect(result.Stdout).To(gomega.Equal("piped"))
		gomega.Expect(result.ExitCode).To(gomega.Equal(0))
	})

	ginkgo.It("returns an error only when the binary cannot start", func() {
		_, err := notifygate.ExecRunner(context.Background(), "/nonexistent-notify-gate-binary", nil, "")
		gomega.Expect(err).NotTo(gomega.BeNil())
	})
})
