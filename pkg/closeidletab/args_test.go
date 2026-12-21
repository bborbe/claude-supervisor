// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package closeidletab

import (
	"bytes"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

var _ = ginkgo.Describe("ParseArgs", func() {
	parse := func(argv ...string) (Args, string, string, int, bool) {
		var out, errOut bytes.Buffer
		args, code, ok := ParseArgs(argv, &out, &errOut)
		return args, out.String(), errOut.String(), code, ok
	}

	ginkgo.It("accepts a flag after the positional, as argparse does", func() {
		args, _, _, code, ok := parse("sid-1", "--dry-run")
		gomega.Expect(ok).To(gomega.BeTrue())
		gomega.Expect(code).To(gomega.Equal(0))
		gomega.Expect(args.DryRun).To(gomega.BeTrue())
		gomega.Expect(args.SessionIDs).To(gomega.Equal([]string{"sid-1"}))
	})

	ginkgo.It("reads several session ids", func() {
		args, _, _, _, ok := parse("sid-1", "sid-2", "--dry-run")
		gomega.Expect(ok).To(gomega.BeTrue())
		gomega.Expect(args.SessionIDs).To(gomega.Equal([]string{"sid-1", "sid-2"}))
	})

	ginkgo.It("accepts --sessions-dir with a separate value", func() {
		args, _, _, _, ok := parse("--sessions-dir", "/tmp/registry", "sid-1")
		gomega.Expect(ok).To(gomega.BeTrue())
		gomega.Expect(args.SessionsDir).To(gomega.Equal("/tmp/registry"))
	})

	ginkgo.It("accepts --sessions-dir=DIR, which the hand-rolled parser ignored", func() {
		args, _, _, _, ok := parse("--sessions-dir=/tmp/registry", "--dry-run", "sid-1")
		gomega.Expect(ok).To(gomega.BeTrue())
		gomega.Expect(args.SessionsDir).To(gomega.Equal("/tmp/registry"))
		gomega.Expect(args.SessionIDs).To(gomega.Equal([]string{"sid-1"}))
	})

	ginkgo.It("keeps the last --sessions-dir, as argparse does", func() {
		args, _, _, _, ok := parse("--sessions-dir", "/tmp/a", "--sessions-dir", "/tmp/b", "sid-1")
		gomega.Expect(ok).To(gomega.BeTrue())
		gomega.Expect(args.SessionsDir).To(gomega.Equal("/tmp/b"))
	})

	ginkgo.It("refuses an unknown long flag instead of closing a session named like it", func() {
		args, _, errOut, code, ok := parse("--dryrun", "sid-1")
		gomega.Expect(ok).To(gomega.BeFalse())
		gomega.Expect(code).To(gomega.Equal(UsageExitCode))
		gomega.Expect(args.SessionIDs).To(gomega.BeNil())
		gomega.Expect(errOut).To(gomega.ContainSubstring("unrecognized arguments: --dryrun"))
	})

	ginkgo.It("refuses an unknown flag after a positional", func() {
		_, _, errOut, code, ok := parse("sid-1", "--dry-run", "--unknown")
		gomega.Expect(ok).To(gomega.BeFalse())
		gomega.Expect(code).To(gomega.Equal(UsageExitCode))
		gomega.Expect(errOut).To(gomega.ContainSubstring("unrecognized arguments: --unknown"))
	})

	ginkgo.It("refuses an unknown short flag", func() {
		_, _, errOut, code, ok := parse("-x", "sid-1")
		gomega.Expect(ok).To(gomega.BeFalse())
		gomega.Expect(code).To(gomega.Equal(UsageExitCode))
		gomega.Expect(errOut).To(gomega.ContainSubstring("unrecognized arguments: -x"))
	})

	ginkgo.It("refuses an explicit argument on --dry-run", func() {
		_, _, errOut, code, ok := parse("--dry-run=1", "sid-1")
		gomega.Expect(ok).To(gomega.BeFalse())
		gomega.Expect(code).To(gomega.Equal(UsageExitCode))
		gomega.Expect(errOut).To(gomega.ContainSubstring("ignored explicit argument '1'"))
	})

	ginkgo.It("refuses --sessions-dir followed by an option", func() {
		_, _, errOut, code, ok := parse("--sessions-dir", "--dry-run", "sid-1")
		gomega.Expect(ok).To(gomega.BeFalse())
		gomega.Expect(code).To(gomega.Equal(UsageExitCode))
		gomega.Expect(errOut).To(gomega.ContainSubstring("argument --sessions-dir: expected one argument"))
	})

	ginkgo.It("refuses --sessions-dir with no value at the end", func() {
		_, _, errOut, code, ok := parse("sid-1", "--sessions-dir")
		gomega.Expect(ok).To(gomega.BeFalse())
		gomega.Expect(code).To(gomega.Equal(UsageExitCode))
		gomega.Expect(errOut).To(gomega.ContainSubstring("expected one argument"))
	})

	ginkgo.It("resolves an unambiguous long-option prefix, as argparse abbreviates", func() {
		args, _, _, _, ok := parse("--dry", "sid-1")
		gomega.Expect(ok).To(gomega.BeTrue())
		gomega.Expect(args.DryRun).To(gomega.BeTrue())
		args, _, _, _, ok = parse("--sess=/tmp/registry", "sid-1")
		gomega.Expect(ok).To(gomega.BeTrue())
		gomega.Expect(args.SessionsDir).To(gomega.Equal("/tmp/registry"))
	})

	ginkgo.It("treats everything after -- as positional", func() {
		args, _, _, _, ok := parse("--dry-run", "--", "--weird-id", "--dry-run")
		gomega.Expect(ok).To(gomega.BeTrue())
		gomega.Expect(args.DryRun).To(gomega.BeTrue())
		gomega.Expect(args.SessionIDs).To(gomega.Equal([]string{"--weird-id", "--dry-run"}))
	})

	ginkgo.It("refuses a missing positional", func() {
		_, _, errOut, code, ok := parse("--dry-run")
		gomega.Expect(ok).To(gomega.BeFalse())
		gomega.Expect(code).To(gomega.Equal(UsageExitCode))
		gomega.Expect(errOut).To(gomega.ContainSubstring("the following arguments are required: session_ids"))
	})

	ginkgo.It("keeps a positional verbatim, as argparse does", func() {
		args, _, _, _, ok := parse("--dry-run", "   ")
		gomega.Expect(ok).To(gomega.BeTrue())
		gomega.Expect(args.SessionIDs).To(gomega.Equal([]string{"   "}))
	})

	ginkgo.It("prints the usage on stdout and exits 0 for -h and --help", func() {
		for _, flag := range []string{"-h", "--help"} {
			_, out, errOut, code, ok := parse(flag)
			gomega.Expect(ok).To(gomega.BeFalse())
			gomega.Expect(code).To(gomega.Equal(0))
			gomega.Expect(out).To(gomega.ContainSubstring("usage: claude-wrapper close-idle-tab"))
			gomega.Expect(errOut).To(gomega.BeEmpty())
		}
	})
})
