// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package driveshare_test

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"

	"github.com/bborbe/claude-supervisor/pkg/driveshare"
)

func TestDriveShare(t *testing.T) {
	gomega.RegisterFailHandler(ginkgo.Fail)
	ginkgo.RunSpecs(t, "drive-share suite")
}

// These cover the argument surface, which the parity fixture cannot see: it always
// passes a well-formed `share --round ... --digest ...`.
var _ = ginkgo.Describe("drive-share argument handling", func() {
	run := func(argv ...string) (int, string, string) {
		var stdout, stderr bytes.Buffer
		exit := driveshare.Run(argv, &stdout, &stderr)
		return exit, stdout.String(), stderr.String()
	}

	ginkgo.It("refuses no subcommand", func() {
		exit, stdout, stderr := run()
		gomega.Expect(exit).To(gomega.Equal(driveshare.Refused))
		gomega.Expect(stderr).To(gomega.ContainSubstring("usage: drive-share"))
		gomega.Expect(stdout).To(gomega.BeEmpty())
	})

	ginkgo.It("refuses an unknown subcommand", func() {
		exit, _, _ := run("nope")
		gomega.Expect(exit).To(gomega.Equal(driveshare.Refused))
	})

	ginkgo.It("refuses a missing --round", func() {
		exit, _, stderr := run("share", "--digest", "x")
		gomega.Expect(exit).To(gomega.Equal(2))
		gomega.Expect(stderr).To(gomega.ContainSubstring("required: --round"))
	})

	ginkgo.It("refuses an unknown flag", func() {
		exit, _, stderr := run("share", "--round", "r", "--digest", "d", "--wat")
		gomega.Expect(exit).To(gomega.Equal(2))
		gomega.Expect(stderr).To(gomega.ContainSubstring("unrecognized arguments: --wat"))
	})

	ginkgo.It("accepts the --round=value form", func() {
		dir := ginkgo.GinkgoT().TempDir()
		digest := filepath.Join(dir, "round.digest")
		gomega.Expect(os.WriteFile(digest, []byte(
			"DIGEST x · 0 sessions\nCLASSIFICATION  UNKNOWN (pass not run)\n"), 0o600)).To(gomega.Succeed())
		exit, stdout, _ := run("share", "--round=2026-12-15T10:00:00Z", "--digest="+digest)
		gomega.Expect(exit).To(gomega.Equal(0))
		gomega.Expect(stdout).To(gomega.ContainSubstring("share: 0/0 (n/a)"))
	})

	ginkgo.It("round-trips a round tag in both spellings", func() {
		colon := driveshare.RoundEpoch("2026-12-15T10:00:00Z")
		dash := driveshare.RoundEpoch("2026-12-15T10-00-00Z")
		gomega.Expect(colon).NotTo(gomega.BeNil())
		gomega.Expect(dash).NotTo(gomega.BeNil())
		gomega.Expect(*colon).To(gomega.Equal(*dash))
		gomega.Expect(driveshare.RoundEpoch("not-a-round")).To(gomega.BeNil())
	})
})
