// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package fleetcolours

import (
	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

// parsePSTtys is the raw `ps` reduction. It is unexported, so it is asserted from
// inside the package rather than through `probePIDTTYs`, whose default path spawns a
// real `ps` and cannot be driven from a test.
//
// ⚠️ **The deleted `fleet-colours.py` had a test for exactly these two rules**, and
// the port lost it: the `??` drop and the `comm`-on-the-remainder match. Both are
// silent-drop classes — a `??` carried as `/dev/??` invents a pane, and a `comm`
// matched on column 3 alone drops every process whose path contains a space.
//
// ⚠️ No dot-import of gomega here: this package declares its own `Default`, which a
// dot-import would shadow and the compiler would refuse.
var _ = ginkgo.Describe("parsePSTtys", func() {
	ginkgo.It("drops a ?? tty rather than inventing a /dev/?? path", func() {
		out := []byte("  100 ttys001 claude\n  200 ?? claude\n")
		gomega.Expect(parsePSTtys(out)).To(gomega.Equal(map[int]string{100: "/dev/ttys001"}))
	})

	ginkgo.It("treats the remainder as ONE field, so `claude helper` is not a match", func() {
		// The Python split the line into exactly three parts (`line.split(None, 2)`), so
		// comm is the whole remainder. Splitting it further and comparing the first token
		// would match `claude helper` — a different process — and hand it a pane.
		out := []byte("  400 ttys004 claude helper\n  500 ttys005 /usr/local/bin/claude\n")
		gomega.Expect(parsePSTtys(out)).To(gomega.BeEmpty())
	})

	ginkgo.It("ignores a process that is not claude", func() {
		out := []byte("  500 ttys005 /usr/bin/python3\n")
		gomega.Expect(parsePSTtys(out)).To(gomega.BeEmpty())
	})

	ginkgo.It("ignores a short line and a non-numeric pid", func() {
		out := []byte("garbage\n  abc ttys009 claude\n\n")
		gomega.Expect(parsePSTtys(out)).To(gomega.BeEmpty())
	})

	ginkgo.It("keeps a tty that already carries /dev/", func() {
		out := []byte("  700 /dev/ttys007 claude\n")
		gomega.Expect(parsePSTtys(out)).To(gomega.Equal(map[int]string{700: "/dev/ttys007"}))
	})
})
