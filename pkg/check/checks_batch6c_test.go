// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package check

import (
	"path/filepath"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

var _ = ginkgo.Describe("drive-unverifiable-paste", func() {
	var root string

	// staticTree writes the three files the static half reads, with every marker present.
	staticTree := func(r string) {
		writeFixture(r, "agents/fleet-drive.md",
			"UNVERIFIABLE BLOCK — replace with handle's output, verbatim\n\n"+
				"claude-wrapper drive-unverifiable handle --entries <rows> --json-out <p> --digest <d>\n")
		writeFixture(r, "commands/steps/drive.md",
			"Print the `UNVERIFIABLE` block first, then run "+
				"`claude-wrapper check drive-unverifiable-paste --digest <d> --drive <p>`.\n")
		// The producer and the digest writer live in the Go package now, so the fixture writes
		// those two files rather than a script that no longer exists.
		writeFixture(r, "pkg/driveunverifiable/render.go",
			"// UNVERIFIABLE ESCALATIONS —\n")
		writeFixture(r, "pkg/driveunverifiable/digest.go",
			"func WriteDigest(path, block string) (bool, error) { return false, nil }\n")
	}

	// artifacts writes a digest/drive pair whose blocks match.
	artifacts := func(r, block string) (string, string) {
		digest := filepath.Join(r, "round.digest")
		drive := filepath.Join(r, "round.drive")
		writeFixture(r, "round.digest",
			"prefix\n"+driveUnverifiableDigestBegin+"\n"+block+"\n"+driveUnverifiableDigestEnd+"\nsuffix\n")
		writeFixture(r, "round.drive", "preamble\n"+block+"\n\nNUDGES\n  TO: Alpha | x\n")
		return digest, drive
	}

	ginkgo.BeforeEach(func() {
		root = ginkgo.GinkgoT().TempDir()
		staticTree(root)
	})

	ginkgo.It("passes the static contract on the shipped markers", func() {
		stdout, stderr, code := runCheck(runDriveUnverifiablePaste, root)
		gomega.Expect(code).To(gomega.Equal(0), stderr)
		gomega.Expect(stdout).To(gomega.Equal(
			"drive-unverifiable-paste ok: payload template, step 6b's --digest, the round's " +
				"print step, the producer line and the script's --digest all present (static contract)\n"))
	})

	ginkgo.It("passes a pair whose blocks agree", func() {
		block := "UNVERIFIABLE —\nUNVERIFIABLE ESCALATIONS —\n  row one\n"
		digest, drive := artifacts(root, block)

		stdout, stderr, code := runCheck6bArgs(runDriveUnverifiablePaste, root,
			[]string{"--digest", digest, "--drive", drive})
		gomega.Expect(code).To(gomega.Equal(0), stderr)
		gomega.Expect(stdout).To(gomega.ContainSubstring("+ artifacts " + digest + " / " + drive))
	})

	ginkgo.It("fails a pair whose blocks disagree", func() {
		digest := filepath.Join(root, "round.digest")
		drive := filepath.Join(root, "round.drive")
		writeFixture(root, "round.digest",
			driveUnverifiableDigestBegin+"\nUNVERIFIABLE —\n  digest row\n"+driveUnverifiableDigestEnd+"\n")
		writeFixture(root, "round.drive", "UNVERIFIABLE —\n  drive row\n\nNUDGES\n")

		_, stderr, code := runCheck6bArgs(runDriveUnverifiablePaste, root,
			[]string{"--digest", digest, "--drive", drive})
		gomega.Expect(code).To(gomega.Equal(1))
		gomega.Expect(stderr).To(gomega.ContainSubstring("UNVERIFIABLE blocks disagree"))
	})

	ginkgo.It("fails a round that lost the block entirely", func() {
		digest := filepath.Join(root, "round.digest")
		drive := filepath.Join(root, "round.drive")
		writeFixture(root, "round.digest", "nothing here\n")
		writeFixture(root, "round.drive", "NUDGES\n")

		_, stderr, code := runCheck6bArgs(runDriveUnverifiablePaste, root,
			[]string{"--digest", digest, "--drive", drive})
		gomega.Expect(code).To(gomega.Equal(1))
		gomega.Expect(stderr).To(gomega.ContainSubstring("carries no UNVERIFIABLE block"))
	})

	ginkgo.It("fails a half-given pair rather than falling through to the static run", func() {
		_, stderr, code := runCheck6bArgs(runDriveUnverifiablePaste, root,
			[]string{"--digest", "only.digest"})
		gomega.Expect(code).To(gomega.Equal(1))
		gomega.Expect(stderr).To(gomega.ContainSubstring("must be given together"))
	})

	ginkgo.It("fails an unknown flag rather than passing unmeasured", func() {
		_, stderr, code := runCheck6bArgs(runDriveUnverifiablePaste, root, []string{"--digset", "x"})
		gomega.Expect(code).To(gomega.Equal(1))
		gomega.Expect(stderr).To(gomega.ContainSubstring("unknown flag --digset"))
	})

	ginkgo.It("fails when the payload template loses its section", func() {
		writeFixture(root, "agents/fleet-drive.md",
			"claude-wrapper drive-unverifiable handle --entries <rows> --json-out <p> --digest <d>\n")
		_, stderr, code := runCheck(runDriveUnverifiablePaste, root)
		gomega.Expect(code).To(gomega.Equal(1))
		gomega.Expect(stderr).To(gomega.ContainSubstring("carries no `UNVERIFIABLE —` section"))
	})

	ginkgo.It("fails when step 6b drops the --digest flag", func() {
		writeFixture(root, "agents/fleet-drive.md",
			"UNVERIFIABLE BLOCK — replace with handle's output, verbatim\n\n"+
				"claude-wrapper drive-unverifiable handle --entries <rows> --json-out <p>\n")
		_, stderr, code := runCheck(runDriveUnverifiablePaste, root)
		gomega.Expect(code).To(gomega.Equal(1))
		gomega.Expect(stderr).To(gomega.ContainSubstring("no longer passes --json-out and --digest"))
	})
})

var _ = ginkgo.Describe("batch-6c checks on the shipped tree", func() {
	var root string
	ginkgo.BeforeEach(func() {
		var err error
		root, err = RepoRoot()
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
	})

	ginkgo.It("passes drive-unverifiable-paste", func() {
		stdout, stderr, code := runCheck(runDriveUnverifiablePaste, root)
		gomega.Expect(code).To(gomega.Equal(0), stderr)
		gomega.Expect(stdout).To(gomega.Equal(
			"drive-unverifiable-paste ok: payload template, step 6b's --digest, the round's " +
				"print step, the producer line and the script's --digest all present (static contract)\n"))
	})
})
