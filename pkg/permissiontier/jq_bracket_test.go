// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package permissiontier

import (
	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

// A quoted `[` … `]` is literal to the shell, so a bracketed jq filter is not a shell glob.
// Regression for the false `operator` / `secret` verdict on every jq array query.
var _ = ginkgo.Describe("jq bracket arguments", func() {
	classify := func(cmd string) Verdict {
		return TierFor("Bash", map[string]any{"command": cmd}, loadAllowlist(), Context{})
	}

	ginkgo.It("grades a quoted bracketed jq filter below operator", func() {
		for _, cmd := range []string{
			`jq -c '.a[]' f.json`,
			`jq -c '.a[0]' f.json`,
			`jq -r '.items | .[]' f.json`,
			`cat f.json | jq '.[]'`,
			`jq '.a' 'b[1].json'`,
			`jq '.["a"]' f.json`,
			`jq '.x | map(.)[]' f.json`,
		} {
			got := classify(cmd)
			gomega.Expect(got.Tier).NotTo(gomega.Equal("operator"), cmd)
		}
	})

	ginkgo.It("keeps a bracketed jq filter on a secret path operator / secret", func() {
		for _, cmd := range []string{
			`jq '.a[]' ~/.netrc`,
			`jq '.a' ~/.netrc`,
		} {
			got := classify(cmd)
			gomega.Expect(got.Tier).To(gomega.Equal("operator"), cmd)
			gomega.Expect(got.Form).NotTo(gomega.BeNil(), cmd)
			gomega.Expect(*got.Form).To(gomega.Equal("secret"), cmd)
		}
	})

	ginkgo.It("keeps an unquoted bracket filter a glob", func() {
		// Unquoted, the shell expands `.a[]` in the cwd — fail closed.
		got := classify(`jq .a[] f.json`)
		gomega.Expect(got.Tier).To(gomega.Equal("operator"))
		gomega.Expect(got.Form).NotTo(gomega.BeNil())
		gomega.Expect(*got.Form).To(gomega.Equal("secret"))
	})

	ginkgo.It("leaves the shell test and the secret globs unchanged", func() {
		gomega.Expect(classify(`[ -f x ]`).Tier).To(gomega.Equal("manager"))
		for _, cmd := range []string{`cat ~/.netr?`, `echo x > ~/.netr?`, `grep "*" file`} {
			got := classify(cmd)
			gomega.Expect(got.Tier).To(gomega.Equal("operator"), cmd)
			gomega.Expect(got.Form).NotTo(gomega.BeNil(), cmd)
			gomega.Expect(*got.Form).To(gomega.Equal("secret"), cmd)
		}
	})

	ginkgo.It("keeps a bracket inside a command substitution a glob", func() {
		// Inside "$(…)" the quoting context resets: the body is a fresh shell command, so an
		// unquoted bracket there is still a glob. Masking it was a fail-open (2027-01-02).
		for _, cmd := range []string{
			`cat "$(echo .[a-z]etrc)"`,
			`cd ~; cat "$(echo .[a-z]etrc)"`,
			"cat \"`echo .[a-z]etrc`\"",
		} {
			got := classify(cmd)
			gomega.Expect(got.Tier).To(gomega.Equal("operator"), cmd)
			gomega.Expect(got.Form).NotTo(gomega.BeNil(), cmd)
			gomega.Expect(*got.Form).To(gomega.Equal("secret"), cmd)
		}
	})

	ginkgo.It("keeps a bracket in a loop-resolved wrapper suffix a glob", func() {
		// The loop body is re-quoted by shlexJoin; the glob view must stay unmasked there, or
		// the wrapper suffix reads a masked view and drops to manager (fail-open, 2027-01-02).
		got := classify(`for c in find; do $c . -name x -exec cat .[a-z]etrc \; ; done`)
		gomega.Expect(got.Tier).To(gomega.Equal("operator"))
		gomega.Expect(got.Form).NotTo(gomega.BeNil())
		gomega.Expect(*got.Form).To(gomega.Equal("secret"))
	})

	ginkgo.It("keeps the unquoted bracket glob after a $$( literal", func() {
		// `"$$("` is `$$` plus a literal `(` — not a substitution opener — so the bracket that
		// follows the closing quote is unquoted and must stay a glob. Pinned because a review
		// claimed this shape lowered to manager; it classifies operator / secret.
		for _, cmd := range []string{
			`cat "$$(".[a-z]etrc")"`,
			`cat "$$(echo .[a-z]etrc)"`,
		} {
			got := classify(cmd)
			gomega.Expect(got.Tier).To(gomega.Equal("operator"), cmd)
			gomega.Expect(got.Form).NotTo(gomega.BeNil(), cmd)
			gomega.Expect(*got.Form).To(gomega.Equal("secret"), cmd)
		}
	})
})
