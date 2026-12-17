// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package subjectreap_test

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"

	"github.com/bborbe/claude-supervisor/pkg/subjectreap"
)

func TestSubjectReap(t *testing.T) {
	gomega.RegisterFailHandler(ginkgo.Fail)
	ginkgo.RunSpecs(t, "subjectreap suite")
}

type noopRunner struct{}

func (noopRunner) Run(_ context.Context, _ []string) (int, string, string, error) {
	return 0, "[]", "", nil
}
func deps() subjectreap.Deps {
	return subjectreap.Deps{
		Runner:       noopRunner{},
		Now:          func() time.Time { return time.Date(2026, 12, 17, 12, 0, 0, 0, time.UTC) },
		VaultCLICmd:  []string{"vault-cli"},
		LivenessCmd:  []string{"liveness-oracle"},
		AttentionCmd: []string{"attention-ask"},
	}
}
func run(argv ...string) (int, string, string) {
	var stdout, stderr bytes.Buffer
	exit := subjectreap.RunWithDeps(context.Background(), argv, &stdout, &stderr, deps())
	return exit, stdout.String(), stderr.String()
}

var _ = ginkgo.Describe("CLI surface", func() {
	ginkgo.It("refuses an unknown flag", func() {
		exit, _, errOut := run("--nope")
		gomega.Expect(exit).To(gomega.Equal(2))
		gomega.Expect(errOut).To(gomega.ContainSubstring(
			"subject-reap.py: error: unrecognized arguments: --nope"))
	})
	ginkgo.It("prints help and exits 0", func() {
		exit, out, _ := run("--help")
		gomega.Expect(exit).To(gomega.Equal(0))
		gomega.Expect(out).To(gomega.ContainSubstring("Reap a manager whose goal or topic subject is terminal."))
	})
	ginkgo.It("parses --name=value and repeatable --vault-root", func() {
		dir := ginkgo.GinkgoT().TempDir()
		gomega.Expect(os.MkdirAll(filepath.Join(dir, "24 Goals"), 0o700)).To(gomega.Succeed())
		exit, out, _ := run("--vault-root="+dir, "--vault-root", dir, "--json")
		gomega.Expect(exit).To(gomega.Equal(0))
		gomega.Expect(strings.TrimSpace(out)).To(gomega.ContainSubstring(`"count": 0`))
	})
	ginkgo.It("refuses a missing vault root", func() {
		exit, _, errOut := run("--vault-root", "/tmp/does-not-exist-subject-reap")
		gomega.Expect(exit).To(gomega.Equal(2))
		gomega.Expect(errOut).To(gomega.ContainSubstring("UNKNOWN — vault root not found:"))
	})
	ginkgo.It("refuses a root with neither goals nor topics", func() {
		dir := ginkgo.GinkgoT().TempDir()
		exit, _, errOut := run("--vault-root", dir)
		gomega.Expect(exit).To(gomega.Equal(2))
		gomega.Expect(errOut).To(gomega.ContainSubstring("UNKNOWN — no goals or topics directory under:"))
	})
})
