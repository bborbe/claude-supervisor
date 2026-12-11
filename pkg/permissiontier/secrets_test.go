// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package permissiontier

import (
	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

// The expectations below were captured from `scripts/permission-tier.py`'s `_secret_cmd`.
var _ = ginkgo.Describe("SecretCmdForm", func() {
	ginkgo.It("refuses a program whose whole job is to print a credential", func() {
		for _, argv := range [][]string{{"op", "read", "x"}, {"vault", "read", "x"}, {"printenv"}} {
			gomega.Expect(SecretCmdForm(argv)).To(gomega.Equal("secret"), argv)
		}
	})

	ginkgo.It("refuses an env dump with no command operand", func() {
		// Options are not a command: `env -i` and `env FOO=1` both print the environment.
		for _, argv := range [][]string{{"env"}, {"env", "-i"}, {"env", "FOO=1"}} {
			gomega.Expect(SecretCmdForm(argv)).To(gomega.Equal("secret"), argv)
		}
	})

	ginkgo.It("leaves env alone when a real command follows", func() {
		gomega.Expect(SecretCmdForm([]string{"env", "FOO=1", "git", "push"})).To(gomega.BeEmpty())
	})

	ginkgo.It("refuses the security subcommands that dump a keychain item", func() {
		gomega.Expect(SecretCmdForm([]string{"security", "find-generic-password"})).
			To(gomega.Equal("secret"))
		gomega.Expect(SecretCmdForm([]string{"security", "list-keychains"})).To(gomega.BeEmpty())
	})

	ginkgo.It("leaves an ordinary command alone", func() {
		gomega.Expect(SecretCmdForm([]string{"git", "push"})).To(gomega.BeEmpty())
	})
})
