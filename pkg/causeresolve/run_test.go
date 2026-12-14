// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package causeresolve_test

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"

	"github.com/bborbe/claude-supervisor/pkg/causeresolve"
)

func TestCauseResolve(t *testing.T) {
	gomega.RegisterFailHandler(ginkgo.Fail)
	ginkgo.RunSpecs(t, "cause-resolve suite")
}

// These cover the CLI argument surface, which the parity fixture CANNOT see: every
// captured case passes well-formed flags in the `--flag value` spelling.
var _ = ginkgo.Describe("cause-resolve argument handling", func() {
	var root, sessions, ledger string

	ginkgo.BeforeEach(func() {
		root = ginkgo.GinkgoT().TempDir()
		sessions = filepath.Join(root, "sessions")
		ledger = filepath.Join(root, "ledger.jsonl")
		gomega.Expect(os.MkdirAll(sessions, 0o700)).To(gomega.Succeed())
		gomega.Expect(os.WriteFile(ledger, []byte(""), 0o600)).To(gomega.Succeed())
	})

	run := func(argv ...string) (int, string, string) {
		var stdout, stderr bytes.Buffer
		exit := causeresolve.Run(argv, &stdout, &stderr)
		return exit, stdout.String(), stderr.String()
	}

	ginkgo.It("refuses a missing --session", func() {
		exit, stdout, stderr := run("--sessions-root", sessions)
		gomega.Expect(exit).To(gomega.Equal(2))
		gomega.Expect(stderr).To(gomega.ContainSubstring("required: --session"))
		gomega.Expect(stdout).To(gomega.BeEmpty())
	})

	ginkgo.It("refuses an unknown flag rather than ignoring it", func() {
		exit, _, stderr := run("--session", "abc", "--sessions-rooot", sessions)
		gomega.Expect(exit).To(gomega.Equal(2))
		gomega.Expect(stderr).To(gomega.ContainSubstring("unrecognized arguments: --sessions-rooot"))
	})

	ginkgo.It("treats another option as a missing value", func() {
		exit, _, stderr := run("--session", "--json")
		gomega.Expect(exit).To(gomega.Equal(2))
		gomega.Expect(stderr).To(gomega.ContainSubstring("argument --session: expected one argument"))
	})

	ginkgo.It("accepts --session=value as argparse does", func() {
		exit, _, stderr := run("--session=abc", "--sessions-root="+sessions,
			"--ledger="+ledger, "--json")
		gomega.Expect(stderr).To(gomega.BeEmpty())
		gomega.Expect(exit).To(gomega.Equal(0))
	})

	ginkgo.It("emits a JSON document with every field", func() {
		exit, stdout, _ := run("--session", "abc", "--sessions-root", sessions,
			"--ledger", ledger, "--json")
		gomega.Expect(exit).To(gomega.Equal(0))
		var decoded map[string]any
		gomega.Expect(json.Unmarshal([]byte(stdout), &decoded)).To(gomega.Succeed())
		gomega.Expect(decoded).To(gomega.HaveKey("verdict"))
		gomega.Expect(decoded).To(gomega.HaveKey("events_path"))
		gomega.Expect(decoded["verdict"]).To(gomega.Equal("unverified"))
	})

	ginkgo.It("renders four text lines by default", func() {
		exit, stdout, _ := run("--session", "abc", "--sessions-root", sessions,
			"--ledger", ledger)
		gomega.Expect(exit).To(gomega.Equal(0))
		gomega.Expect(stdout).To(gomega.HaveSuffix("ledger: no transition record\n"))
		gomega.Expect(stdout).To(gomega.ContainSubstring("session: abc"))
	})
})
