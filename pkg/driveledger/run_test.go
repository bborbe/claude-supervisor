// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package driveledger_test

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"

	"github.com/bborbe/claude-supervisor/pkg/driveledger"
)

func TestDriveLedger(t *testing.T) {
	gomega.RegisterFailHandler(ginkgo.Fail)
	ginkgo.RunSpecs(t, "drive-ledger suite")
}

// These cover the CLI argument surface, which the parity fixture CANNOT see: every
// captured case passes a well-formed subcommand.
var _ = ginkgo.Describe("drive-ledger argument handling", func() {
	var ledger string

	ginkgo.BeforeEach(func() {
		ledger = filepath.Join(ginkgo.GinkgoT().TempDir(), "ledger.json")
		gomega.Expect(os.Setenv("SUPERVISOR_DRIVE_LEDGER", ledger)).To(gomega.Succeed())
		ginkgo.DeferCleanup(func() { _ = os.Unsetenv("SUPERVISOR_DRIVE_LEDGER") })
	})

	run := func(argv []string, stdin string) (int, string, string) {
		var stdout, stderr bytes.Buffer
		exit := driveledger.Run(argv, strings.NewReader(stdin), &stdout, &stderr)
		return exit, stdout.String(), stderr.String()
	}

	ginkgo.It("refuses a missing subcommand", func() {
		exit, stdout, stderr := run(nil, "")
		gomega.Expect(exit).To(gomega.Equal(2))
		gomega.Expect(stderr).To(gomega.ContainSubstring("required: command"))
		gomega.Expect(stdout).To(gomega.BeEmpty())
	})

	ginkgo.It("refuses an unknown subcommand", func() {
		exit, _, stderr := run([]string{"nope"}, "")
		gomega.Expect(exit).To(gomega.Equal(2))
		gomega.Expect(stderr).To(gomega.ContainSubstring("invalid choice: 'nope'"))
	})

	ginkgo.It("refuses an unknown flag", func() {
		exit, _, stderr := run([]string{"read", "--wat"}, "")
		gomega.Expect(exit).To(gomega.Equal(2))
		gomega.Expect(stderr).To(gomega.ContainSubstring("unrecognized arguments: --wat"))
	})

	ginkgo.It("honours SUPERVISOR_DRIVE_LEDGER", func() {
		exit, stdout, _ := run([]string{"read"}, "")
		gomega.Expect(exit).To(gomega.Equal(0))
		gomega.Expect(stdout).To(gomega.ContainSubstring(`"entries": []`))
	})

	ginkgo.It("writes the ledger through the env path on merge", func() {
		exit, stdout, _ := run([]string{"merge"},
			`{"round":"r1","entries":[{"session_id":"aaaaaaaa","verdict":"revive"}]}`)
		gomega.Expect(exit).To(gomega.Equal(0))
		gomega.Expect(stdout).To(gomega.ContainSubstring("ledger written: 1 entries · r1 · bak: no"))
		body, err := os.ReadFile(ledger)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(string(body)).To(gomega.ContainSubstring(`"session_id": "aaaaaaaa"`))
	})

	ginkgo.It("refuses trailing data after the ledger's first JSON value", func() {
		gomega.Expect(os.WriteFile(ledger, []byte(`{"round":"r"}{"entries":[]}`), 0o600)).To(gomega.Succeed())
		exit, stdout, stderr := run([]string{"read"}, "")
		gomega.Expect(exit).To(gomega.Equal(driveledger.Refused))
		gomega.Expect(stdout).To(gomega.BeEmpty())
		gomega.Expect(stderr).To(gomega.ContainSubstring("cannot be parsed"))
	})

	ginkgo.It("answers -h without refusing", func() {
		exit, stdout, stderr := run([]string{"-h"}, "")
		gomega.Expect(exit).To(gomega.Equal(0))
		gomega.Expect(stdout).To(gomega.ContainSubstring("usage: drive-ledger"))
		gomega.Expect(stderr).To(gomega.BeEmpty())
	})

	ginkgo.It("writes the ledger owner-only", func() {
		nested := filepath.Join(filepath.Dir(ledger), "state", "ledger.json")
		gomega.Expect(os.Setenv("SUPERVISOR_DRIVE_LEDGER", nested)).To(gomega.Succeed())
		exit, _, _ := run([]string{"merge"},
			`{"round":"r1","entries":[{"session_id":"aaaaaaaa","verdict":"revive"}]}`)
		gomega.Expect(exit).To(gomega.Equal(0))
		info, err := os.Stat(nested)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(info.Mode().Perm()).To(gomega.Equal(os.FileMode(0o600)))
		dirInfo, err := os.Stat(filepath.Dir(nested))
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(dirInfo.Mode().Perm()).To(gomega.Equal(os.FileMode(0o700)))
	})

	ginkgo.It("prints nothing on stdout when it refuses", func() {
		exit, stdout, _ := run([]string{"merge"}, `{"round":"r","entries":[{"session_id":"a","verdict":"nope"}]}`)
		gomega.Expect(exit).To(gomega.Equal(driveledger.Refused))
		gomega.Expect(stdout).To(gomega.BeEmpty())
		_, err := os.Stat(ledger)
		gomega.Expect(os.IsNotExist(err)).To(gomega.BeTrue())
	})

	ginkgo.It("preserves the retained-row change-signal fields through merge and read", func() {
		exit, _, stderr := run([]string{"merge"}, `{"round":"r1","entries":[{
			"session_id":"aaaaaaaa","verdict":"blocked","task_file":"/vault/a.md",
			"reprobe_verdict":"needs-step-4","reprobe_probe":"status=in_progress",
			"probe_inputs":"mtime=1700000000 status=in_progress phase=execution open_boxes=3 bucket=parked",
			"probe_round":"R-1","unchanged_since":1700000000}]}`)
		gomega.Expect(exit).To(gomega.Equal(0), stderr)
		exit, stdout, stderr := run([]string{"read"}, "")
		gomega.Expect(exit).To(gomega.Equal(0), stderr)
		gomega.Expect(stdout).To(gomega.ContainSubstring(`"probe_inputs": "mtime=1700000000 status=in_progress phase=execution open_boxes=3 bucket=parked"`))
		gomega.Expect(stdout).To(gomega.ContainSubstring(`"probe_round": "R-1"`))
		gomega.Expect(stdout).To(gomega.ContainSubstring(`"unchanged_since": 1700000000`))
	})

	ginkgo.It("omits the optional change-signal fields for a legacy entry", func() {
		exit, _, stderr := run([]string{"merge"}, `{"round":"r1","entries":[{"session_id":"aaaaaaaa","verdict":"revive"}]}`)
		gomega.Expect(exit).To(gomega.Equal(0), stderr)
		exit, stdout, stderr := run([]string{"read"}, "")
		gomega.Expect(exit).To(gomega.Equal(0), stderr)
		gomega.Expect(stdout).NotTo(gomega.ContainSubstring("probe_inputs"))
		gomega.Expect(stdout).NotTo(gomega.ContainSubstring("probe_round"))
		gomega.Expect(stdout).NotTo(gomega.ContainSubstring("unchanged_since"))
	})
})
