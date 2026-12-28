// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package sweepgate

import (
	"context"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

var declaredPrivatePersonalBuckets = map[string]bool{
	"progressing":                 true,
	"stuck":                       true,
	"waiting-on-human":            true,
	"waiting-approval":            true,
	"parked-on-unregistered-gate": true,
	"waiting-external":            true,
	"waiting-declared":            true,
	"done":                        true,
	"ready-to-start":              true,
	"blocked-upstream":            true,
	"close-me":                    true,
	"orphaned":                    true,
	"hold":                        true,
	"backlog":                     true,
	"👤 YOURS":                     true,
}

var _ = ginkgo.Describe("the runbook bucket vocabulary", func() {
	ginkgo.DescribeTable("maps every classifier bucket key to its runbook name",
		func(key, want string) {
			got, ok := RunbookBucketName(key)
			gomega.Expect(ok).To(gomega.BeTrue(), key)
			gomega.Expect(got).To(gomega.Equal(want), key)
		},
		ginkgo.Entry("progressing", "progressing", "progressing"),
		ginkgo.Entry("waiting", "waiting", "waiting-on-human"),
		ginkgo.Entry("approval", "approval", "waiting-approval"),
		ginkgo.Entry("unregistered", "unregistered", "parked-on-unregistered-gate"),
		ginkgo.Entry("external", "external", "waiting-external"),
		ginkgo.Entry("declared", "declared", "waiting-declared"),
		ginkgo.Entry("hold", "hold", "hold"),
		ginkgo.Entry("problem", "problem", "stuck"),
		ginkgo.Entry("orphaned", "orphaned", "orphaned"),
		ginkgo.Entry("ready", "ready", "ready-to-start"),
		ginkgo.Entry("yours", "yours", "👤 YOURS"),
		ginkgo.Entry("done", "done", "done"),
		ginkgo.Entry("backlog", "backlog", "backlog"),
		ginkgo.Entry("upstream", "upstream", "blocked-upstream"),
	)

	ginkgo.It("refuses to map a classifier key with no runbook name", func() {
		_, ok := RunbookBucketName("other")
		gomega.Expect(ok).To(gomega.BeFalse())
	})

	ginkgo.It("groups classified rows into the runbook bucket set, every declared bucket present", func() {
		rows := []Row{
			{Name: "Zeta", Bucket: "done"},
			{Name: "Alpha", Bucket: "ready"},
			{Name: "Beta", Bucket: "ready"},
			{Name: "Gamma", Bucket: "problem"},
		}
		sets, err := RunbookBucketSets(context.Background(), rows, declaredPrivatePersonalBuckets)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(sets).To(gomega.HaveLen(len(declaredPrivatePersonalBuckets)))
		gomega.Expect(sets["done"]).To(gomega.Equal([]string{"Zeta"}))
		gomega.Expect(sets["ready-to-start"]).To(gomega.Equal([]string{"Alpha", "Beta"}))
		gomega.Expect(sets["stuck"]).To(gomega.Equal([]string{"Gamma"}))
		gomega.Expect(sets["close-me"]).To(gomega.BeEmpty())
		gomega.Expect(sets["waiting-external"]).To(gomega.BeEmpty())
	})

	ginkgo.It("refuses an empty row set", func() {
		_, err := RunbookBucketSets(context.Background(), nil, declaredPrivatePersonalBuckets)
		gomega.Expect(err).To(gomega.HaveOccurred())
		gomega.Expect(err.Error()).To(gomega.ContainSubstring("no rows"))
	})

	ginkgo.It("refuses a row whose classifier key has no runbook name rather than dropping it", func() {
		rows := []Row{{Name: "Odd", Bucket: "other"}}
		_, err := RunbookBucketSets(context.Background(), rows, declaredPrivatePersonalBuckets)
		gomega.Expect(err).To(gomega.HaveOccurred())
		gomega.Expect(err.Error()).To(gomega.ContainSubstring("Odd"))
		gomega.Expect(err.Error()).To(gomega.ContainSubstring("other"))
	})

	ginkgo.It("refuses a mapped runbook bucket the vault's runbook does not declare", func() {
		declared := map[string]bool{"done": true}
		rows := []Row{{Name: "Alpha", Bucket: "ready"}}
		_, err := RunbookBucketSets(context.Background(), rows, declared)
		gomega.Expect(err).To(gomega.HaveOccurred())
		gomega.Expect(err.Error()).To(gomega.ContainSubstring("ready-to-start"))
	})

	ginkgo.It("refuses a row with no name or a duplicate name", func() {
		_, err := RunbookBucketSets(context.Background(),
			[]Row{{Name: " ", Bucket: "done"}}, declaredPrivatePersonalBuckets)
		gomega.Expect(err).To(gomega.HaveOccurred())
		_, err = RunbookBucketSets(context.Background(),
			[]Row{{Name: "Alpha", Bucket: "done"}, {Name: "Alpha", Bucket: "ready"}},
			declaredPrivatePersonalBuckets)
		gomega.Expect(err).To(gomega.HaveOccurred())
		gomega.Expect(err.Error()).To(gomega.ContainSubstring("duplicate"))
	})
})
