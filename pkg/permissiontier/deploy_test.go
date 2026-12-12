// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package permissiontier

import (
	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

// The expectations below were captured from `scripts/permission-tier.py`'s `_deploy` and
// `_trade`.
var _ = ginkgo.Describe("DeployForm", func() {
	ginkgo.It("treats an unstated environment as prod", func() {
		gomega.Expect(DeployForm(nil, []string{"make", "apply"})).To(gomega.Equal("prod"))
	})

	ginkgo.It("lets a dev branch through", func() {
		gomega.Expect(DeployForm(map[string]string{"BRANCH": "dev"}, []string{"make", "apply"})).
			To(gomega.BeEmpty())
		gomega.Expect(DeployForm(nil, []string{"make", "BRANCH=develop", "buca"})).
			To(gomega.BeEmpty())
	})

	ginkgo.It("leaves a non-shipping make target alone", func() {
		gomega.Expect(DeployForm(nil, []string{"make", "test"})).To(gomega.BeEmpty())
	})

	ginkgo.It("allows the one documented no-ask restart", func() {
		gomega.Expect(DeployForm(nil, []string{
			"launchctl", "kickstart", "-k", "gui/501/com.bborbe.attention-watcher"})).
			To(gomega.BeEmpty())
	})

	ginkgo.It("refuses any other service restart", func() {
		gomega.Expect(DeployForm(nil, []string{
			"launchctl", "kickstart", "-k", "gui/501/com.bborbe.attention-controller"})).
			To(gomega.Equal("service-restart"))
	})

	ginkgo.It("refuses privilege escalation", func() {
		gomega.Expect(DeployForm(nil, []string{"sudo", "ls"})).To(gomega.Equal("privilege"))
	})

	ginkgo.It("refuses a process kill, whose pattern can hit a sibling", func() {
		gomega.Expect(DeployForm(nil, []string{"kill", "123"})).To(gomega.Equal("service-restart"))
	})

	ginkgo.It("refuses an infra verb that changes a deployed system", func() {
		gomega.Expect(DeployForm(nil, []string{"helm", "upgrade", "x"})).To(gomega.Equal("prod"))
	})
})

var _ = ginkgo.Describe("TradeForm", func() {
	ginkgo.It("refuses a live trading action", func() {
		for _, argv := range [][]string{
			{"trade-create", "--x"},
			{"trading-api-write", "prod", "/x"},
		} {
			gomega.Expect(TradeForm(argv)).To(gomega.Equal("live-trade"), argv)
		}
	})

	ginkgo.It("leaves an ordinary command alone", func() {
		gomega.Expect(TradeForm([]string{"git", "push"})).To(gomega.BeEmpty())
	})
})
