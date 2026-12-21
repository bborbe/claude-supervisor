// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package sweepgate

import (
	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

var _ = ginkgo.Describe("FormatCell", func() {
	ginkgo.It("pads a short cell to the column width", func() {
		gomega.Expect(FormatCell("ab", 5, "")).To(gomega.Equal("ab   "))
	})

	ginkgo.It("truncates with an ellipsis reserving one cell for it", func() {
		gomega.Expect(FormatCell("abcdef", 4, "")).To(gomega.Equal("abc…"))
		gomega.Expect(FormatCell("abc", 3, "")).To(gomega.Equal("abc"))
	})

	ginkgo.It("counts wide and zero-width runes when truncating", func() {
		// '中' is two cells: keeping it beside 'a' would exceed w-1 = 2.
		gomega.Expect(FormatCell("a中b", 3, "")).To(gomega.Equal("a… "))
		// A combining mark takes no cell, so it stays with its base rune.
		gomega.Expect(FormatCell("e\u0301xyz", 3, "")).To(gomega.Equal("e\u0301x…"))
		// VS16 takes no cell either: the pause glyph stays one cell wide.
		gomega.Expect(FormatCell("\u23F8\uFE0Fab", 2, "")).To(gomega.Equal("\u23F8\uFE0F…"))
	})

	ginkgo.It("strips OSC 8 links from the visible text before measuring", func() {
		gomega.Expect(FormatCell("\x1b]8;;u\x1b\\ab\x1b]8;;\x1b\\", 4, "")).
			To(gomega.Equal("ab  "))
	})

	ginkgo.It("wraps the padded text in the jump link when a URL is given", func() {
		gomega.Expect(FormatCell("ab", 4, "https://example.test")).
			To(gomega.Equal("\x1b]8;;https://example.test\x1b\\ab\x1b]8;;\x1b\\  "))
	})
})
