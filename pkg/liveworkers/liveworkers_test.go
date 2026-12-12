// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package liveworkers_test

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"

	"github.com/bborbe/claude-supervisor/pkg/liveworkers"
)

func TestLiveWorkers(t *testing.T) {
	gomega.RegisterFailHandler(ginkgo.Fail)
	ginkgo.RunSpecs(t, "Live Workers Suite")
}

// stamp writes a heartbeat stamp aged by age and returns its path.
func stamp(dir, sessionID string, age time.Duration, body string, now time.Time) string {
	path := filepath.Join(dir, sessionID+".json")
	gomega.Expect(os.MkdirAll(dir, 0o750)).To(gomega.Succeed())
	gomega.Expect(os.WriteFile(path, []byte(body), 0o600)).To(gomega.Succeed())
	when := now.Add(-age)
	gomega.Expect(os.Chtimes(path, when, when)).To(gomega.Succeed())
	return path
}

var _ = ginkgo.Describe("ReadLive", func() {
	var (
		dir string
		now time.Time
		ttl time.Duration
	)

	ginkgo.BeforeEach(func() {
		dir = filepath.Join(ginkgo.GinkgoT().TempDir(), "live")
		now = time.Date(2026, time.December, 10, 19, 0, 0, 0, time.UTC)
		ttl = liveworkers.TTLSeconds * time.Second
	})

	ginkgo.It("reports a fresh stamp live and carries its descriptive fields", func() {
		stamp(dir, "aaaa1111", 5*time.Second, `{"pid":42,"mode":"headless"}`, now)

		workers, ok := liveworkers.ReadLive(dir, ttl, now)
		gomega.Expect(ok).To(gomega.BeTrue())
		gomega.Expect(workers).To(gomega.HaveLen(1))
		gomega.Expect(workers[0].SessionID).To(gomega.Equal("aaaa1111"))
		gomega.Expect(workers[0].State).To(gomega.Equal(liveworkers.StateLive))
		gomega.Expect(workers[0].AgeSeconds).To(gomega.Equal(5.0))
		gomega.Expect(workers[0].PID).To(gomega.BeEquivalentTo(42))
		gomega.Expect(workers[0].Mode).To(gomega.Equal("headless"))
	})

	ginkgo.It("drops a stale stamp that is not cluster-sourced", func() {
		stamp(dir, "bbbb2222", 5*time.Minute, `{"pid":7}`, now)

		workers, ok := liveworkers.ReadLive(dir, ttl, now)
		gomega.Expect(ok).To(gomega.BeTrue())
		gomega.Expect(workers).To(gomega.BeEmpty())
	})

	ginkgo.It("reports a stale cluster stamp UNKNOWN while the mirror is unreachable", func() {
		stamp(dir, "cccc3333", 5*time.Minute, `{"pid":9,"source":"cluster"}`, now)

		workers, ok := liveworkers.ReadLive(dir, ttl, now)
		gomega.Expect(ok).To(gomega.BeTrue())
		gomega.Expect(workers).To(gomega.HaveLen(1))
		gomega.Expect(workers[0].State).To(gomega.Equal(liveworkers.StateUnknown))
	})

	ginkgo.It("drops a stale cluster stamp when the mirror is demonstrably reachable", func() {
		stamp(dir, "dddd4444", 5*time.Minute, `{"pid":9,"source":"cluster"}`, now)
		stamp(dir, "_cluster-reachability", 5*time.Second, `{}`, now)

		workers, ok := liveworkers.ReadLive(dir, ttl, now)
		gomega.Expect(ok).To(gomega.BeTrue())
		gomega.Expect(workers).To(gomega.BeEmpty())
	})

	ginkgo.It("keeps a fresh stamp whose metadata is malformed", func() {
		stamp(dir, "eeee5555", 2*time.Second, `{not json`, now)

		workers, ok := liveworkers.ReadLive(dir, ttl, now)
		gomega.Expect(ok).To(gomega.BeTrue())
		gomega.Expect(workers).To(gomega.HaveLen(1))
		gomega.Expect(workers[0].State).To(gomega.Equal(liveworkers.StateLive))
		gomega.Expect(workers[0].PID).To(gomega.BeNil())
	})

	ginkgo.It("answers an absent store with an empty slice, not unreadable", func() {
		workers, ok := liveworkers.ReadLive(filepath.Join(dir, "absent"), ttl, now)
		gomega.Expect(ok).To(gomega.BeTrue())
		gomega.Expect(workers).To(gomega.BeEmpty())
	})

	ginkgo.It("never lists the reachability marker as a worker", func() {
		stamp(dir, "_cluster-reachability", time.Second, `{}`, now)
		stamp(dir, "ffff6666", time.Second, `{"pid":1}`, now)

		workers, ok := liveworkers.ReadLive(dir, ttl, now)
		gomega.Expect(ok).To(gomega.BeTrue())
		gomega.Expect(workers).To(gomega.HaveLen(1))
		gomega.Expect(workers[0].SessionID).To(gomega.Equal("ffff6666"))
	})
})

var _ = ginkgo.Describe("ClusterReachable", func() {
	ginkgo.It("is false when the marker has never been written", func() {
		dir := ginkgo.GinkgoT().TempDir()
		now := time.Now()
		gomega.Expect(liveworkers.ClusterReachable(dir, time.Minute, now)).To(gomega.BeFalse())
	})

	ginkgo.It("is true inside the TTL and false past it", func() {
		dir := ginkgo.GinkgoT().TempDir()
		now := time.Date(2026, time.December, 10, 19, 0, 0, 0, time.UTC)
		stamp(dir, "_cluster-reachability", 30*time.Second, `{}`, now)
		gomega.Expect(liveworkers.ClusterReachable(dir, time.Minute, now)).To(gomega.BeTrue())
		gomega.Expect(liveworkers.ClusterReachable(dir, 10*time.Second, now)).To(gomega.BeFalse())
	})
})

var _ = ginkgo.Describe("HeartbeatDir", func() {
	ginkgo.It("honours SUPERVISOR_HEARTBEAT_DIR over XDG_STATE_HOME", func() {
		ginkgo.GinkgoT().Setenv("SUPERVISOR_HEARTBEAT_DIR", "/tmp/explicit")
		ginkgo.GinkgoT().Setenv("XDG_STATE_HOME", "/tmp/xdg")
		gomega.Expect(liveworkers.HeartbeatDir()).To(gomega.Equal("/tmp/explicit"))
	})

	ginkgo.It("resolves under XDG_STATE_HOME when no override is set", func() {
		ginkgo.GinkgoT().Setenv("SUPERVISOR_HEARTBEAT_DIR", "")
		ginkgo.GinkgoT().Setenv("XDG_STATE_HOME", "/tmp/xdg")
		gomega.Expect(liveworkers.HeartbeatDir()).To(gomega.Equal("/tmp/xdg/claude-supervisor/live"))
	})
})
