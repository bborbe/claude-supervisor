// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

// Expected values captured from the Python (strip_status_glyph / manager_name_forms
// / live_session_names).
var _ = ginkgo.Describe("flagged-rows name helpers", func() {
	ginkgo.It("strips the leading status glyph", func() {
		cases := []struct{ in, want string }{
			{"⚙ Fleet Manager", "Fleet Manager"},
			{"  G Goal Manager ", "G Goal Manager"},
			{"", ""},
			{"abc", "abc"},
			{"⚙⚙ X", "X"},
			{"- x", "- x"},
		}
		for _, tc := range cases {
			gomega.Expect(StripStatusGlyph(tc.in)).To(gomega.Equal(tc.want))
		}
	})

	ginkgo.It("reduces manager names to their subject forms", func() {
		gomega.Expect(ManagerNameForms("X Goal Manager")).To(gomega.Equal(
			[]string{"X Goal Manager", "X Goal", "X"}))
		gomega.Expect(ManagerNameForms("X Topic Manager")).To(gomega.Equal(
			[]string{"X Topic Manager", "X Topic", "X"}))
		gomega.Expect(ManagerNameForms("X Manager")).To(gomega.Equal(
			[]string{"X Manager", "X"}))
		gomega.Expect(ManagerNameForms("X")).To(gomega.Equal([]string{"X"}))
		gomega.Expect(ManagerNameForms("")).To(gomega.Equal([]string{""}))
	})

	ginkgo.It("unions live-session names raw and glyph-stripped", func() {
		got := LiveSessionNames(map[string]string{
			"s1": "⚙ G Goal Manager",
			"s2": "Task X",
			"s3": "",
		})
		want := map[string]bool{
			"⚙ G Goal Manager": true, "⚙ G Goal": true, "⚙ G": true,
			"G Goal Manager": true, "G Goal": true, "G": true,
			"Task X": true,
		}
		gomega.Expect(got).To(gomega.Equal(want))
	})
})
