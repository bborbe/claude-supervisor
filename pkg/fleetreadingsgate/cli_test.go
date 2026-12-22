// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package fleetreadingsgate

import (
	"bytes"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

var _ = ginkgo.Describe("parseArgs", func() {
	parse := func(argv []string) (*cliArgs, int, bool, string, string) {
		var stdout, stderr bytes.Buffer
		args, code, ok := parseArgs(argv, &stdout, &stderr)
		return args, code, ok, stdout.String(), stderr.String()
	}

	ginkgo.It("parses every value option and both flags", func() {
		args, _, ok, _, _ := parse([]string{
			"--tasks-dir", "/v/25 Tasks", "--vault", "/v", "--session", "s",
			"--state", "/s.json", "--plugin-root", "/p", "--alerts-script", "/a.sh",
			"--save", "--frozen-crossing", "--now", "2026-12-10T12:00:00Z",
		})
		gomega.Expect(ok).To(gomega.BeTrue())
		gomega.Expect(args.tasksDir).To(gomega.Equal("/v/25 Tasks"))
		gomega.Expect(args.vault).To(gomega.Equal("/v"))
		gomega.Expect(args.session).To(gomega.Equal("s"))
		gomega.Expect(args.state).To(gomega.Equal("/s.json"))
		gomega.Expect(args.pluginRoot).To(gomega.Equal("/p"))
		gomega.Expect(args.alertsScript).To(gomega.Equal("/a.sh"))
		gomega.Expect(args.save).To(gomega.BeTrue())
		gomega.Expect(args.frozenCross).To(gomega.BeTrue())
		gomega.Expect(args.now).To(gomega.Equal("2026-12-10T12:00:00Z"))
	})

	ginkgo.It("accepts --flag=value and unambiguous abbreviations", func() {
		args, _, ok, _, _ := parse([]string{"--task=/v/25 Tasks", "--sav"})
		gomega.Expect(ok).To(gomega.BeTrue())
		gomega.Expect(args.tasksDir).To(gomega.Equal("/v/25 Tasks"))
		gomega.Expect(args.save).To(gomega.BeTrue())
	})

	ginkgo.It("defaults session from CLAUDE_CODE_SESSION_ID", func() {
		ginkgo.GinkgoT().Setenv("CLAUDE_CODE_SESSION_ID", "env-session")
		args, _, ok, _, _ := parse([]string{"--tasks-dir", "/v"})
		gomega.Expect(ok).To(gomega.BeTrue())
		gomega.Expect(args.session).To(gomega.Equal("env-session"))
	})

	ginkgo.It("prints the argparse help and exits 0 on --help", func() {
		_, code, ok, stdout, _ := parse([]string{"--help"})
		gomega.Expect(ok).To(gomega.BeFalse())
		gomega.Expect(code).To(gomega.Equal(0))
		gomega.Expect(stdout).To(gomega.HavePrefix("usage: fleet-readings-gate.py [-h]"))
		gomega.Expect(stdout).To(gomega.ContainSubstring("--frozen-crossing"))
	})

	ginkgo.It("refuses a missing --tasks-dir with the argparse error and exit 2", func() {
		_, code, ok, stdout, stderr := parse(nil)
		gomega.Expect(ok).To(gomega.BeFalse())
		gomega.Expect(code).To(gomega.Equal(exitFailed))
		gomega.Expect(stdout).To(gomega.BeEmpty())
		gomega.Expect(stderr).To(gomega.ContainSubstring(
			"fleet-readings-gate.py: error: the following arguments are required: --tasks-dir",
		))
	})

	ginkgo.It("refuses an unknown flag with the argparse error and exit 2", func() {
		_, code, ok, _, stderr := parse([]string{"--tasks-dir", "/v", "--bogus"})
		gomega.Expect(ok).To(gomega.BeFalse())
		gomega.Expect(code).To(gomega.Equal(exitFailed))
		gomega.Expect(stderr).To(gomega.ContainSubstring(
			"fleet-readings-gate.py: error: unrecognized arguments: --bogus",
		))
	})

	ginkgo.It("reports an ambiguous abbreviation", func() {
		_, code, ok, _, stderr := parse([]string{"--tasks-dir", "/v", "--s"})
		gomega.Expect(ok).To(gomega.BeFalse())
		gomega.Expect(code).To(gomega.Equal(exitFailed))
		gomega.Expect(stderr).To(gomega.ContainSubstring(
			"ambiguous option: --s could match --session, --state, --save",
		))
	})

	ginkgo.It("treats -- like argparse: it and everything after are unrecognized", func() {
		_, code, ok, _, stderr := parse([]string{"--tasks-dir", "/v", "--"})
		gomega.Expect(ok).To(gomega.BeFalse())
		gomega.Expect(code).To(gomega.Equal(exitFailed))
		gomega.Expect(stderr).To(gomega.ContainSubstring("unrecognized arguments: --"))
		_, code, ok, _, stderr = parse([]string{"--tasks-dir", "/v", "--", "extra"})
		gomega.Expect(ok).To(gomega.BeFalse())
		gomega.Expect(code).To(gomega.Equal(exitFailed))
		gomega.Expect(stderr).To(gomega.ContainSubstring("unrecognized arguments: -- extra"))
	})

	ginkgo.It("refuses a single-dash token as a value, but accepts a negative number", func() {
		_, code, ok, _, stderr := parse([]string{"--tasks-dir", "-x"})
		gomega.Expect(ok).To(gomega.BeFalse())
		gomega.Expect(code).To(gomega.Equal(exitFailed))
		gomega.Expect(stderr).To(gomega.ContainSubstring("argument --tasks-dir: expected one argument"))
		args, _, ok, _, _ := parse([]string{"--tasks-dir", "/v", "--now", "-5"})
		gomega.Expect(ok).To(gomega.BeTrue())
		gomega.Expect(args.now).To(gomega.Equal("-5"))
	})

	ginkgo.It("refuses a value option with no value", func() {
		_, code, ok, _, stderr := parse([]string{"--tasks-dir"})
		gomega.Expect(ok).To(gomega.BeFalse())
		gomega.Expect(code).To(gomega.Equal(exitFailed))
		gomega.Expect(stderr).To(gomega.ContainSubstring(
			"argument --tasks-dir: expected one argument",
		))
	})
})
