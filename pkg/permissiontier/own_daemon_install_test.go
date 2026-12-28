// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package permissiontier

import (
	"strings"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

// The operator-only form for installing or upgrading one of our own daemons
// through Homebrew. The card that exposed the gap was an approve-run card for
// `brew upgrade --cask attention-controller`: the classifier rated it `manager`
// while gate-answer-check refused it to every manager, so the store sent it to
// the producer's goal manager and it climbed goal -> topic -> fleet -> operator.
var _ = ginkgo.Describe("own-daemon-install", func() {
	entries := loadAllowlist()

	ginkgo.DescribeTable("an install or upgrade of one of our own daemons is operator-only",
		func(command string) {
			gomega.Expect(DeployForm(nil, strings.Fields(command))).
				To(gomega.Equal("own-daemon-install"), command)

			verdict := TierFor("Bash", map[string]any{"command": command}, entries, Context{})
			gomega.Expect(verdict.Tier).To(gomega.Equal("operator"), command)
			gomega.Expect(verdict.Form).NotTo(gomega.BeNil(), command)
			gomega.Expect(*verdict.Form).To(gomega.Equal("own-daemon-install"), command)
		},
		ginkgo.Entry("upgrade attention-controller", "brew upgrade --cask attention-controller"),
		ginkgo.Entry("upgrade claude-wrapper", "brew upgrade --cask claude-wrapper"),
		ginkgo.Entry("install attention-controller", "brew install --cask attention-controller"),
		ginkgo.Entry("reinstall claude-wrapper", "brew reinstall --cask claude-wrapper"),
		ginkgo.Entry("upgrade both casks", "brew upgrade --cask attention-controller claude-wrapper"),
		ginkgo.Entry("cask flag equals form", "brew upgrade --cask=attention-controller"),
		ginkgo.Entry("bare operand without --cask", "brew upgrade claude-wrapper"),
	)

	// SC2 controls: a read-only Homebrew command, a Homebrew install that names
	// nothing of ours, and a harmless read-only command keep the tier they had
	// before the form existed. The form must not widen the operator's board.
	ginkgo.DescribeTable("the control commands keep the tier they have today",
		func(command, wantTier string) {
			gomega.Expect(DeployForm(nil, strings.Fields(command))).To(gomega.BeEmpty(), command)

			verdict := TierFor("Bash", map[string]any{"command": command}, entries, Context{})
			gomega.Expect(verdict.Tier).To(gomega.Equal(wantTier), command)
			gomega.Expect(verdict.Form).To(gomega.BeNil(), command)
		},
		ginkgo.Entry("brew info names our cask but only reads", "brew info attention-controller", "manager"),
		ginkgo.Entry("brew list names our cask but only reads", "brew list --cask attention-controller", "manager"),
		ginkgo.Entry("brew install of another cask", "brew install --cask firefox", "manager"),
		ginkgo.Entry("brew upgrade of another cask", "brew upgrade --cask firefox", "manager"),
		ginkgo.Entry("brew upgrade of another cask without --cask", "brew upgrade firefox", "manager"),
		ginkgo.Entry("a lookalike cask name", "brew install --cask attention-controller-fork", "manager"),
		ginkgo.Entry("leading global flag on info", "brew --verbose info attention-controller", "manager"),
		ginkgo.Entry("leading global flag on another cask", "brew --verbose install --cask firefox", "manager"),
		ginkgo.Entry("harmless read-only command", "ls -la", "allowlist"),
	)

	ginkgo.DescribeTable("a tap-qualified name, an expansion operand or a leading global flag still reaches the operator",
		func(command, wantForm string) {
			verdict := TierFor("Bash", map[string]any{"command": command}, entries, Context{})
			gomega.Expect(verdict.Tier).To(gomega.Equal("operator"), command)
			if wantForm != "" {
				gomega.Expect(verdict.Form).NotTo(gomega.BeNil(), command)
				gomega.Expect(*verdict.Form).To(gomega.Equal(wantForm), command)
			}
		},
		ginkgo.Entry("tap-qualified claude-wrapper", "brew upgrade --cask bborbe/tap/claude-wrapper", "own-daemon-install"),
		ginkgo.Entry("tap-qualified attention-controller", "brew install --cask bborbe/tap/attention-controller", "own-daemon-install"),
		ginkgo.Entry("tap-qualified in --cask=", "brew upgrade --cask=bborbe/tap/claude-wrapper", "own-daemon-install"),
		ginkgo.Entry("leading global flag before upgrade", "brew --verbose upgrade --cask attention-controller", "own-daemon-install"),
		ginkgo.Entry("leading global flag before install", "brew --debug install --cask claude-wrapper", "own-daemon-install"),
		ginkgo.Entry("operand-less brew upgrade", "brew upgrade", "own-daemon-install"),
		ginkgo.Entry("operand-less brew upgrade --cask", "brew upgrade --cask", "own-daemon-install"),
		ginkgo.Entry("operand-less brew upgrade --cask with flag", "brew upgrade --cask --greedy", "own-daemon-install"),
		ginkgo.Entry("leading global flag on operand-less upgrade", "brew --verbose upgrade", "own-daemon-install"),
		ginkgo.Entry("expansion operand", "brew upgrade --cask $CASK", ""),
		ginkgo.Entry("nested substitution operand", "brew upgrade --cask $(echo claude-wrapper)", ""),
	)

	ginkgo.It("keeps brew services restart at service-restart", func() {
		gomega.Expect(DeployForm(nil, []string{"brew", "services", "restart", "attention-controller"})).
			To(gomega.Equal("service-restart"))
	})
})
