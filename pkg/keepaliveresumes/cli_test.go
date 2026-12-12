// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package keepaliveresumes

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"

	"github.com/bborbe/claude-supervisor/pkg"
)

func TestKeepaliveResumes(t *testing.T) {
	gomega.RegisterFailHandler(ginkgo.Fail)
	ginkgo.RunSpecs(t, "Keepalive Resumes Suite")
}

var _ = ginkgo.Describe("keepalive-resumes", func() {
	var (
		root  string
		vault string
		goal  string
	)

	ginkgo.BeforeEach(func() {
		root = ginkgo.GinkgoT().TempDir()
		vault = ginkgo.GinkgoT().TempDir()
		goal = "Some Goal"
		ginkgo.GinkgoT().Setenv("MANAGER_RESUMES_STATE_DIR", root)
	})

	ginkgo.It("prints the ledger the store holds", func() {
		store := pkg.NewTopicKeepaliveStore(vault, goal, "goal")
		gomega.Expect(os.MkdirAll(filepath.Dir(store.ResumePath()), 0o750)).To(gomega.Succeed())
		gomega.Expect(os.WriteFile(
			store.ResumePath(),
			[]byte(`{"resumes":[12.5],"sessions":[[12.5,"sid-1"]]}`),
			0o600,
		)).To(gomega.Succeed())

		var stdout, stderr bytes.Buffer
		code := RunCLI(&stdout, &stderr, []string{"--vault", vault, "--subject", goal})

		gomega.Expect(code).To(gomega.Equal(ExitOK), stderr.String())
		var document pkg.TopicResumeDoc
		gomega.Expect(json.Unmarshal(stdout.Bytes(), &document)).To(gomega.Succeed())
		gomega.Expect(document.Resumes).To(gomega.Equal([]float64{12.5}))
		gomega.Expect(document.Sessions).To(gomega.Equal([][]any{{12.5, "sid-1"}}))
	})

	ginkgo.It("prints an empty document when the ledger does not exist", func() {
		var stdout, stderr bytes.Buffer
		code := RunCLI(&stdout, &stderr, []string{"--vault", vault, "--subject", goal})

		gomega.Expect(code).To(gomega.Equal(ExitOK), stderr.String())
		var document pkg.TopicResumeDoc
		gomega.Expect(json.Unmarshal(stdout.Bytes(), &document)).To(gomega.Succeed())
		gomega.Expect(document.Resumes).To(gomega.BeEmpty())
		gomega.Expect(document.Sessions).To(gomega.BeEmpty())
	})

	ginkgo.DescribeTable("refuses a bad invocation",
		func(args []string) {
			var stdout, stderr bytes.Buffer
			gomega.Expect(RunCLI(&stdout, &stderr, args)).To(gomega.Equal(ExitUsage))
			gomega.Expect(stdout.String()).To(gomega.BeEmpty())
		},
		ginkgo.Entry("no vault", []string{"--subject", "Some Goal"}),
		ginkgo.Entry("no subject", []string{"--vault", "/tmp"}),
		ginkgo.Entry("unknown branch", []string{"--vault", "/tmp", "--subject", "S", "--branch", "fleet"}),
		ginkgo.Entry("a stray word", []string{"--vault", "/tmp", "--subject", "Some", "Goal"}),
	)
})
