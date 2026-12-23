// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"context"
	"os"
	"path/filepath"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

type noSessionPageLister struct {
	rows map[string][]VaultAPIRow
}

func (l noSessionPageLister) ListAll(_ context.Context, kind string) ([]VaultAPIRow, error) {
	return l.rows[kind], nil
}

var _ = ginkgo.Describe("PageRecordsNoSession", func() {
	var (
		ctx   context.Context
		vault string
	)

	ginkgo.BeforeEach(func() {
		ctx = context.Background()
		vault = ginkgo.GinkgoT().TempDir()
		gomega.Expect(os.MkdirAll(filepath.Join(vault, "24 Goals"), 0o750)).To(gomega.Succeed())
		gomega.Expect(os.WriteFile(
			filepath.Join(vault, "24 Goals", "Goal One.md"), []byte("---\n---\n"), 0o600,
		)).To(gomega.Succeed())
	})

	probesWithGoalRow := func(sessionID string) OwnershipProbes {
		return OwnershipProbes{
			PageLister: noSessionPageLister{rows: map[string][]VaultAPIRow{
				"goal": {{
					Vault:     filepath.Base(vault),
					Path:      "24 Goals/Goal One.md",
					SessionID: sessionID,
				}},
			}},
		}
	}

	ginkgo.It("is true for a page whose vault-api row records no session", func() {
		gomega.Expect(PageRecordsNoSession(
			ctx, probesWithGoalRow(""), vault, "Goal One", "goal", "",
		)).To(gomega.BeTrue())
	})

	ginkgo.It("is false for a page whose row records a session", func() {
		gomega.Expect(PageRecordsNoSession(
			ctx, probesWithGoalRow("goal-mgr"), vault, "Goal One", "goal", "",
		)).To(gomega.BeFalse())
	})

	ginkgo.It("is false for a page with no vault-api row", func() {
		probes := OwnershipProbes{
			PageLister: noSessionPageLister{rows: map[string][]VaultAPIRow{}},
		}
		gomega.Expect(PageRecordsNoSession(
			ctx, probes, vault, "Goal One", "goal", "",
		)).To(gomega.BeFalse())
	})

	ginkgo.It("is false for a page missing from disk", func() {
		gomega.Expect(PageRecordsNoSession(
			ctx, probesWithGoalRow(""), vault, "Goal Missing", "goal", "",
		)).To(gomega.BeFalse())
	})
})
