// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package fleetlegs_test

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"

	"github.com/bborbe/claude-supervisor/pkg/fleetlegs"
)

func TestFleetLegs(t *testing.T) {
	gomega.RegisterFailHandler(ginkgo.Fail)
	ginkgo.RunSpecs(t, "fleet-legs suite")
}

// These cover the CLI argument surface, which the parity fixture CANNOT see: every
// captured case passes well-formed flags in the `--flag value` spelling, so a port that
// rejected `--flag=value`, swallowed another option as a value, or treated an empty
// `--not-run` as an absent one would still replay green. `task-claim` and
// `under-target-state` each shipped exactly that class of defect.
var _ = ginkgo.Describe("fleet-legs argument handling", func() {
	var digest string

	ginkgo.BeforeEach(func() {
		digest = filepath.Join(ginkgo.GinkgoT().TempDir(), "round.digest")
		gomega.Expect(os.WriteFile(digest, []byte("header\n"), 0o600)).To(gomega.Succeed())
	})

	run := func(argv ...string) (int, string, string) {
		var stdout, stderr bytes.Buffer
		exit := fleetlegs.Run(argv, &stdout, &stderr)
		return exit, stdout.String(), stderr.String()
	}

	ginkgo.It("accepts --digest=value as argparse does", func() {
		exit, _, stderr := run("--digest="+digest, "--check")
		gomega.Expect(stderr).NotTo(gomega.ContainSubstring("unrecognized arguments"))
		gomega.Expect(exit).To(gomega.Equal(fleetlegs.ExitIncomplete))
	})

	ginkgo.It("accepts --leg=value and --count=value", func() {
		exit, _, stderr := run("--digest", digest, "--leg=lapsed-managers", "--count=2")
		gomega.Expect(stderr).NotTo(gomega.ContainSubstring("unrecognized arguments"))
		gomega.Expect(exit).To(gomega.Equal(0))
	})

	ginkgo.It("refuses a missing --digest", func() {
		exit, _, stderr := run("--check")
		gomega.Expect(exit).To(gomega.Equal(2))
		gomega.Expect(stderr).To(gomega.ContainSubstring("required: --digest"))
	})

	ginkgo.It("refuses an unknown flag rather than ignoring it", func() {
		exit, _, stderr := run("--digest", digest, "--chek")
		gomega.Expect(exit).To(gomega.Equal(2))
		gomega.Expect(stderr).To(gomega.ContainSubstring("unrecognized arguments: --chek"))
	})

	ginkgo.It("refuses a positional token", func() {
		exit, _, stderr := run("--digest", digest, "--check", "stray")
		gomega.Expect(exit).To(gomega.Equal(2))
		gomega.Expect(stderr).To(gomega.ContainSubstring("unrecognized arguments: stray"))
	})

	ginkgo.It("treats another option as a missing value, not as the value", func() {
		exit, _, stderr := run("--digest", "--check")
		gomega.Expect(exit).To(gomega.Equal(2))
		gomega.Expect(stderr).To(gomega.ContainSubstring("argument --digest: expected one argument"))
	})

	ginkgo.It("refuses a non-integer --count", func() {
		exit, _, stderr := run("--digest", digest, "--leg", "lapsed-managers", "--count", "x")
		gomega.Expect(exit).To(gomega.Equal(2))
		gomega.Expect(stderr).To(gomega.ContainSubstring("invalid int value: 'x'"))
	})

	ginkgo.It("refuses a negative --count", func() {
		exit, _, stderr := run("--digest", digest, "--leg", "lapsed-managers", "--count", "-1")
		gomega.Expect(exit).To(gomega.Equal(2))
		gomega.Expect(stderr).To(gomega.ContainSubstring("cannot be negative"))
	})

	ginkgo.It("refuses an empty --not-run as a missing reason, not as no verb", func() {
		exit, _, stderr := run("--digest", digest, "--leg", "keep-alive", "--not-run", "")
		gomega.Expect(exit).To(gomega.Equal(2))
		gomega.Expect(stderr).To(gomega.ContainSubstring("needs a reason"))
		gomega.Expect(stderr).NotTo(gomega.ContainSubstring("one of --check"))
	})

	ginkgo.It("refuses --status combined with another verb", func() {
		exit, _, stderr := run("--digest", digest, "--status", "--check")
		gomega.Expect(exit).To(gomega.Equal(2))
		gomega.Expect(stderr).To(gomega.ContainSubstring("--status takes no"))
	})

	ginkgo.It("refuses --floor and --exact together", func() {
		exit, _, stderr := run("--digest", digest, "--leg", "dead-workers", "--count", "2",
			"--floor", "--exact")
		gomega.Expect(exit).To(gomega.Equal(2))
		gomega.Expect(stderr).To(gomega.ContainSubstring("mutually exclusive"))
	})

	ginkgo.It("refuses --count and --not-run together", func() {
		exit, _, stderr := run("--digest", digest, "--leg", "keep-alive", "--count", "1",
			"--not-run", "why")
		gomega.Expect(exit).To(gomega.Equal(2))
		gomega.Expect(stderr).To(gomega.ContainSubstring("mutually exclusive"))
	})

	ginkgo.It("prints nothing on stdout when it refuses", func() {
		exit, stdout, _ := run("--digest", digest, "--leg", "nope", "--count", "1")
		gomega.Expect(exit).To(gomega.Equal(fleetlegs.ExitFailed))
		gomega.Expect(stdout).To(gomega.BeEmpty())
	})
})
