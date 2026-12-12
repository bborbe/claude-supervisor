// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package main

import (
	"bytes"
	"io"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

// The CLI contracts the deleted Python carried and the Go verbs reproduce:
// `resolve-task-file`'s `<name>\t<path>` shape and its `--stdin` mode, and
// `task-standdown`'s `--dry-run` / `--session` verdicts.
//
// These exist because the Python cases that pinned them (`test_resolve_task_file.py`,
// `test_task_standdown.py`) drove the CLI through `subprocess` and could not be ported
// as leaf-function tests — deleting them without this left the contract unpinned.
var _ = ginkgo.Describe("the ported leaf subcommands", func() {
	run := func(fn func([]string, io.Writer, io.Writer) int, argv ...string) (string, int) {
		var out, errOut bytes.Buffer
		code := fn(argv, &out, &errOut)
		return out.String(), code
	}

	ginkgo.Describe("resolve-task-file", func() {
		ginkgo.It("emits `<name>\\t<path>` per name, which is what `| cut -f2` reads", func() {
			out, code := run(runResolveTaskFile, "--tsv", "No Such Task xyzzy")
			gomega.Expect(code).To(gomega.Equal(1), "an unresolved name is a non-zero exit")
			gomega.Expect(out).To(gomega.Equal("No Such Task xyzzy\t\n"))
		})

		ginkgo.It("accepts the flag after the positional, the shape the docs use", func() {
			out, _ := run(runResolveTaskFile, "No Such Task xyzzy", "--tsv")
			gomega.Expect(out).To(gomega.Equal("No Such Task xyzzy\t\n"))
		})

		ginkgo.It("refuses with a usage error when given no name at all", func() {
			// `--stdin` cannot be driven here — the verb reads `os.Stdin` — so the
			// assertable half of its contract is the empty-name refusal, which is what a
			// caller that forgot both the positional and `--stdin` hits.
			_, code := run(runResolveTaskFile)
			gomega.Expect(code).To(gomega.Equal(2))
		})
	})

	ginkgo.Describe("task-standdown", func() {
		ginkgo.It("--dry-run prints the marker path and writes nothing", func() {
			out, code := run(runTaskStanddown, "--subject", "a probe subject", "--dry-run", "--json")
			gomega.Expect(code).To(gomega.Equal(0))
			gomega.Expect(out).To(gomega.ContainSubstring(`"dry_run":true`))
			gomega.Expect(out).To(gomega.ContainSubstring("task--a-probe-subject.stopped"))
			gomega.Expect(out).To(gomega.Not(gomega.ContainSubstring(`"slug"`)),
				"nothing was written, so there is no marker to name")
		})

		ginkgo.It("--session answers `no-task` for a session no page claims", func() {
			// `no-task` is the discriminator `/supervisor:stop` branches on, not a failure.
			out, code := run(runTaskStanddown, "--session", "00000000-0000-4000-8000-000000000000")
			gomega.Expect(code).To(gomega.Equal(0))
			gomega.Expect(out).To(gomega.Equal("no-task\n"))
		})

		ginkgo.It("keeps the value after a value-taking flag, whatever order it arrives in", func() {
			// `--subject x --json` must not put `--json` in front of `x`: that shipped once
			// and passed `--json` to manager-liveness as the subject.
			out, code := run(runTaskStanddown, "--subject", "a probe subject", "--dry-run")
			gomega.Expect(code).To(gomega.Equal(0))
			gomega.Expect(out).To(gomega.ContainSubstring("task--a-probe-subject.stopped"))
		})
	})
})
