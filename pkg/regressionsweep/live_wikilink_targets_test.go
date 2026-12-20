// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package regressionsweep_test

import (
	"context"
	"os"
	"sort"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/bborbe/claude-supervisor/pkg"
)

// The live probe reads the VaultAPIPage.WikilinkTargets of the task page
// "VaultAPIPage WikilinkTargets Reads Untyped Frontmatter, Leaving Capstone
// Probe 1 at One" from the live vault-api and asserts the exact target list.
// It is skipped unless CLAUDE_SUPERVISOR_LIVE=1 so ordinary test runs never
// depend on a running vault-api.
var _ = Describe("TestLiveWikilinkTargets", func() {
	It("resolves the task page's frontmatter wikilink targets from the live vault-api", func() {
		if os.Getenv("CLAUDE_SUPERVISOR_LIVE") != "1" {
			Skip("set CLAUDE_SUPERVISOR_LIVE=1 to run against the live vault-api")
		}
		ctx := context.Background()
		client := pkg.VaultAPIClientFromEnv(pkg.DefaultVaultAPIURL)
		rows, err := client.ListFields(ctx, "task", []string{"id", "path"})
		Expect(err).To(BeNil())
		const pagePath = "25 Tasks/VaultAPIPage WikilinkTargets Reads Untyped Frontmatter, Leaving Capstone Probe 1 at One.md"
		id := ""
		for _, row := range rows {
			if row.Path == pagePath {
				id = row.ID
				break
			}
		}
		Expect(id).NotTo(BeEmpty(), "no task row with path %q", pagePath)
		page, err := client.Page(ctx, "task", id, "private-personal")
		Expect(err).To(BeNil())
		got := append([]string(nil), page.WikilinkTargets()...)
		sort.Strings(got)
		want := []string{
			"Fleet Services Have One Owner Each",
			"attention-controller and claude-wrapper Share No Files and Read the Vault Only Through vault-api",
		}
		sort.Strings(want)
		GinkgoWriter.Printf("WikilinkTargets=%q\n", got)
		Expect(got).To(Equal(want))
	})
})
