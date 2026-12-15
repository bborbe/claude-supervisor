// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package attentionaskpost_test

import (
	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"

	"github.com/bborbe/claude-supervisor/pkg/attentionaskpost"
)

var _ = ginkgo.Describe("KeeperFromOutput", func() {
	ginkgo.DescribeTable("parses owner.py --keeper output",
		func(out, wantTier, wantSID string) {
			tier, sid := attentionaskpost.KeeperFromOutput(out)
			gomega.Expect(tier).To(gomega.Equal(wantTier))
			gomega.Expect(sid).To(gomega.Equal(wantSID))
		},
		ginkgo.Entry("goal tier with session", "goal\nNONE\tx\tx\tabc123\n", "goal", "abc123"),
		ginkgo.Entry("cannot-tell is unknown", "cannot-tell\n", "unknown", ""),
		ginkgo.Entry("fleet keeps its tier with NONE", "fleet\nNONE\tx\tx\tNONE\n", "fleet", ""),
		ginkgo.Entry("non-fleet with NONE degrades", "goal\nNONE\tx\tx\tNONE\n", "", ""),
		ginkgo.Entry("unknown tier degrades", "bogus\n", "", ""),
		ginkgo.Entry("empty output", "", "", ""),
	)
})
