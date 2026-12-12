// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package closeworker_test

import (
	"bytes"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"

	"github.com/bborbe/claude-supervisor/pkg/closeworker"
)

var _ = ginkgo.Describe("parsing the close invocation", func() {
	var errOut *bytes.Buffer

	ginkgo.BeforeEach(func() { errOut = &bytes.Buffer{} })

	ginkgo.It("parses a bare session id", func() {
		args, code, ok := closeworker.ParseArgs([]string{"abc"}, errOut)
		gomega.Expect(ok).To(gomega.BeTrue())
		gomega.Expect(code).To(gomega.Equal(0))
		gomega.Expect(args.SessionID).To(gomega.Equal("abc"))
		gomega.Expect(args.DryRun).To(gomega.BeFalse())
	})

	ginkgo.It("parses --dry-run before the id", func() {
		args, _, ok := closeworker.ParseArgs([]string{"--dry-run", "abc"}, errOut)
		gomega.Expect(ok).To(gomega.BeTrue())
		gomega.Expect(args.DryRun).To(gomega.BeTrue())
		gomega.Expect(args.SessionID).To(gomega.Equal("abc"))
	})

	// Go's flag package would stop at the first positional and leave this flag
	// unparsed, closing for real when the caller asked for a dry run.
	ginkgo.It("parses --dry-run AFTER the id", func() {
		args, _, ok := closeworker.ParseArgs([]string{"abc", "--dry-run"}, errOut)
		gomega.Expect(ok).To(gomega.BeTrue())
		gomega.Expect(args.DryRun).To(gomega.BeTrue())
		gomega.Expect(args.SessionID).To(gomega.Equal("abc"))
	})

	ginkgo.It("parses --self and --sessions-dir", func() {
		args, _, ok := closeworker.ParseArgs(
			[]string{"--self", "--sessions-dir", "/tmp/reg", "abc"}, errOut)
		gomega.Expect(ok).To(gomega.BeTrue())
		gomega.Expect(args.Self).To(gomega.BeTrue())
		gomega.Expect(args.SessionsDir).To(gomega.Equal("/tmp/reg"))
		gomega.Expect(args.SessionID).To(gomega.Equal("abc"))
	})

	ginkgo.It("trims a padded id", func() {
		args, _, ok := closeworker.ParseArgs([]string{"  abc  "}, errOut)
		gomega.Expect(ok).To(gomega.BeTrue())
		gomega.Expect(args.SessionID).To(gomega.Equal("abc"))
	})

	// Usage is 2, not 1: a refusal is a verdict about a session, a usage error is
	// not a session at all.
	ginkgo.It("is a usage failure with no id", func() {
		_, code, ok := closeworker.ParseArgs(nil, errOut)
		gomega.Expect(ok).To(gomega.BeFalse())
		gomega.Expect(code).To(gomega.Equal(closeworker.UsageExitCode))
	})

	ginkgo.It("is a usage failure for a whitespace-only id", func() {
		_, code, ok := closeworker.ParseArgs([]string{"   "}, errOut)
		gomega.Expect(ok).To(gomega.BeFalse())
		gomega.Expect(code).To(gomega.Equal(closeworker.UsageExitCode))
	})

	ginkgo.It("is a usage failure when --sessions-dir has no value", func() {
		_, code, ok := closeworker.ParseArgs([]string{"--sessions-dir"}, errOut)
		gomega.Expect(ok).To(gomega.BeFalse())
		gomega.Expect(code).To(gomega.Equal(closeworker.UsageExitCode))
	})
})
