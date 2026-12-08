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

var _ = ginkgo.Describe("family config", func() {
	var ctx context.Context

	ginkgo.BeforeEach(func() {
		ctx = context.Background()
	})

	ginkgo.Describe("BuildFamilyConfigs", func() {
		base := func() []FamilyConfig {
			configs, err := BuildFamilyConfigs(
				ctx, nil, "private-personal", "/vaults/private-personal",
				"/state/private", 2*time.Minute, []string{"T1", "T2"}, true,
			)
			gomega.Expect(err).NotTo(gomega.HaveOccurred())
			return configs
		}

		ginkgo.It("returns the single global family when no -family is given", func() {
			configs := base()
			gomega.Expect(configs).To(gomega.HaveLen(1))
			gomega.Expect(configs[0].Vault.Name).To(gomega.Equal("private-personal"))
			gomega.Expect(configs[0].StateDir).To(gomega.Equal("/state/private"))
			gomega.Expect(configs[0].Interval).To(gomega.Equal(2 * time.Minute))
			gomega.Expect(configs[0].Topics).To(gomega.Equal([]string{"T1", "T2"}))
			gomega.Expect(configs[0].FleetPusher).To(gomega.BeTrue())
		})

		ginkgo.It("inherits every omitted field from the global flags", func() {
			configs, err := BuildFamilyConfigs(
				ctx,
				[]string{"vault=seibert-brogrammers,state-dir=/state/seibert,interval=15m,fleet-pusher=false"},
				"private-personal", "/vaults/private-personal",
				"/state/private", 2*time.Minute, []string{"T1"}, true,
			)
			gomega.Expect(err).NotTo(gomega.HaveOccurred())
			gomega.Expect(configs).To(gomega.HaveLen(1))
			gomega.Expect(configs[0].Vault.Name).To(gomega.Equal("seibert-brogrammers"))
			gomega.Expect(configs[0].StateDir).To(gomega.Equal("/state/seibert"))
			gomega.Expect(configs[0].Interval).To(gomega.Equal(15 * time.Minute))
			gomega.Expect(configs[0].FleetPusher).To(gomega.BeFalse())
			// Topics were omitted, so the family keeps the global list.
			gomega.Expect(configs[0].Topics).To(gomega.Equal([]string{"T1"}))
		})

		ginkgo.It("keeps one config per -family value, in order", func() {
			configs, err := BuildFamilyConfigs(
				ctx,
				[]string{"vault=private-personal", "vault=seibert-brogrammers,interval=15m"},
				"", "", "/state", time.Minute, nil, false,
			)
			gomega.Expect(err).NotTo(gomega.HaveOccurred())
			gomega.Expect(configs).To(gomega.HaveLen(2))
			gomega.Expect(configs[0].Vault.Name).To(gomega.Equal("private-personal"))
			gomega.Expect(configs[1].Vault.Name).To(gomega.Equal("seibert-brogrammers"))
			gomega.Expect(configs[1].Interval).To(gomega.Equal(15 * time.Minute))
		})
	})

	ginkgo.Describe("ParseFamilyConfig", func() {
		ginkgo.It("splits topics on semicolons, dropping blanks", func() {
			config, err := ParseFamilyConfig(ctx, "vault=v,topics=A;B;;C")
			gomega.Expect(err).NotTo(gomega.HaveOccurred())
			gomega.Expect(config.Topics).To(gomega.Equal([]string{"A", "B", "C"}))
		})

		ginkgo.It("refuses an unknown key rather than defaulting it", func() {
			_, err := ParseFamilyConfig(ctx, "vault=v,intervalx=2m")
			gomega.Expect(err).To(gomega.HaveOccurred())
			gomega.Expect(err.Error()).To(gomega.ContainSubstring("intervalx"))
		})

		ginkgo.It("refuses an unparseable interval", func() {
			_, err := ParseFamilyConfig(ctx, "vault=v,interval=soon")
			gomega.Expect(err).To(gomega.HaveOccurred())
		})

		ginkgo.It("refuses a pair that is not key=value", func() {
			_, err := ParseFamilyConfig(ctx, "vault=v,oops")
			gomega.Expect(err).To(gomega.HaveOccurred())
		})
	})
})

var _ = ginkgo.Describe("FamilySessionRoots", func() {
	ginkgo.It("maps each family with a state dir to that dir", func() {
		roots := FamilySessionRoots([]FamilyConfig{
			{Vault: DaemonVault{Name: "private-personal"}, StateDir: "/state/private"},
			{Vault: DaemonVault{Name: "seibert-brogrammers"}, StateDir: "/state/seibert"},
		})
		gomega.Expect(roots).To(gomega.Equal(map[string]string{
			"private": "/state/private",
			"seibert": "/state/seibert",
		}))
	})

	ginkgo.It("leaves out a family with no state dir", func() {
		roots := FamilySessionRoots([]FamilyConfig{
			{Vault: DaemonVault{Name: "private-personal"}},
		})
		gomega.Expect(roots).To(gomega.BeEmpty())
	})
})

var _ = ginkgo.Describe("family fleet-pusher inheritance", func() {
	ginkgo.It("keeps the global pusher value when a family omits it", func() {
		families, err := BuildFamilyConfigs(
			context.Background(),
			[]string{"vault=seibert-brogrammers"},
			"private-personal", "", "", time.Minute, nil, true,
		)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(families[0].FleetPusher).To(gomega.BeTrue())
	})

	ginkgo.It("honours an explicit fleet-pusher=false", func() {
		families, err := BuildFamilyConfigs(
			context.Background(),
			[]string{"vault=seibert-brogrammers,fleet-pusher=false"},
			"private-personal", "", "", time.Minute, nil, true,
		)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(families[0].FleetPusher).To(gomega.BeFalse())
	})
})

var _ = ginkgo.Describe("BuildFamilyConfigs family set", func() {
	ctx := context.Background()

	ginkgo.It("refuses two families sharing a prefix", func() {
		_, err := BuildFamilyConfigs(ctx, []string{
			"vault=private-personal", "vault=private-trading",
		}, "", "", "", time.Minute, nil, true)
		gomega.Expect(err).To(gomega.HaveOccurred())
		gomega.Expect(err.Error()).To(gomega.ContainSubstring("share the family"))
	})

	ginkgo.It("derives one family per vault from a comma-separated -vault", func() {
		families, err := BuildFamilyConfigs(
			ctx, nil, "private-personal,seibert-brogrammers", "/vaults/private",
			"", time.Minute, nil, true,
		)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(families).To(gomega.HaveLen(2))
		gomega.Expect(families[0].Vault.Name).To(gomega.Equal("private-personal"))
		gomega.Expect(families[0].Vault.Path).To(gomega.Equal("/vaults/private"))
		gomega.Expect(families[1].Vault.Name).To(gomega.Equal("seibert-brogrammers"))
		gomega.Expect(families[1].Vault.Path).To(gomega.BeEmpty())
	})

	ginkgo.It("keeps one config for a single -vault", func() {
		families, err := BuildFamilyConfigs(
			ctx, nil, "private-personal", "/vaults/private", "", time.Minute, nil, true,
		)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(families).To(gomega.HaveLen(1))
	})
})
