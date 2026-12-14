// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package main

import (
	"bytes"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

// `phase-precondition` reads its subject through vault-api now, so the old
// file-reading parity fixture (`testdata/cmdhelpers/phase_precondition.json`)
// no longer describes this command. The verdict logic and the page→row
// resolution are covered in `pkg/phaseprecondition_test.go`; what remains here is
// the subcommand contract itself — registration and the usage error.

var _ = ginkgo.Describe("phase-precondition parity", func() {
	ginkgo.It("registers the helper", func() {
		gomega.Expect(subcommandNames()).To(gomega.ContainElement("phase-precondition"))
	})

	ginkgo.It("refuses an unknown branch", func() {
		var stdout, stderr bytes.Buffer
		gomega.Expect(runPhasePrecondition(
			[]string{"--page", "x", "--branch", "task"}, &stdout, &stderr)).To(gomega.Equal(2))
		gomega.Expect(stderr.String()).To(gomega.ContainSubstring("goal or topic"))
	})
})
