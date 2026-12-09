// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

// ⚠️ KNOWN GAP (pinned deliberately): `goals_of` drops a wikilink that carries an
// alias (`[[X|alias]]`) or a heading (`[[X#h]]`), because its match is
// `\[\[([^\]|#]+)\]\]`. This port replicates that exactly — the manager ruled it a
// pure translation, and a separate follow-up task will fix aliased/heading
// wikilinks on purpose. Do NOT "fix" these cases to `pkg/goalsdeclaration.GoalNames`
// here: that would silently change which rows are eligible.
//
// Expected values captured from the Python `goals_of`.
var _ = ginkgo.Describe("flagged-rows goals_of", func() {
	ginkgo.It("extracts plain wikilinks and drops aliased/heading ones (faithful)", func() {
		cases := []struct {
			block string
			want  []string
		}{
			{"goals:\n  - \"[[A]]\"\n  - \"[[B|alias]]\"\nstatus: x", []string{"A"}},
			{"goals: [[C]]\nstatus: y", []string{"C"}},
			{"no goals here", []string{}},
			{"goals:\n  - bare-item\n  - \"[[D]]\"\n", []string{"D"}},
			{"goals:\n  - \"[[E#heading]]\"\n", []string{}},
		}
		for _, tc := range cases {
			gomega.Expect(FlaggedGoalsOf(tc.block)).To(gomega.Equal(tc.want))
		}
	})
})
