// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package hook_test

import (
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/bborbe/claude-supervisor/pkg/hook"
)

var _ = Describe("UnboundedLoopGuard", func() {
	guard := hook.NewUnboundedLoopGuard()

	DescribeTable("denies a loop with no bound on its iteration count",
		func(command string, denied bool) {
			decision := guard.Evaluate(bashInput(command))
			Expect(decision.Deny).To(Equal(denied))
		},
		Entry("while true", "while true; do gh pr view 1; sleep 20; done", true),
		Entry("until the condition holds",
			`until [ -n "$done" ]; do gh pr checks 1; sleep 20; done`, true),
		Entry("a C-style for", "for ((;;)); do gh pr checks 1; done", true),
		Entry("a loop nested in an if",
			"if true; then while true; do ls; done; fi", true),
		Entry("a loop in the else branch",
			"if [ -f x ]; then ls; else while true; do ls; done; fi", true),
		Entry("a loop nested in a case arm",
			"case x in x) while true; do ls; done ;; esac", true),
		Entry("a loop in a function body",
			"f() { while true; do ls; done; }", true),
		Entry("a loop behind an and-list",
			"ls && while true; do ls; done", true),
		// The clause shapes with no loop in them. These are the panic cases: a field
		// the parser leaves unset is a TYPED nil, so a walker that does not nil-check
		// each node crashes the binary — and `hook || exit 2` turns that into a
		// machine-wide refusal.
		Entry("an if with no else", "if [ -f x ]; then ls; fi", false),
		Entry("an if with both branches", "if [ -f x ]; then ls; else ls; fi", false),
		Entry("a case with no loop", "case x in a) ls ;; esac", false),
		Entry("a function with no loop", "f() { ls; }", false),
		Entry("a block", "{ ls; }", false),
		Entry("a subshell", "( ls )", false),
		Entry("an and-list", "ls && echo x", false),
		Entry("a chain", "ls; echo done", false),
		Entry("a word-list for is bounded by its own list",
			"for f in a b; do echo $f; done", false),
		Entry("a command that only mentions the words",
			"echo 'while true'", false),
		Entry("a search that only quotes the pattern",
			"grep -n 'while true' file", false),
		Entry("an ordinary command", "ls -la", false),
		Entry("an empty command", "", false),
	)

	It("names the incident and the bounded replacement in the denial text", func() {
		decision := guard.Evaluate(bashInput("while true; do ls; done"))
		Expect(decision.Reason).To(ContainSubstring("2026-12-12"))
		Expect(decision.Reason).To(ContainSubstring("546% CPU"))
		Expect(decision.Reason).To(ContainSubstring("wait-bounded.sh"))
	})

	It("does not apply to a non-Bash tool", func() {
		Expect(guard.Applies(hook.Input{ToolName: "Read"})).To(BeFalse())
	})
})
