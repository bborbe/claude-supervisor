// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package permissiontier

import (
	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

// The expectations below were captured from `scripts/permission-tier.py` before this port.
var _ = ginkgo.Describe("GlobHitsSecret", func() {
	ginkgo.It("sees a glob that could expand to a credential file", func() {
		for _, glob := range []string{"~/.netr?", "~/.ss*/id_*"} {
			gomega.Expect(GlobHitsSecret(glob)).To(gomega.BeTrue(), glob)
		}
	})

	ginkgo.It("does not treat a catch-all glob as a secret", func() {
		// `*` and `*.json` match everything, so a short prefix is not evidence of anything.
		for _, glob := range []string{"*", "*.json", "~/.netrc", "README.md"} {
			gomega.Expect(GlobHitsSecret(glob)).To(gomega.BeFalse(), glob)
		}
	})
})

var _ = ginkgo.Describe("SecretForm", func() {
	ginkgo.It("refuses a read aimed at a credential path, whatever the command", func() {
		// A `cat`/`head`/`ls` allowlist entry must never be the tier of a read aimed at one.
		for _, argv := range [][]string{
			{"cat", "~/.claude/.credentials.json"},
			{"head", "~/.teamvault.json"},
			{"ls", "~/Library/Keychains"},
		} {
			gomega.Expect(SecretForm(argv)).To(gomega.Equal("secret"), argv)
		}
	})

	ginkgo.It("leaves an ordinary read alone", func() {
		gomega.Expect(SecretForm([]string{"cat", "README.md"})).To(gomega.BeEmpty())
	})
})

var _ = ginkgo.Describe("ProdForm", func() {
	ginkgo.It("refuses a prod cluster wrapper", func() {
		gomega.Expect(ProdForm(nil, []string{"kubectlprod", "get", "pods"})).To(gomega.Equal("prod"))
	})

	ginkgo.It("refuses a prod BRANCH in the environment", func() {
		gomega.Expect(ProdForm(map[string]string{"BRANCH": "prod"}, []string{"make", "apply"})).
			To(gomega.Equal("prod"))
	})

	ginkgo.It("refuses a *-prod path in an argument", func() {
		gomega.Expect(ProdForm(nil, []string{"cd", "../svc-prod"})).To(gomega.Equal("prod"))
	})

	ginkgo.It("leaves an ordinary cluster read alone", func() {
		gomega.Expect(ProdForm(nil, []string{"kubectl", "get", "pods"})).To(gomega.BeEmpty())
	})
})
