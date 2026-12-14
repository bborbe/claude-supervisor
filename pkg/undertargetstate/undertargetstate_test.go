// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package undertargetstate_test

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"

	"github.com/bborbe/claude-supervisor/pkg/undertargetstate"
)

func TestUnderTargetState(t *testing.T) {
	gomega.RegisterFailHandler(ginkgo.Fail)
	ginkgo.RunSpecs(t, "under-target-state suite")
}

// These cover the CLI argument surface, which the parity fixture CANNOT see: every
// captured case passes `--state-dir` positionally and uses well-formed values, so a port
// that ignored the flag or accepted `--live two` would still replay green.
var _ = ginkgo.Describe("under-target-state argument handling", func() {
	ginkgo.It("honours --state-dir over the default", func() {
		dir := ginkgo.GinkgoT().TempDir()
		var stdout, stderr bytes.Buffer
		exit := undertargetstate.Run(
			[]string{"write", "--topic", "manager-layer", "--item-id", "i",
				"--row", "row-a", "--startable", "row-a", "--now", "2026-12-13T10:00:00+01:00",
				"--state-dir", dir},
			&stdout, &stderr, "",
		)
		gomega.Expect(exit).To(gomega.Equal(0), stderr.String())
		_, err := os.Stat(filepath.Join(dir, "manager-layer.json"))
		gomega.Expect(err).NotTo(gomega.HaveOccurred(), "the flag must beat the default")
	})

	ginkgo.It("refuses an unknown flag instead of ignoring it", func() {
		var stdout, stderr bytes.Buffer
		exit := undertargetstate.Run(
			[]string{"read", "--topic", "manager-layer", "--stat-dir", "/tmp/x"},
			&stdout, &stderr, ginkgo.GinkgoT().TempDir(),
		)
		gomega.Expect(exit).To(gomega.Equal(undertargetstate.Refused))
		gomega.Expect(stderr.String()).To(gomega.ContainSubstring("unrecognized arguments: --stat-dir"))
	})

	ginkgo.It("refuses a path-shaped topic on read and clear", func() {
		// The deleted Python test pinned this; the fixture cannot, because every captured
		// case uses a slug. A topic becomes a filename, so `../../etc/passwd` must never
		// reach `statePath`.
		dir := ginkgo.GinkgoT().TempDir()
		for _, verb := range []string{"read", "clear"} {
			var stdout, stderr bytes.Buffer
			exit := undertargetstate.Run(
				[]string{verb, "--topic", "../../etc/passwd"}, &stdout, &stderr, dir)
			gomega.Expect(exit).To(gomega.Equal(undertargetstate.Refused), verb)
			gomega.Expect(stderr.String()).To(gomega.ContainSubstring("is not a slug"), verb)
		}
	})

	ginkgo.It("refuses a positional token instead of dropping it", func() {
		// argparse exits 2 on an undeclared positional; a parser that skipped it would
		// run the verb with the token silently dropped.
		var stdout, stderr bytes.Buffer
		exit := undertargetstate.Run(
			[]string{"read", "--topic", "manager-layer", "oops"},
			&stdout, &stderr, ginkgo.GinkgoT().TempDir())
		gomega.Expect(exit).To(gomega.Equal(undertargetstate.Refused))
		gomega.Expect(stderr.String()).To(gomega.ContainSubstring("unrecognized arguments: oops"))
	})

	ginkgo.It("refuses a non-integer --live", func() {
		var stdout, stderr bytes.Buffer
		exit := undertargetstate.Run(
			[]string{"suppress", "--topic", "manager-layer", "--item-id", "i",
				"--row", "row-a", "--live", "two", "--target", "6"},
			&stdout, &stderr, ginkgo.GinkgoT().TempDir(),
		)
		gomega.Expect(exit).To(gomega.Equal(undertargetstate.Refused))
		gomega.Expect(stderr.String()).To(gomega.ContainSubstring("invalid int value"))
		// ⚠️ The stdout assertion is the point: the Python refuses in argparse, before the
		// verb runs, so a refused suppression must emit NOTHING on stdout. A first cut
		// printed the suppression line before validating and this test passed anyway.
		gomega.Expect(stdout.String()).To(gomega.BeEmpty(), "a refusal emits no suppression line")
	})
})
