// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"context"
	"time"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

// consolidatedDaemonFixtureSuite runs the real family configuration over a mixed
// row set, the way the consolidated daemon will.
//
// The values mirror the two production launchd jobs: a private family on the
// default state dir and 2-minute cadence, and a seibert family on the
// brogrammers state dir, one topic and the default cadence. Asserting on
// BuildFamilyConfigs' output rather than on a hand-built DaemonVault is the
// point: the fixture proves what the deployed flags produce, not what a test
// believes they should.
var _ = ginkgo.Describe("consolidated daemon family fixture", func() {
	var ctx context.Context

	ginkgo.BeforeEach(func() {
		ctx = context.Background()
	})

	mixedRows := func() []string {
		return []string{
			"private-personal",
			"private-trading",
			"seibert-brogrammers",
			"seibert-personal",
		}
	}

	ginkgo.It("classifies every row under its own family and reports none foreign", func() {
		families, err := BuildFamilyConfigs(
			ctx,
			[]string{
				"vault=private-personal,interval=2m",
				"vault=seibert-brogrammers,state-dir=/tmp/claude-wrapper-brogrammers/sessions," +
					"topics=Replace Nginx Ingress – Migrate to Gateway API + Google LBs",
			},
			"", "", "/tmp/claude-wrapper/sessions", 15*time.Minute, nil, true,
		)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(families).To(gomega.HaveLen(2))

		owned := map[string][]string{
			"private": {"private-personal", "private-trading"},
			"seibert": {"seibert-brogrammers", "seibert-personal"},
		}
		for _, family := range families {
			name := family.Vault.Family()
			for _, row := range mixedRows() {
				err := RefuseForeignVault(ctx, family.Vault, row, "")
				if contains(owned[name], row) {
					gomega.Expect(err).NotTo(gomega.HaveOccurred(),
						"family %q must admit its own row %q", name, row)
					continue
				}
				gomega.Expect(err).To(gomega.HaveOccurred(),
					"family %q must refuse foreign row %q", name, row)
			}
		}
	})

	ginkgo.It("keeps a single-family daemon refusing a foreign row", func() {
		families, err := BuildFamilyConfigs(
			ctx, nil, "private-personal", "", "/tmp/claude-wrapper/sessions",
			2*time.Minute, nil, true,
		)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(families).To(gomega.HaveLen(1))

		gomega.Expect(RefuseForeignVault(
			ctx, families[0].Vault, "seibert-brogrammers", "",
		)).To(gomega.HaveOccurred())
		gomega.Expect(RefuseForeignVault(
			ctx, families[0].Vault, "private-trading", "",
		)).NotTo(gomega.HaveOccurred())
	})
})

func contains(values []string, target string) bool {
	for _, value := range values {
		if value == target {
			return true
		}
	}
	return false
}
