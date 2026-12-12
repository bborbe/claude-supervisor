// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg_test

import (
	"encoding/json"
	"os"
	"path/filepath"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"

	"github.com/bborbe/claude-supervisor/pkg"
)

var _ = ginkgo.Describe("the live session union", func() {
	var dir string

	ginkgo.BeforeEach(func() { dir = ginkgo.GinkgoT().TempDir() })

	writeRegistry := func(name, sessionID string, pid int) {
		blob, err := json.Marshal(map[string]any{"sessionId": sessionID, "pid": pid})
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(os.WriteFile(filepath.Join(dir, name), blob, 0o600)).To(gomega.Succeed())
	}

	ginkgo.It("reports the registry ids when there are no heartbeats", func() {
		writeRegistry("a.json", "sid-a", os.Getpid())

		live, known := pkg.LiveSessionIDsWithHeartbeats(dir, nil)
		gomega.Expect(known).To(gomega.BeTrue())
		gomega.Expect(live).To(gomega.HaveKey("sid-a"))
	})

	// A session can be live in the heartbeat store while absent from the registry:
	// the registry is per-pid and deleted on exit, so the two stores disagree across
	// a session's exit. The union is what makes the population complete.
	ginkgo.It("adds a live heartbeat that the registry does not list", func() {
		writeRegistry("a.json", "sid-a", os.Getpid())

		live, known := pkg.LiveSessionIDsWithHeartbeats(dir, []pkg.HeartbeatRow{
			{SessionID: "sid-b", Live: true},
		})
		gomega.Expect(known).To(gomega.BeTrue())
		gomega.Expect(live).To(gomega.HaveKey("sid-a"))
		gomega.Expect(live).To(gomega.HaveKey("sid-b"))
	})

	// The store computes freshness itself; a row it marked dead is not evidence.
	ginkgo.It("ignores a heartbeat the store marked dead", func() {
		writeRegistry("a.json", "sid-a", os.Getpid())

		live, _ := pkg.LiveSessionIDsWithHeartbeats(dir, []pkg.HeartbeatRow{
			{SessionID: "sid-c", Live: false},
		})
		gomega.Expect(live).NotTo(gomega.HaveKey("sid-c"))
	})

	// An unreadable registry is unknown, never "none live".
	ginkgo.It("reports unknown when the registry cannot be read", func() {
		_, known := pkg.LiveSessionIDsWithHeartbeats(filepath.Join(dir, "missing"), nil)
		gomega.Expect(known).To(gomega.BeFalse())
	})
})
