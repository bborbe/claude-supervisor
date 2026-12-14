// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package fleetboard_test

import (
	"context"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"

	"github.com/bborbe/claude-supervisor/pkg/fleetboard"
)

var _ = ginkgo.Describe("ParseArgs", func() {
	ginkgo.It("defaults to the board at 20 minutes", func() {
		opts, err := fleetboard.ParseArgs(context.Background(), nil)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(opts.Mode).To(gomega.Equal(fleetboard.ModeBoard))
		gomega.Expect(opts.StuckMin).To(gomega.Equal(20))
	})

	ginkgo.It("keeps the Python's mode precedence, not the argument order", func() {
		opts, err := fleetboard.ParseArgs(context.Background(), []string{"--json", "--mismatches", "--stuck-min", "30"})
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(opts.Mode).To(gomega.Equal(fleetboard.ModeMismatches))
		gomega.Expect(opts.StuckMin).To(gomega.Equal(30))

		opts, err = fleetboard.ParseArgs(context.Background(), []string{"--manager-count", "--json"})
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(opts.Mode).To(gomega.Equal(fleetboard.ModeManagerCount))
	})

	ginkgo.It("accepts --stuck-min=N and refuses an unknown argument", func() {
		opts, err := fleetboard.ParseArgs(context.Background(), []string{"--stuck-min=45"})
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(opts.StuckMin).To(gomega.Equal(45))

		_, err = fleetboard.ParseArgs(context.Background(), []string{"--nope"})
		gomega.Expect(err).To(gomega.HaveOccurred())
	})
})
