// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package managerliveness_test

import (
	"context"
	"io"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"

	"github.com/bborbe/claude-supervisor/pkg/managerliveness"
)

// stubWorkers is a LiveWorkerLister that answers a fixed set.
type stubWorkers struct{ workers []string }

func (s stubWorkers) LiveWorkers(context.Context, string) ([]string, bool) {
	return s.workers, true
}

var _ = ginkgo.Describe("the runner's workers option", func() {
	ginkgo.It("installs the supplied lister", func() {
		runner := managerliveness.NewRunner(io.Discard, io.Discard,
			managerliveness.WithWorkers(stubWorkers{workers: []string{"w1"}}))

		workers, known := runner.Workers.LiveWorkers(context.Background(), "mgr")
		gomega.Expect(known).To(gomega.BeTrue())
		gomega.Expect(workers).To(gomega.Equal([]string{"w1"}))
	})

	// A nil lister must not be installed: every liveness read would panic, and the
	// caller's intent is never "remove the guard".
	ginkgo.It("keeps the default when the lister is nil", func() {
		runner := managerliveness.NewRunner(io.Discard, io.Discard,
			managerliveness.WithWorkers(nil))
		gomega.Expect(runner.Workers).NotTo(gomega.BeNil())
	})

	ginkgo.It("keeps the default when no option is given", func() {
		runner := managerliveness.NewRunner(io.Discard, io.Discard)
		gomega.Expect(runner.Workers).NotTo(gomega.BeNil())
	})
})
