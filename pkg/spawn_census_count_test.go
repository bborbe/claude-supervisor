// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"expvar"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

var _ = ginkgo.Describe("spawnCensusRuns", func() {
	// The counter is read back through expvar rather than through a private
	// accessor, so an implementation that increments a private integer while
	// publishing a separate, never-incremented expvar.Int fails here.
	ginkgo.It("is published under spawn_census_runs and rises by one per census run", func() {
		published, ok := expvar.Get("spawn_census_runs").(*expvar.Int)
		gomega.Expect(ok).To(
			gomega.BeTrue(),
			"spawn_census_runs must be published as an *expvar.Int",
		)

		before := published.Value()
		recordCensusRun()

		gomega.Expect(published.Value() - before).To(gomega.Equal(int64(1)))
	})
})
