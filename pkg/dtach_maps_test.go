// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

var _ = ginkgo.Describe("DtachSnapshot.SessionMaps", func() {
	const socket = "/tmp/cc-detach-501/cc-10340.sock"

	ginkgo.It("precomputes the tty, pid and socket joins the Python callers read", func() {
		maps := ParseDtachProcs(dtachPSFixture).SessionMaps()
		gomega.Expect(maps.TTYByPID).To(gomega.Equal(map[string]string{
			"8889":  "ttys036",
			"10340": "ttys036",
			"10350": "ttys037",
			"4242":  "ttys008",
		}))
		gomega.Expect(maps.SocketForPID).To(gomega.Equal(map[string]string{
			"10349": socket,
			"10350": socket,
		}))
		gomega.Expect(maps.SocketForTTY).To(gomega.Equal(map[string]string{
			"ttys036": socket,
		}))
		gomega.Expect(maps.ClientTTYForSocket).To(gomega.Equal(map[string]string{
			socket: "/dev/ttys036",
		}))
	})

	ginkgo.It("leaves a detached session with no client tty and no socket-for-tty", func() {
		detached := "10349 8889 ?? dtach -A /tmp/cc-detach-501/cc-10340.sock -r winch -z env\n" +
			"10350 10349 ttys037 claude --resume x\n"
		maps := ParseDtachProcs(detached).SessionMaps()
		gomega.Expect(maps.TTYByPID).To(gomega.Equal(map[string]string{"10350": "ttys037"}))
		gomega.Expect(maps.SocketForPID).To(gomega.Equal(map[string]string{"10350": socket}))
		gomega.Expect(maps.SocketForTTY).To(gomega.BeEmpty())
		gomega.Expect(maps.ClientTTYForSocket).To(gomega.BeEmpty())
	})
})
