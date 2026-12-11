// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package fleetboard_test

import (
	"testing"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"

	"github.com/bborbe/claude-supervisor/pkg/fleetboard"
)

func TestFleetboard(t *testing.T) {
	gomega.RegisterFailHandler(ginkgo.Fail)
	ginkgo.RunSpecs(t, "Fleet Board Suite")
}

var _ = ginkgo.Describe("Classify", func() {
	var stuck, gates map[string]bool

	ginkgo.BeforeEach(func() {
		stuck = map[string]bool{}
		gates = map[string]bool{}
	})

	ginkgo.It("returns problem for a stuck session, even a busy one", func() {
		stuck["s1"] = true
		gomega.Expect(fleetboard.Classify("busy", "s1", stuck, gates)).
			To(gomega.Equal(fleetboard.BucketProblem))
	})

	ginkgo.It("returns needs-input for a gated session, even a busy one", func() {
		gates["s1"] = true
		gomega.Expect(fleetboard.Classify("busy", "s1", stuck, gates)).
			To(gomega.Equal(fleetboard.BucketNeedsInput))
	})

	ginkgo.It("prefers problem over needs-input", func() {
		stuck["s1"] = true
		gates["s1"] = true
		gomega.Expect(fleetboard.Classify("busy", "s1", stuck, gates)).
			To(gomega.Equal(fleetboard.BucketProblem))
	})

	ginkgo.It("returns running for busy and shell", func() {
		gomega.Expect(fleetboard.Classify("busy", "s1", stuck, gates)).
			To(gomega.Equal(fleetboard.BucketRunning))
		gomega.Expect(fleetboard.Classify("shell", "s2", stuck, gates)).
			To(gomega.Equal(fleetboard.BucketRunning))
	})

	ginkgo.It("falls through to idle for waiting, a blank status and anything unknown", func() {
		for _, status := range []string{"waiting", "", "some-future-status"} {
			gomega.Expect(fleetboard.Classify(status, "s1", stuck, gates)).
				To(gomega.Equal(fleetboard.BucketIdle), "status %q", status)
		}
	})

	ginkgo.It("classifies a session only by its own id", func() {
		stuck["other"] = true
		gomega.Expect(fleetboard.Classify("busy", "s1", stuck, gates)).
			To(gomega.Equal(fleetboard.BucketRunning))
	})
})
