// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package main

import (
	"time"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"

	"github.com/bborbe/claude-supervisor/pkg"
	"github.com/bborbe/claude-supervisor/pkg/sweepgate"
)

// ⚠️ The defect this file guards: consolidating two daemons onto -family kept
// the primary's -sweep-gate-vault and dropped the second one, so the seibert
// gate did not exist at all. Every seibert-brogrammers arm logged
// `armed in vault seibert-brogrammers` and its goal manager never got a tick —
// and a tick is the loop's only wake source. Measured 2026-12-07 in the live
// wrapper log: `withheld=2` on every pass, one of them the Drop Zone goal.
//
// The fixture asserts one gate per family, each bound to its own vault and its
// own session_project_dir, because a gate bound to one vault withholds every
// other vault's arms.

var _ = ginkgo.Describe("gateConfigsFromVaults", func() {
	vaults := []pkg.Vault{
		{Name: "private-personal", Path: "/vaults/private-personal"},
		{
			Name:              "seibert-brogrammers",
			Path:              "/vaults/seibert-brogrammers",
			SessionProjectDir: "/vaults/seibert-personal",
		},
	}
	base := sweepgate.Config{
		Vault:    "/vaults/private-personal",
		Subjects: []string{"Deploy"},
		Interval: sweepgate.DefaultInterval,
		// The arm-marker store is machine-global; the assertion below checks no
		// family overrides it with its own sessions root.
		StateDir: "/state/sweep-gate",
	}

	ginkgo.It("yields the single global config when the daemon serves one family", func() {
		configs := gateConfigsFromVaults(base, []pkg.FamilyConfig{
			{Vault: pkg.DaemonVault{Name: "private-personal"}},
		}, vaults)

		gomega.Expect(configs).To(gomega.HaveLen(1))
		gomega.Expect(configs[0].Vault).To(gomega.Equal("/vaults/private-personal"))
	})

	ginkgo.It("yields one gate per family, each on its own vault and project dir", func() {
		configs := gateConfigsFromVaults(base, []pkg.FamilyConfig{
			{Vault: pkg.DaemonVault{Name: "private-personal"}},
			{
				Vault:    pkg.DaemonVault{Name: "seibert-brogrammers"},
				Topics:   []string{"Replace Nginx Ingress"},
				Interval: 15 * time.Minute,
			},
		}, vaults)

		gomega.Expect(configs).To(gomega.HaveLen(2))
		gomega.Expect(configs[1].Vault).To(gomega.Equal("/vaults/seibert-brogrammers"))
		gomega.Expect(configs[1].SessionProjectDir).To(gomega.Equal("/vaults/seibert-personal"))
		gomega.Expect(configs[1].Subjects).To(gomega.Equal([]string{"Replace Nginx Ingress"}))
		gomega.Expect(configs[1].Interval).To(gomega.Equal(15 * time.Minute))
		// The arm-marker store is machine-global: both gates must read the whole
		// store so each can withhold the other's arms by vault.
		gomega.Expect(configs[1].StateDir).To(gomega.Equal(configs[0].StateDir))
		// ...but the per-subject files are NOT shared: they are keyed by slug
		// alone, so a shared root lets two families ticking the same slug overwrite
		// each other's digest — and a digest that flips fires the manager wake on
		// every pass.
		gomega.Expect(configs[0].OutputDir).NotTo(gomega.Equal(configs[1].OutputDir))
		gomega.Expect(configs[1].OutputDir).To(gomega.HavePrefix("/state/sweep-gate/vaults/"))
	})

	ginkgo.It("leaves the project dir empty for a vault that configures none", func() {
		configs := gateConfigsFromVaults(base, []pkg.FamilyConfig{
			{Vault: pkg.DaemonVault{Name: "private-personal"}},
			{Vault: pkg.DaemonVault{Name: "seibert-brogrammers"}},
		}, []pkg.Vault{
			{Name: "private-personal", Path: "/vaults/private-personal"},
			{Name: "seibert-brogrammers", Path: "/vaults/seibert-brogrammers"},
		})

		gomega.Expect(configs).To(gomega.HaveLen(2))
		gomega.Expect(configs[0].SessionProjectDir).To(gomega.BeEmpty())
		gomega.Expect(configs[1].SessionProjectDir).To(gomega.BeEmpty())
	})

	ginkgo.It("falls back to the family's own path when the vault is not configured", func() {
		configs := gateConfigsFromVaults(base, []pkg.FamilyConfig{
			{Vault: pkg.DaemonVault{Name: "private-personal"}},
			{Vault: pkg.DaemonVault{Name: "unknown-vault", Path: "/vaults/unknown"}},
		}, vaults)

		gomega.Expect(configs).To(gomega.HaveLen(2))
		gomega.Expect(configs[1].Vault).To(gomega.Equal("/vaults/unknown"))
		gomega.Expect(configs[1].SessionProjectDir).To(gomega.BeEmpty())
	})
})
