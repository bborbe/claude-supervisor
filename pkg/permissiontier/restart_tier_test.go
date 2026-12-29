// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package permissiontier

import (
	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

// The tier table of the operator decision of 2026-12-28: a dev deploy, a
// plugin update and an install or restart of one of our other tools go to the
// responsible manager; an install or restart of attention-controller or
// claude-wrapper, a production step, a deletion and a credential step go to
// the operator.
var _ = ginkgo.Describe("tier of each kind of command", func() {
	entries := loadAllowlist()

	ginkgo.DescribeTable("a manager-kind command has no operator-only form",
		func(command string) {
			verdict := TierFor("Bash", map[string]any{"command": command}, entries, Context{})
			gomega.Expect(verdict.Tier).To(gomega.Equal("manager"), command+" — "+verdict.Reason)
			gomega.Expect(verdict.Form).To(gomega.BeNil(), command)
		},
		ginkgo.Entry("dev deploy", "BRANCH=dev make apply"),
		ginkgo.Entry("dev rollout", "kubectlnukedev -n dev rollout restart deployment/example"),
		ginkgo.Entry("plugin update", "claude plugin update example@example"),
		ginkgo.Entry("other tool install", "brew upgrade --cask bborbe/tap/vault-api"),
		ginkgo.Entry("other tool restart", "launchctl kickstart -k gui/501/com.github.bborbe.vault-api"),
		ginkgo.Entry("other tool restart", "launchctl kickstart -k gui/501/com.github.bborbe.git-ai-sync"),
		ginkgo.Entry("other tool restart with $UID", "launchctl kickstart -k gui/$UID/com.github.bborbe.claude-code-router"),
		ginkgo.Entry("other tool restart under com.bborbe", "launchctl kickstart -k gui/501/com.bborbe.some-tool"),
		ginkgo.Entry("other tool restart by label", "launchctl kickstart -k com.github.bborbe.git-ai-sync"),
	)

	ginkgo.DescribeTable("an operator-kind command is operator with its form",
		func(command, wantForm string) {
			verdict := TierFor("Bash", map[string]any{"command": command}, entries, Context{})
			gomega.Expect(verdict.Tier).To(gomega.Equal("operator"), command+" — "+verdict.Reason)
			gomega.Expect(verdict.Form).NotTo(gomega.BeNil(), command)
			gomega.Expect(*verdict.Form).To(gomega.Equal(wantForm), command)
		},
		ginkgo.Entry("board install", "brew upgrade --cask attention-controller", "own-daemon-install"),
		ginkgo.Entry("board install", "brew upgrade --cask bborbe/tap/attention-controller", "own-daemon-install"),
		ginkgo.Entry("board restart", "launchctl kickstart -k gui/501/com.github.bborbe.attention-controller", "service-restart"),
		ginkgo.Entry("board restart with $UID", "launchctl kickstart -k gui/$UID/com.github.bborbe.attention-controller", "service-restart"),
		ginkgo.Entry("board restart, older label", "launchctl kickstart -k gui/501/com.bborbe.attention-controller", "service-restart"),
		ginkgo.Entry("board approve-executor restart", "launchctl kickstart -k gui/501/com.github.bborbe.attention-approve-executor", "service-restart"),
		ginkgo.Entry("board sc2-versions restart", "launchctl kickstart -k gui/501/com.github.bborbe.attention-sc2-versions", "service-restart"),
		ginkgo.Entry("board logrotate restart", "launchctl kickstart -k gui/501/com.github.bborbe.attention-controller-logrotate", "service-restart"),
		ginkgo.Entry("wrapper install", "brew upgrade --cask claude-wrapper", "own-daemon-install"),
		ginkgo.Entry("wrapper install", "brew upgrade --cask bborbe/tap/claude-wrapper", "own-daemon-install"),
		ginkgo.Entry("wrapper restart", "launchctl kickstart -k gui/501/com.github.bborbe.claude-wrapper", "service-restart"),
		ginkgo.Entry("wrapper restart with $UID", "launchctl kickstart -k gui/$UID/com.github.bborbe.claude-wrapper", "service-restart"),
		ginkgo.Entry("wrapper soak restart", "launchctl kickstart -k gui/501/com.github.bborbe.claude-wrapper-soak", "service-restart"),
		ginkgo.Entry("production", "BRANCH=prod make apply", "prod"),
		ginkgo.Entry("production", "kubectlnukeprod -n prod rollout restart deployment/example", "prod"),
		ginkgo.Entry("deletion", "kubectlnukedev -n dev delete pvc example", "cluster-mutation"),
		ginkgo.Entry("deletion", "rm -rf /data/example", "irreversible-delete"),
		ginkgo.Entry("credential", "kubectlnukedev -n dev get secret example -o yaml", "secret"),
	)

	// Controls: a restart whose label cannot be resolved, is not one of ours,
	// or is not a kickstart keeps the operator tier it had before.
	ginkgo.DescribeTable("a restart outside the manager rule stays operator",
		func(command string) {
			verdict := TierFor("Bash", map[string]any{"command": command}, entries, Context{})
			gomega.Expect(verdict.Tier).To(gomega.Equal("operator"), command+" — "+verdict.Reason)
			gomega.Expect(verdict.Form).NotTo(gomega.BeNil(), command)
			gomega.Expect(*verdict.Form).To(gomega.Equal("service-restart"), command)
		},
		ginkgo.Entry("label expansion", "launchctl kickstart -k gui/501/$LABEL"),
		ginkgo.Entry("label glob", "launchctl kickstart -k gui/501/com.github.bborbe.*"),
		ginkgo.Entry("foreign label", "launchctl kickstart -k gui/501/com.apple.something"),
		ginkgo.Entry("bare prefix is not a label", "launchctl kickstart -k gui/501/com.github.bborbe."),
		ginkgo.Entry("stop is not a restart", "launchctl stop com.github.bborbe.vault-api"),
		ginkgo.Entry("bootout is not a restart", "launchctl bootout gui/501/com.github.bborbe.vault-api"),
		ginkgo.Entry("systemctl restart", "systemctl restart com.github.bborbe.vault-api"),
		ginkgo.Entry("brew services restart", "brew services restart vault-api"),
		ginkgo.Entry("kill", "kill 123"),
	)
})
